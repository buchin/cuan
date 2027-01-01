package server

import (
	"context"
	"encoding/json"
	"github.com/buchin/cuan/internal/db"
	cuangit "github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskPushConnectionRecoveryRealGit(t *testing.T)        { runTaskPushRecovery(t, false) }
func TestGitHubQueuedProcessContinuationRealGit(t *testing.T)   { runTaskPushRecovery(t, true) }
func TestNativeTaskPushUsesActualExecutionRealGit(t *testing.T) { runTaskPushRecovery(t, false, true) }
func runTaskPushRecovery(t *testing.T, automatic bool, nativeMode ...bool) {
	native := len(nativeMode) > 0 && nativeMode[0]
	if testing.Short() {
		t.Skip("skipping slow real git push recovery test in short mode")
	}
	s, ownerToken, _, _ := inboxFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	remote := filepath.Join(root, "remote.git")
	actualGit, e := exec.LookPath("git")
	if e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) string {
		t.Helper()
		out, e := exec.Command(actualGit, args...).CombinedOutput()
		if e != nil {
			t.Fatal(string(out), e)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--bare", remote)
	run("init", "--initial-branch=main", source)
	os.WriteFile(filepath.Join(source, "README"), []byte("initial"), 0600)
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "Fixture initial")
	run("-C", source, "update-ref", "refs/remotes/origin/main", "HEAD")
	projects := project.NewMemoryStore()
	p := &project.Project{ID: "repo-task-project", Name: "Repo task", RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "main", UpdatedAt: time.Now()}
	projects.CreateProject(ctx, p)
	client := cuangit.NewClient()
	if native {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer fixture-token" {
				t.Error("wrong GitHub identity")
			}
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "cuan-project-context") {
				t.Error("private project snapshot sent to GitHub")
			}
			w.Header().Set("Content-Type", "application/json")
			if r.Method == "GET" {
				io.WriteString(w, `[]`)
				return
			}
			w.WriteHeader(201)
			io.WriteString(w, `{"number":7,"html_url":"https://github.com/fixture/repo/pull/7","state":"open"}`)
		}))
		defer api.Close()
		client.SetAPIBaseURL(api.URL)
	}
	svc := project.NewService(projects, client, s.cfg.AuthSecret, filepath.Join(root, "workspaces"))
	s.SetProjectService(svc)
	s.taskSvc = task.NewService(task.NewMemoryStore(), svc)
	if native {
		t.Setenv("GH_TOKEN", "ambient-wrong-owner")
		t.Setenv("GITHUB_TOKEN", "ambient-wrong-owner")
		s.cfg.WorkspacesDir = filepath.Join(root, "native-workspaces")
		s.runnerSvc = runner.NewService(runner.NewMemoryStore(s.taskSvc.Store()), s.taskSvc.Store())
		if _, e := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "native-push", Hostname: "fixture"}, time.Minute); e != nil {
			t.Fatal(e)
		}
	}
	owner, _ := s.authSvc.ValidateToken(ctx, ownerToken)
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour), PayloadHash: "approved"}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: "Create one result and save it", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	created, e := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{SourceRoomID: q.RoomID, SourceMessageID: q.MessageID, AssignedAgent: q.AgentID, ProjectID: p.ID, Title: "Approved repository work", Instructions: "Create one result and save it"})
	if e != nil {
		t.Fatal(e)
	}
	runnerID := "local_terminal"
	if native {
		runnerID = "native-push"
	}
	attempt, e := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: runnerID, AgentName: "agent_lifecycle"})
	if e != nil {
		t.Fatal(e)
	}
	s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	issueCtx := ctx
	nativeWorkspace := ""
	if native {
		nativeWorkspace = filepath.Join(s.cfg.WorkspacesDir, created.ID)
		run("clone", source, nativeWorkspace)
		run("-C", nativeWorkspace, "remote", "set-url", "origin", "https://github.com/fixture/repo.git")
		run("-C", nativeWorkspace, "checkout", "-b", "task/"+created.ID)
		issueCtx = context.WithValue(ctx, taskAgentWorkspaceKey{}, source)
	}
	_, _, capability, cleanup, e := s.issueTaskAgent(issueCtx, created.ID, attempt.ID, "agent_lifecycle")
	if e != nil {
		t.Fatal(e)
	}
	defer cleanup()
	operation := "push"
	push := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/task-agent/"+created.ID+"/"+operation, nil)
		r.Header.Set("Authorization", "Bearer "+capability)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}
	first := push()
	if first.Code != 409 || !strings.Contains(first.Body.String(), "github_connection_required") {
		t.Fatal(first.Code, first.Body.String())
	}
	detail, _ := s.taskSvc.GetTaskDetail(ctx, created.ID)
	response, _ := svc.TaskWorkspace(ctx, p.ID, detail.Instructions)
	workspace, e := svc.TaskExecutionWorkspace(ctx, created.ID, detail.Instructions, response)
	if e != nil {
		t.Fatal(e)
	}
	if native {
		// Retain a conflicting server worktree to prove it is never published.
		os.WriteFile(filepath.Join(workspace, "decoy.txt"), []byte("stale server worktree"), 0600)
		workspace = nativeWorkspace
	}
	os.WriteFile(filepath.Join(workspace, "result.txt"), []byte("one delivery"), 0600)
	run("-C", workspace, "add", "result.txt")
	run("-C", workspace, "commit", "-m", "Implement once")
	commit := run("-C", workspace, "rev-parse", "HEAD")
	quote := func(value string) string { raw, _ := json.Marshal(value); return string(raw) }
	bin := t.TempDir()
	wrapper := "#!/usr/bin/env python3\nimport os,sys\na=sys.argv[1:]\na=[" + quote(remote) + " if x=='https://github.com/fixture/repo.git' else x for x in a]\nos.execv(" + quote(actualGit) + ",['git']+a)\n"
	os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	path, _ := githubConnectionPath(owner.ID)
	if e = cuangit.SaveConnection(path, s.cfg.AuthSecret, "fixture-token", cuangit.Account{Login: "fixture"}); e != nil {
		t.Fatal(e)
	}
	if automatic {
		failed := task.AttemptStatusFailed
		if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: failed}); err != nil {
			t.Fatal(err)
		}
		blocked := task.TaskStatusBlocked
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
			t.Fatal(err)
		}
		pending, _ := s.taskSvc.GetTaskDetail(ctx, created.ID)
		script := `#!/bin/sh
set -eu
test "$(cat result.txt)" = 'one delivery'
echo continued >> "$HOME/github-continuations"
"$CUAN_TASK_EXECUTABLE" task push
"$CUAN_TASK_EXECUTABLE" task report --state done --summary 'Existing result saved to GitHub' --complete-note 'Verified retained result, one implementation commit, and task push'
while :;do sleep 0.1;done
`
		os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0700)
		api := httptest.NewServer(s.Router())
		defer api.Close()
		s.taskAgentURL = api.URL
		for i := 0; i < 2; i++ {
			if err := s.queueGitHubRecovery(ctx, pending, owner.ID); err != nil {
				t.Fatal(err)
			}
		}
		s.drainTaskLaunches(ctx, time.Now().UTC())
		job, _ := s.taskSvc.LatestLaunch(ctx, created.ID)
		if job == nil || job.State != "started" {
			t.Fatalf("queued continuation not started: %+v", job)
		}
		completed := waitWorkspaceTask(t, s, created.ID, task.AttemptStatusSucceeded)
		// Inbox work waits for coordinator acceptance after a successful process;
		// an agent's done report and push alone must not bypass that review.
		if completed.Status != task.TaskStatusReview || len(completed.Attempts) != 2 {
			t.Fatal("continuation did not preserve same task for review exactly once", completed.Status, len(completed.Attempts))
		}
		s.drainTaskLaunches(ctx, time.Now().UTC())
		calls, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), "github-continuations"))
		if string(calls) != "continued\n" {
			t.Fatal("continuation duplicated", string(calls))
		}
	} else {
		for i := 0; i < 2; i++ {
			saved := push()
			if saved.Code != 200 || !strings.Contains(saved.Body.String(), commit) {
				t.Fatal(saved.Code, saved.Body.String())
			}
		}
		if native {
			operation = "publish"
			if published := push(); published.Code != 200 || !strings.Contains(published.Body.String(), `"number":7`) {
				t.Fatal("bound publication route failed", published.Code, published.Body.String())
			}
			operation = "push"
			branch := "task/" + created.ID
			if got := run("--git-dir", remote, "rev-parse", "refs/heads/"+branch); got != commit {
				t.Fatal("wrong checkout published", got, commit)
			}
			run("-C", workspace, "remote", "set-url", "origin", "https://github.com/other/repo.git")
			if rejected := push(); rejected.Code != 409 {
				t.Fatal("foreign repository accepted", rejected.Code)
			}
			run("-C", workspace, "remote", "set-url", "origin", "https://github.com/fixture/repo.git")
			run("-C", workspace, "checkout", "main")
			if rejected := push(); rejected.Code != 409 {
				t.Fatal("changed native branch accepted", rejected.Code)
			}
			run("-C", workspace, "checkout", branch)
		}
	}
	final, _ := s.taskSvc.GetTaskDetail(ctx, created.ID)
	required, resolved := 0, 0
	for _, event := range final.Activities {
		if event.ActivityType == "github_connection_required" {
			required++
		}
		if event.ActivityType == "github_connection_resolved" {
			resolved++
		}
	}
	if required != 1 || resolved != 1 {
		t.Fatal("prerequisite state duplicated", required, resolved)
	}
	if strings.Count(run("-C", workspace, "log", "--format=%s"), "Implement once") != 1 {
		t.Fatal("push recovery duplicated implementation")
	}
	if final.Instructions != detail.Instructions {
		t.Fatal("connection changed original instructions")
	}
}

