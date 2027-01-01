package runner

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

func initRunnerTestRepo(t *testing.T, dir, branch, fileName, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", branch)
	run("config", "user.name", "Test User")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", fileName)
	run("commit", "-m", "initial commit")
	return run("rev-parse", "HEAD")
}

func TestRunnerMultiRepoContainer_CrossProjectCommitOnlyChangedSubfolder(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dracinDir := filepath.Join(root, "sources", "dracin-api")
	termapiDir := filepath.Join(root, "sources", "termapi")
	dojoDir := filepath.Join(root, "sources", "dojo")
	dracinBase := initRunnerTestRepo(t, dracinDir, "main", "README.md", "dracin\n")
	termapiBase := initRunnerTestRepo(t, termapiDir, "main", "routes.php", "old register\n")
	dojoBase := initRunnerTestRepo(t, dojoDir, "main", "magic-link.php", "dojo contract\n")

	r := &Runner{
		cfg: &config.Config{
			WorkspacesDir:  filepath.Join(root, "workspaces"),
			GitAuthorName:  "Buchin",
			GitAuthorEmail: "buchin@dropsugar.com",
		},
		gitClient:  git.NewClient(),
		httpClient: &http.Client{},
	}

	taskObj := &task.Task{
		ID:                "task-cross-runner",
		ProjectID:         "proj_dracin",
		Title:             "Fix Termapi login via Dojo magic link",
		ExecutionCategory: task.ExecutionCategoryCode,
	}
	claim := ClaimTaskResponse{
		MultiRepoWorkspace: true,
		RepoName:           "dracin-api",
		DefaultBranch:      "main",
	}
	ws, opened, err := r.prepareMultiRepoTaskWorkspace(ctx, taskObj, claim, dracinDir, "task/task-cross-runner", "main")
	if err != nil {
		t.Fatalf("prepareMultiRepoTaskWorkspace failed: %v", err)
	}
	if len(opened) != 1 || opened[0].Slug != "dracin-api" {
		t.Fatalf("expected initial dracin-api subfolder, got %+v", opened)
	}

	// Open termapi and dojo lazily into the same container.
	termapiRepo, err := r.gitClient.OpenRepoInContainer(ctx, ws.Path, git.RepoSpec{
		ProjectID:     "proj_termapi",
		Name:          "termapi",
		RepoName:      "termapi",
		BaseRepoDir:   termapiDir,
		DefaultBranch: "main",
		BranchName:    "task/task-cross-runner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gitClient.OpenRepoInContainer(ctx, ws.Path, git.RepoSpec{
		ProjectID:     "proj_dojo",
		Name:          "dojo",
		RepoName:      "dojo",
		BaseRepoDir:   dojoDir,
		DefaultBranch: "main",
		BranchName:    "task/task-cross-runner",
	}); err != nil {
		t.Fatal(err)
	}

	// Modify ONLY termapi.
	if err := os.WriteFile(filepath.Join(termapiRepo.Path, "routes.php"), []byte("magic link enabled, register removed\n"), 0644); err != nil {
		t.Fatal(err)
	}

	hasChanges, diffSummary, err := r.detectRepoCodeChanges(ctx, ws, "main")
	if err != nil || !hasChanges {
		t.Fatalf("expected runtime code changes detected in container, got has=%v err=%v", hasChanges, err)
	}
	if !strings.Contains(diffSummary, "[termapi]") || strings.Contains(diffSummary, "[dracin-api]") || strings.Contains(diffSummary, "[dojo]") {
		t.Fatalf("expected diffSummary scoped ONLY to [termapi], got:\n%s", diffSummary)
	}

	att := &task.TaskAttempt{ID: "att-1", AttemptNumber: 1}
	compReq := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
	r.postExecutionGitFlow(ctx, ws, taskObj, att, claim, &compReq, task.ExecutionCategoryCode)
	if compReq.Status != task.AttemptStatusSucceeded {
		t.Fatalf("expected succeeded after multi-repo postExecutionGitFlow, got %s (%s)", compReq.Status, compReq.ErrorMessage)
	}
	if compReq.CommitSHA == "" || compReq.CommitSHA == termapiBase {
		t.Fatalf("expected new termapi commit SHA, got %q", compReq.CommitSHA)
	}
	if !strings.Contains(compReq.DiffSummary, "[termapi]") || strings.Contains(compReq.DiffSummary, "[dracin-api]") {
		t.Fatalf("expected final diff summary scoped to [termapi], got:\n%s", compReq.DiffSummary)
	}

	dracinHead, _ := r.gitClient.GetLatestCommitSHA(ctx, filepath.Join(ws.Path, "dracin-api"))
	dojoHead, _ := r.gitClient.GetLatestCommitSHA(ctx, filepath.Join(ws.Path, "dojo"))
	if dracinHead != dracinBase || dojoHead != dojoBase {
		t.Fatalf("untouched sibling repos were mutated: dracin=%s dojo=%s", dracinHead, dojoHead)
	}
}

func TestRunnerMultiRepoContainer_EmptyProjectStart(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	r := &Runner{
		cfg: &config.Config{
			WorkspacesDir: filepath.Join(root, "workspaces"),
		},
		gitClient: git.NewClient(),
	}
	taskObj := &task.Task{ID: "task-empty-project", ProjectID: "", ExecutionCategory: task.ExecutionCategoryCode}
	if !r.shouldUseContainerWorkspace(taskObj, ClaimTaskResponse{}, "") {
		t.Fatalf("expected empty-project task to default to multi-repo container workspace")
	}
	ws, opened, err := r.prepareMultiRepoTaskWorkspace(ctx, taskObj, ClaimTaskResponse{}, "", "task/task-empty-project", "main")
	if err != nil || len(opened) != 0 || !git.IsMultiRepoContainer(ws.Path) {
		t.Fatalf("expected empty container workspace, got ws=%+v opened=%+v err=%v", ws, opened, err)
	}
}
