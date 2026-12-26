package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

func runRunnerGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupRunnerReconcileRepo(t *testing.T, sharedInitial string) (baseRepoDir, workspacesDir string) {
	t.Helper()
	tempDir := t.TempDir()
	baseRepoDir = filepath.Join(tempDir, "base_repo")
	workspacesDir = filepath.Join(tempDir, "workspaces")
	if err := os.MkdirAll(baseRepoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runRunnerGit(t, baseRepoDir, "init", "-b", "main")
	runRunnerGit(t, baseRepoDir, "config", "user.name", "Buchin")
	runRunnerGit(t, baseRepoDir, "config", "user.email", "buchin@dropsugar.com")
	if err := os.WriteFile(filepath.Join(baseRepoDir, "shared.txt"), []byte(sharedInitial), 0o644); err != nil {
		t.Fatal(err)
	}
	runRunnerGit(t, baseRepoDir, "add", "shared.txt")
	runRunnerGit(t, baseRepoDir, "commit", "-m", "initial commit")
	return baseRepoDir, workspacesDir
}

func TestPostExecutionGitFlow_ExplicitCommitAndCleanReconcile(t *testing.T) {
	baseRepoDir, workspacesDir := setupRunnerReconcileRepo(t, "base\n")
	client := git.NewClient()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer api.Close()
	r := NewRunner(&config.Config{RunnerID: "runner-01", RunnerServerURL: api.URL, GitAuthorName: "Buchin", GitAuthorEmail: "buchin@dropsugar.com"}, nil)
	r.gitClient = client
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, git.WorkspaceConfig{
		TaskID:            "task_flow_clean",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_flow_clean",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Task writes a file; untracked agent tool state should be excluded.
	if err := os.WriteFile(filepath.Join(ws.Path, "feature.txt"), []byte("task feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws.Path, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, ".agents", "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Target branch moves ahead on a separate file.
	if err := os.WriteFile(filepath.Join(baseRepoDir, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRunnerGit(t, baseRepoDir, "add", "upstream.txt")
	runRunnerGit(t, baseRepoDir, "commit", "-m", "upstream change")
	baseHead := runRunnerGit(t, baseRepoDir, "rev-parse", "HEAD")

	compReq := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
	r.postExecutionGitFlow(ctx, ws, &task.Task{ID: "task_flow_clean", Title: "Clean feature"}, &task.TaskAttempt{ID: "att_1", AttemptNumber: 1}, ClaimTaskResponse{DefaultBranch: "main"}, &compReq, task.ExecutionCategoryCode)

	if compReq.Status != task.AttemptStatusSucceeded {
		t.Fatalf("expected succeeded after clean reconcile, got status=%s err=%s", compReq.Status, compReq.ErrorMessage)
	}
	if !git.IsCommitHash(compReq.CommitSHA) {
		t.Fatalf("expected valid commit SHA, got %q", compReq.CommitSHA)
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "upstream.txt")); err != nil {
		t.Fatalf("expected upstream.txt in reconciled task worktree: %v", err)
	}
	tree := runRunnerGit(t, ws.Path, "ls-tree", "-r", "--name-only", compReq.CommitSHA)
	if !strings.Contains(tree, "feature.txt") || strings.Contains(tree, ".agents/state.json") {
		t.Fatalf("unexpected files in commit tree:\n%s", tree)
	}
	if runRunnerGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched")
	}
}

func TestPostExecutionGitFlow_ConflictThenBlockedEscalation(t *testing.T) {
	baseRepoDir, workspacesDir := setupRunnerReconcileRepo(t, "line 1\n")
	client := git.NewClient()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer api.Close()
	r := NewRunner(&config.Config{RunnerID: "runner-01", RunnerServerURL: api.URL, GitAuthorName: "Buchin", GitAuthorEmail: "buchin@dropsugar.com"}, nil)
	r.gitClient = client
	ctx := context.Background()
	ws, err := client.PrepareTaskWorkspace(ctx, git.WorkspaceConfig{
		TaskID:            "task_flow_conflict",
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		BranchName:        "task/task_flow_conflict",
		DefaultBranch:     "main",
		AuthorName:        "Buchin",
		AuthorEmail:       "buchin@dropsugar.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(ws.Path, "shared.txt"), []byte("task version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseRepoDir, "shared.txt"), []byte("upstream version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRunnerGit(t, baseRepoDir, "add", "shared.txt")
	runRunnerGit(t, baseRepoDir, "commit", "-m", "upstream conflict")
	baseHead := runRunnerGit(t, baseRepoDir, "rev-parse", "HEAD")

	// Attempt 1: conflict within retry budget -> RequeueFeedback points to worktree conflict file.
	req1 := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
	r.postExecutionGitFlow(ctx, ws, &task.Task{ID: "task_flow_conflict", Title: "Conflict task"}, &task.TaskAttempt{ID: "att_1", AttemptNumber: 1}, ClaimTaskResponse{DefaultBranch: "main"}, &req1, task.ExecutionCategoryCode)
	if req1.Status != task.AttemptStatusFailed || !strings.Contains(req1.RequeueFeedback, "shared.txt") {
		t.Fatalf("expected conflict requeue feedback for shared.txt, got status=%s err=%q feedback=%q", req1.Status, req1.ErrorMessage, req1.RequeueFeedback)
	}
	if runRunnerGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched on attempt 1 conflict")
	}

	// Abort rebase to simulate retry attempt starting clean and hitting conflict again.
	runRunnerGit(t, ws.Path, "rebase", "--abort")

	// Attempt 2: conflict exceeds retry budget -> blocked escalation message and clean aborted worktree.
	req2 := CompleteAttemptRequest{Status: task.AttemptStatusSucceeded}
	r.postExecutionGitFlow(ctx, ws, &task.Task{ID: "task_flow_conflict", Title: "Conflict task"}, &task.TaskAttempt{ID: "att_2", AttemptNumber: 2}, ClaimTaskResponse{DefaultBranch: "main"}, &req2, task.ExecutionCategoryCode)
	if req2.Status != task.AttemptStatusFailed || !strings.Contains(req2.ErrorMessage, "blocked") || !strings.Contains(req2.ErrorMessage, "shared.txt") {
		t.Fatalf("expected blocked escalation error mentioning shared.txt, got status=%s err=%q", req2.Status, req2.ErrorMessage)
	}
	if runRunnerGit(t, baseRepoDir, "rev-parse", "HEAD") != baseHead {
		t.Fatalf("target branch HEAD must remain untouched on blocked escalation")
	}
	if status := runRunnerGit(t, ws.Path, "status", "--porcelain"); status != "" {
		t.Fatalf("expected clean worktree after blocked escalation abort, got:\n%s", status)
	}
}