// Regression test for commit 05f630f3: when handleRunnerClaim pre-builds the
// isolated TaskExecutionWorkspace and binds g.ArtifactRoot directly to it,
// POST /api/v1/task-agent/{id}/publish must recognize the verified worktree,
// use its checked-out cuan/task-* branch (instead of failing 409 on root != g.ArtifactRoot),
// and keep rejecting raw project.LocalPath roots.
func TestPrebuiltWorktreePublishSucceedsRealGit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow real git publish test in short mode")
	}
	s, ownerToken, _, _ := inboxFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	remote := filepath.Join(root, "remote.git")
	actualGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(actualGit, args...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--bare", remote)
	run("init", "--initial-branch=main", source)
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "README.md")
	run("-C", source, "commit", "-m", "Initial commit")
	run("-C", source, "remote", "add", "origin", "https://github.com/fixture/repo.git")
	run("-C", source, "update-ref", "refs/remotes/origin/main", "HEAD")

	projects := project.NewMemoryStore()
	p := &project.Project{
		ID:            "prebuilt-proj",
		Name:          "Prebuilt",
		RepoURL:       "https://github.com/fixture/repo",
		LocalPath:     source,
		DefaultBranch: "main",
		UpdatedAt:     time.Now(),
	}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	client := cuangit.NewClient()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"number":12,"html_url":"https://github.com/fixture/repo/pull/12","state":"open"}`)
	}))
	defer api.Close()
	client.SetAPIBaseURL(api.URL)

	svc := project.NewService(projects, client, s.cfg.AuthSecret, filepath.Join(root, "workspaces"))
	s.SetProjectService(svc)
	s.taskSvc = task.NewService(task.NewMemoryStore(), svc)
	s.cfg.WorkspacesDir = filepath.Join(root, "native-workspaces")
	s.runnerSvc = runner.NewService(runner.NewMemoryStore(s.taskSvc.Store()), s.taskSvc.Store())
	if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "cuan-runner", Hostname: "fixture"}, time.Minute); err != nil {
		t.Fatal(err)
	}

	owner, _ := s.authSvc.ValidateToken(ctx, ownerToken)
	path, err := githubConnectionPath(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := cuangit.SaveConnection(path, s.cfg.AuthSecret, "fixture-token", cuangit.Account{Login: "fixture"}); err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string { raw, _ := json.Marshal(value); return string(raw) }
	bin := t.TempDir()
	wrapper := "#!/usr/bin/env python3\nimport os,sys\na=sys.argv[1:]\na=[" + quote(remote) + " if x=='https://github.com/fixture/repo.git' else x for x in a]\nos.execv(" + quote(actualGit) + ",['git']+a)\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{
		OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID,
		RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
		State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour), PayloadHash: "approved",
	}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{
		ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: "Implement feature", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		SourceRoomID: q.RoomID, SourceMessageID: q.MessageID, AssignedAgent: q.AgentID,
		ProjectID: p.ID, Title: "Prebuilt worktree publish", Instructions: "Implement feature",
	})
	if err != nil {
		t.Fatal(err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	projCtx, err := svc.TaskWorkspace(ctx, p.ID, detail.Instructions)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := svc.TaskExecutionWorkspace(ctx, created.ID, detail.Instructions, projCtx)
	if err != nil {
		t.Fatal(err)
	}
	wtBranch := run("-C", wt, "symbolic-ref", "--short", "HEAD")
	if !strings.HasPrefix(wtBranch, "cuan/task-") {
		t.Fatalf("expected cuan/task-* branch, got %q", wtBranch)
	}
	if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", wt, "add", "feature.txt")
	run("-C", wt, "commit", "-m", "Add feature")
	commit := run("-C", wt, "rev-parse", "HEAD")

	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "cuan-runner", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}

	// 1. Prebuilt isolated worktree bound directly as ArtifactRoot succeeds on /publish
	// even with an application/x-git-bundle body and empty task.BranchName.
	_, _, capToken, cleanup, err := s.issueTaskAgent(context.WithValue(ctx, taskAgentWorkspaceKey{}, wt), created.ID, attempt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	bundlePath, cleanBundle, err := client.CreateBranchBundle(ctx, wt, wtBranch, commit)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanBundle()
	bundleBytes, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/task-agent/"+created.ID+"/publish", strings.NewReader(string(bundleBytes)))
	req.Header.Set("Authorization", "Bearer "+capToken)
	req.Header.Set("Content-Type", "application/x-git-bundle")
	req.Header.Set("X-Cuan-Bundle-Branch", wtBranch)
	req.Header.Set("X-Cuan-Bundle-Commit", commit)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 on prebuilt worktree publish, got %d: %s", rec.Code, rec.Body.String())
	}
	var receipt struct {
		Commit string `json:"commit_sha"`
		Branch string `json:"branch"`
		Pushed bool   `json:"pushed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if !receipt.Pushed || receipt.Commit != commit || receipt.Branch != wtBranch {
		t.Fatalf("unexpected publish receipt: %+v (want branch=%s commit=%s)", receipt, wtBranch, commit)
	}
	if got := run("--git-dir", remote, "rev-parse", "refs/heads/"+wtBranch); got != commit {
		t.Fatalf("remote branch mismatch: got %s, want %s", got, commit)
	}

	// 2. Grant bound directly to project.LocalPath (not isolated worktree) still fails closed with 409.
	_, _, baseCap, cleanupBase, err := s.issueTaskAgent(context.WithValue(ctx, taskAgentWorkspaceKey{}, source), created.ID, attempt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupBase()
	badReq := httptest.NewRequest("POST", "/api/v1/task-agent/"+created.ID+"/publish", nil)
	badReq.Header.Set("Authorization", "Bearer "+baseCap)
	badRec := httptest.NewRecorder()
	s.Router().ServeHTTP(badRec, badReq)
	if badRec.Code != 409 {
		t.Fatalf("expected 409 for raw project.LocalPath publish, got %d: %s", badRec.Code, badRec.Body.String())
	}
}

