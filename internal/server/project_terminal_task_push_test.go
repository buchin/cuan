package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/crypto"
	cuangit "github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestOwnerTaskTerminalPushUsesExactTaskWorkspace(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping git bare remote push subprocess test in short mode")
	}
	ctx := context.Background()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	source := filepath.Join(root, "source")
	workspaces := filepath.Join(root, "workspaces")
	actualGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(actualGit, args...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.com", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--bare", "--initial-branch=main", remote)
	run("init", "--initial-branch=main", source)
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("project baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "README.md")
	run("-C", source, "commit", "-m", "Project baseline")
	run("-C", source, "remote", "add", "origin", remote)
	run("-C", source, "push", "origin", "main")
	initial := run("-C", source, "rev-parse", "HEAD")
	run("-C", source, "remote", "set-url", "origin", "https://github.com/owner/repo.git")
	quote := func(value string) string { raw, _ := json.Marshal(value); return string(raw) }
	wrapperDir := filepath.Join(root, "git-bin")
	if err := os.MkdirAll(wrapperDir, 0700); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/bash\nargs=()\nfor arg in \"$@\"; do\n if [[ \"$arg\" == 'https://github.com/owner/repo.git' ]]; then arg=" + quote(remote) + "; fi\n args+=(\"$arg\")\ndone\nexec " + quote(actualGit) + " \"${args[@]}\"\n"
	if err := os.WriteFile(filepath.Join(wrapperDir, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wrapperDir+":"+os.Getenv("PATH"))

	const projectID = "terminal-task-push-project"
	const authSecret = "terminal-task-push-fixture-secret"
	encryptedToken, err := crypto.Encrypt("fixture-access-token", authSecret)
	if err != nil {
		t.Fatal(err)
	}
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(ctx, &project.Project{
		ID: projectID, Name: "Push fixture", RepoURL: "https://github.com/owner/repo.git",
		LocalPath: source, DefaultBranch: "main", EncryptedToken: encryptedToken,
	}); err != nil {
		t.Fatal(err)
	}
	projectSvc := project.NewService(projects, nil, authSecret, workspaces)
	projectContext, err := projectSvc.TaskContext(ctx, projectID, "")
	if err != nil {
		t.Fatal(err)
	}
	instructions := project.SnapshotProjectGuidance("Commit the requested change", projectContext)
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, projectSvc)
	created, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title: "Terminal · push fixture", ProjectID: projectID, ProjectIDs: []string{projectID}, Instructions: instructions,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	projectContext, err = projectSvc.TaskContext(ctx, projectID, instructions)
	if err != nil {
		t.Fatal(err)
	}
	taskWorkspace, err := projectSvc.TaskExecutionWorkspace(ctx, created.ID, instructions, projectContext)
	if err != nil {
		t.Fatal(err)
	}
	terminalWorkspace := filepath.Join(root, "project-terminal")
	run("-C", source, "worktree", "add", "--detach", terminalWorkspace, initial)
	if taskWorkspace == terminalWorkspace {
		t.Fatal("fixture requires distinct task and project-terminal workspaces")
	}
	run("-C", taskWorkspace, "switch", "-c", "dev")
	if err := os.WriteFile(filepath.Join(taskWorkspace, "task-result.txt"), []byte("committed from task terminal\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", taskWorkspace, "add", "task-result.txt")
	run("-C", taskWorkspace, "commit", "-m", "Task terminal result")
	taskHead := run("-C", taskWorkspace, "rev-parse", "HEAD")
	terminalHead := run("-C", terminalWorkspace, "rev-parse", "HEAD")
	if taskHead == terminalHead || terminalHead != initial {
		t.Fatalf("expected divergent task and project-terminal HEADs; task=%s project=%s", taskHead, terminalHead)
	}

	client := cuangit.NewClient()
	projectSvc = project.NewService(projects, client, authSecret, workspaces)
	taskSvc = task.NewService(taskStore, projectSvc)
	detail, err := taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	projectContext, err = projectSvc.TaskContext(ctx, projectID, detail.Instructions)
	if err != nil {
		t.Fatal(err)
	}
	endpointWorkspace, err := projectSvc.OwnerTerminalTaskExecutionWorkspace(ctx, created.ID, detail.Instructions, projectContext)
	if err != nil {
		t.Fatal(err)
	}
	endpointHead := run("-C", endpointWorkspace, "rev-parse", "HEAD")
	endpointBranch := run("-C", endpointWorkspace, "symbolic-ref", "--short", "HEAD")
	if endpointHead != taskHead || endpointBranch != "dev" {
		t.Fatalf("fixture did not preserve terminal task workspace: path=%s branch=%s endpoint=%s task=%s instructions=%q", endpointWorkspace, endpointBranch, endpointHead, taskHead, detail.Instructions)
	}
	server := &Server{projectSvc: projectSvc, taskSvc: taskSvc}
	recorder := httptest.NewRecorder()
	server.publishProjectTaskTerminalCommit(recorder, httptest.NewRequest("POST", "/", nil), projectID, "fix/task-terminal", taskHead, created.ID, attempt.ID, false)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), taskHead) {
		t.Fatalf("task terminal push failed: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	remoteHead := run("--git-dir", remote, "rev-parse", "refs/heads/fix/task-terminal")
	if remoteHead != taskHead || remoteHead == terminalHead {
		t.Fatalf("published wrong workspace HEAD: remote=%s task=%s project-terminal=%s", remoteHead, taskHead, terminalHead)
	}
}
