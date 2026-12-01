package project

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initLocalRepository(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create repository dir: %v", err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "init")
}

func TestSyncLocalRepositoryUsesLocalSource(t *testing.T) {
	base := t.TempDir()
	id := "proj_0123456789abcdef0123456789abcdef"
	dir := filepath.Join(base, id)
	initLocalRepository(t, dir)

	ctx := context.Background()
	store := NewMemoryStore()
	p := &Project{ID: id, Name: "laravel-mcp-bridge", RepoURL: "file://" + dir, LocalPath: dir, SourceType: "zip", DefaultBranch: "main", CloneStatus: "failed", LastError: "repository not found on GitHub"}
	if err := store.CreateProject(ctx, p); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc := NewService(store, nil, "", base)
	res, err := svc.Sync(ctx, id)
	if err != nil {
		t.Fatalf("Sync returned error for a valid local repository: %v", err)
	}
	if res.CloneStatus != "synced" {
		t.Errorf("expected clone status synced, got %q", res.CloneStatus)
	}
	if res.LastError != "" {
		t.Errorf("expected empty last error, got %q", res.LastError)
	}
}

func TestSyncLocalRepositoryReportsMissingFiles(t *testing.T) {
	base := t.TempDir()
	id := "proj_ffffffffffffffffffffffffffffffff"
	dir := filepath.Join(base, id)

	ctx := context.Background()
	store := NewMemoryStore()
	p := &Project{ID: id, Name: "zip", RepoURL: "file://" + dir, LocalPath: dir, SourceType: "zip", DefaultBranch: "main"}
	if err := store.CreateProject(ctx, p); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc := NewService(store, nil, "", base)
	res, err := svc.Sync(ctx, id)
	if !errors.Is(err, errLocalRepositoryMissing) {
		t.Fatalf("expected errLocalRepositoryMissing, got %v", err)
	}
	if res == nil || res.CloneStatus != "failed" {
		t.Fatalf("expected failed clone status, got %+v", res)
	}
	if res.LastError != errLocalRepositoryMissing.Error() {
		t.Errorf("expected the actionable missing-files error, got %q", res.LastError)
	}
}

func TestLocalRepositorySkipsGitHubRefresh(t *testing.T) {
	base := t.TempDir()
	id := "proj_11111111111111111111111111111111"
	dir := filepath.Join(base, id)
	initLocalRepository(t, dir)

	ctx := context.Background()
	store := NewMemoryStore()
	p := &Project{ID: id, Name: "zip", RepoURL: "file://" + dir, LocalPath: dir, SourceType: "zip", DefaultBranch: "main"}
	if err := store.CreateProject(ctx, p); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc := NewService(store, nil, "", base)
	resp, err := svc.Get(ctx, id)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	if err := svc.RefreshExecutionBase(ctx, resp); err != nil {
		t.Errorf("RefreshExecutionBase must not contact GitHub for a local repository: %v", err)
	}
	if err := svc.PreflightSyncProject(ctx, resp); err != nil {
		t.Errorf("PreflightSyncProject must not contact GitHub for a local repository: %v", err)
	}
}

func TestLocalRepositoryRefreshReportsMissingFiles(t *testing.T) {
	base := t.TempDir()
	id := "proj_33333333333333333333333333333333"
	dir := filepath.Join(base, id)

	ctx := context.Background()
	store := NewMemoryStore()
	p := &Project{ID: id, Name: "zip", RepoURL: "file://" + dir, LocalPath: dir, SourceType: "zip", DefaultBranch: "main"}
	if err := store.CreateProject(ctx, p); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc := NewService(store, nil, "", base)
	resp, err := svc.Get(ctx, id)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	if err := svc.RefreshExecutionBase(ctx, resp); !errors.Is(err, errLocalRepositoryMissing) {
		t.Errorf("expected an actionable missing-files error, got %v", err)
	}
}

func TestExecutionWorkspaceLocalRepository(t *testing.T) {
	base := t.TempDir()
	id := "proj_22222222222222222222222222222222"
	dir := filepath.Join(base, id)
	initLocalRepository(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello from the archive\n"), 0o644); err != nil {
		t.Fatalf("write project file: %v", err)
	}
	add := exec.Command("git", "-C", dir, "add", "-A")
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("stage content: %v: %s", err, out)
	}
	commit := exec.Command("git", "-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "content")
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("commit content: %v: %s", err, out)
	}

	ctx := context.Background()
	store := NewMemoryStore()
	p := &Project{ID: id, Name: "laravel-mcp-bridge", RepoURL: "file://" + dir, LocalPath: dir, SourceType: "zip", DefaultBranch: "main", CloneStatus: "synced"}
	if err := store.CreateProject(ctx, p); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	svc := NewService(store, nil, "", base)
	resp, err := svc.Get(ctx, id)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	workspace, err := svc.ExecutionWorkspace(ctx, "msg_local_workspace", resp)
	if err != nil {
		t.Fatalf("ExecutionWorkspace must prepare a worktree for a local repository: %v", err)
	}
	if workspace == dir {
		t.Fatalf("expected an isolated task worktree, got the project root")
	}
	if _, err := os.Stat(filepath.Join(workspace, "README.md")); err != nil {
		t.Errorf("expected the project file inside the task worktree: %v", err)
	}
	branch, err := exec.Command("git", "-C", workspace, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil {
		t.Fatalf("read worktree branch: %v", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(branch)), "cuan/task-") {
		t.Errorf("expected a cuan task branch, got %q", strings.TrimSpace(string(branch)))
	}
}