func TestOpsTaskPushUsesActualTaskBranchAndRejectsStaleOriginMain(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real git ops push test in short mode")
	}
	s, ownerToken, _, _ := inboxFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	remote := filepath.Join(root, "remote.git")
	actualGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, e := exec.Command(actualGit, args...).CombinedOutput()
		if e != nil {
			t.Fatal(string(out), e)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--bare", remote)
	run("init", "--initial-branch=main", source)
	if err := os.WriteFile(filepath.Join(source, "README"), []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "Base commit")
	baseCommit := run("-C", source, "rev-parse", "HEAD")
	run("-C", source, "remote", "add", "origin", "https://github.com/fixture/repo.git")
	run("-C", source, "update-ref", "refs/remotes/origin/main", baseCommit)

	projects := project.NewMemoryStore()
	p := &project.Project{ID: "ops-repo-proj", Name: "Ops Repo", RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "main", UpdatedAt: time.Now()}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	svc := project.NewService(projects, cuangit.NewClient(), s.cfg.AuthSecret, filepath.Join(root, "workspaces"))
	s.SetProjectService(svc)
	s.taskSvc = task.NewService(task.NewMemoryStore(), svc)
	s.cfg.WorkspacesDir = filepath.Join(root, "native-workspaces")
	s.runnerSvc = runner.NewService(runner.NewMemoryStore(s.taskSvc.Store()), s.taskSvc.Store())
	if _, err := s.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "ops-runner", Hostname: "fixture"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	owner, _ := s.authSvc.ValidateToken(ctx, ownerToken)
	path, _ := githubConnectionPath(owner.ID)
	if err := cuangit.SaveConnection(path, s.cfg.AuthSecret, "fixture-token", cuangit.Account{Login: "fixture"}); err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string { raw, _ := json.Marshal(value); return string(raw) }
	bin := t.TempDir()
	wrapper := "#!/usr/bin/env python3\nimport os,sys\na=sys.argv[1:]\na=[" + quote(remote) + " if x=='https://github.com/fixture/repo.git' else x for x in a]\nos.execv(" + quote(actualGit) + ",['git']+a)\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()
	q := db.InboxRequest{OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "queued", CreatedAt: now, Deadline: now.Add(time.Hour), PayloadHash: "approved"}
	if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, q, &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "user", Content: "Route magic link through Dojo", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	instructions := "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nRoute magic link through Dojo."
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		SourceRoomID:      q.RoomID,
		SourceMessageID:   q.MessageID,
		AssignedAgent:     q.AgentID,
		ProjectID:         p.ID,
		ExecutionCategory: task.ExecutionCategoryOps,
		Title:             "Activate magic link",
		Instructions:      instructions,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "ops-runner", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, capToken, cleanup, err := s.issueTaskAgent(context.WithValue(ctx, taskAgentWorkspaceKey{}, source), created.ID, attempt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	// 1. Ops task committed on main ahead of origin/main must fail 409 instead of pushing stale origin/main from a new worktree.
	if err := os.WriteFile(filepath.Join(source, "main_ahead.txt"), []byte("unpushed on main"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "main_ahead.txt")
	run("-C", source, "commit", "-m", "Ahead on main")
	reqAhead := httptest.NewRequest("POST", "/api/v1/task-agent/"+created.ID+"/push", nil)
	reqAhead.Header.Set("Authorization", "Bearer "+capToken)
	recAhead := httptest.NewRecorder()
	s.Router().ServeHTTP(recAhead, reqAhead)
	if recAhead.Code != 409 {
		t.Fatalf("expected 409 when ops HEAD is ahead on shared main, got %d: %s", recAhead.Code, recAhead.Body.String())
	}

	// 2. Ops task committed on task/<id> in the shared repo pushes that exact commit, never stale origin/main.
	taskBranch := "task/" + created.ID
	run("-C", source, "checkout", "-b", taskBranch)
	if err := os.WriteFile(filepath.Join(source, "dojo.php"), []byte("<?php // dojo"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "dojo.php")
	run("-C", source, "commit", "-m", "Route through Dojo")
	wantCommit := run("-C", source, "rev-parse", "HEAD")
	if wantCommit == baseCommit {
		t.Fatal("expected new commit distinct from origin/main")
	}
	reqTask := httptest.NewRequest("POST", "/api/v1/task-agent/"+created.ID+"/push", nil)
	reqTask.Header.Set("Authorization", "Bearer "+capToken)
	recTask := httptest.NewRecorder()
	s.Router().ServeHTTP(recTask, reqTask)
	if recTask.Code != 200 {
		t.Fatalf("expected 200 pushing ops task branch, got %d: %s", recTask.Code, recTask.Body.String())
	}
	var receipt struct {
		Commit string `json:"commit_sha"`
		Branch string `json:"branch"`
		Pushed bool   `json:"pushed"`
	}
	if err := json.Unmarshal(recTask.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if !receipt.Pushed || receipt.Commit != wantCommit || receipt.Branch != taskBranch {
		t.Fatalf("unexpected ops push receipt: %+v (want branch=%s commit=%s, base=%s)", receipt, taskBranch, wantCommit, baseCommit)
	}
	if got := run("--git-dir", remote, "rev-parse", "refs/heads/"+taskBranch); got != wantCommit {
		t.Fatalf("remote branch mismatch: got %s, want %s", got, wantCommit)
	}
}
