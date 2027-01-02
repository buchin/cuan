package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/git"
)

func TestExecutionWorkspacesIsolateAndResume(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), "source")
	os.MkdirAll(source, 0700)
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	run("init", "--initial-branch=trunk", source)
	os.WriteFile(filepath.Join(source, "README"), []byte("initial"), 0600)
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "Create fixture")
	run("-C", source, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	s := NewService(NewMemoryStore(), nil, "fixture-secret", t.TempDir())
	p := &ProjectResponse{RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "trunk"}
	legacy, err := s.TaskExecutionWorkspace(ctx, "legacy-task", "Old instructions", p)
	if err != nil || legacy != source {
		t.Fatal("upgrade moved existing task", err)
	}
	first, err := s.TaskExecutionWorkspace(ctx, "task-one", SnapshotProjectGuidance("Approved work", p), p)
	if err != nil {
		t.Fatal(err)
	}
	deployOut, err := exec.Command("git", "-C", first, "config", "--get", "cuan.deployBranch").Output()
	if err != nil || strings.TrimSpace(string(deployOut)) != p.DefaultBranch {
		t.Fatalf("expected cuan.deployBranch %q, got %q (err: %v)", p.DefaultBranch, strings.TrimSpace(string(deployOut)), err)
	}
	second, err := s.ExecutionWorkspace(ctx, "task-two", p)
	if err != nil || first == second {
		t.Fatal("tasks share workspace", err)
	}
	os.WriteFile(filepath.Join(first, "README"), []byte("task one pending edits"), 0600)
	data, _ := os.ReadFile(filepath.Join(second, "README"))
	if string(data) != "initial" {
		t.Fatal("cross-task edits leaked")
	}
	restarted := NewService(NewMemoryStore(), nil, "fixture-secret", s.baseDir)
	resumed, err := restarted.ExecutionWorkspace(ctx, "task-one", p)
	if err != nil || resumed != first {
		t.Fatal("resume duplicated workspace", err)
	}
	data, _ = os.ReadFile(filepath.Join(resumed, "README"))
	if string(data) != "task one pending edits" {
		t.Fatal("resume discarded work")
	}
	run("-C", second, "checkout", "--detach")
	if _, err = s.ExecutionWorkspace(ctx, "task-two", p); err == nil {
		t.Fatal("changed branch reused")
	}
	run("-C", source, "worktree", "remove", "--force", first)
	if _, err = s.ExecutionWorkspace(ctx, "task-one", p); err == nil {
		t.Fatal("missing workspace silently recreated")
	}

	terminal, err := s.ProjectTerminalWorkspace(ctx, "terminal-project", p)
	if err != nil {
		t.Fatal(err)
	}
	run("-C", terminal, "switch", "-c", "verify/project-terminal")
	if resumed, err := restarted.ProjectTerminalWorkspace(ctx, "terminal-project", p); err != nil || resumed != terminal {
		t.Fatalf("terminal branch switch lost its workspace: %q, %v", resumed, err)
	}
	if err := os.WriteFile(filepath.Join(terminal, "README"), []byte("unsaved terminal work"), 0600); err != nil {
		t.Fatal(err)
	}
	scoped, err := s.ScopedProjectTerminalWorkspace(ctx, "terminal-project", p, "project-term-terminal-project--task-one")
	if err != nil || scoped == terminal {
		t.Fatalf("named terminal has no separate worktree: %q, %v", scoped, err)
	}
	if data, err := os.ReadFile(filepath.Join(scoped, "README")); err != nil || string(data) != "initial" {
		t.Fatalf("shared terminal edits leaked into named terminal: %q, %v", data, err)
	}
	run("-C", scoped, "switch", "-c", "verify/scoped-terminal")
	if resumed, err := restarted.ScopedProjectTerminalWorkspace(ctx, "terminal-project", p, "project-term-terminal-project--task-one"); err != nil || resumed != scoped {
		t.Fatalf("named terminal branch switch lost its workspace: %q, %v", resumed, err)
	}
}

func TestRelativeExecutionWorkspaceUsesActualGitDirectory(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Chdir(root)
	source := filepath.Join("data", "projects", "source")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	run("init", "--initial-branch=main", source)
	if err := os.WriteFile(filepath.Join(source, "README"), []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "Initial")
	run("-C", source, "update-ref", "refs/remotes/origin/main", "HEAD")
	svc := NewService(NewMemoryStore(), nil, "fixture-secret", filepath.Join("data", "projects"))
	p := &ProjectResponse{RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "main"}
	work, err := svc.ExecutionWorkspace(ctx, "relative-task", p)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(work) {
		t.Fatal("execution directory must be absolute", work)
	}
	if _, err := os.Stat(filepath.Join(work, "README")); err != nil {
		t.Fatal("returned workspace is not actual Git directory", err)
	}
	if err := os.WriteFile(filepath.Join(work, "pending"), []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	again, err := svc.ExecutionWorkspace(ctx, "relative-task", p)
	if err != nil || again != work {
		t.Fatal("resume moved workspace", again, err)
	}
	// Reproduce an existing worktree created by the old relative -C behavior.
	digest := sha256.Sum256([]byte("legacy-relative-task" + "\x00" + source))
	key := hex.EncodeToString(digest[:])
	oldDestination := filepath.Join("data", "projects", "task-workspaces", key)
	run("-C", source, "worktree", "add", "-b", "cuan/task-"+key, oldDestination, "refs/remotes/origin/main")
	legacy, _ := filepath.Abs(filepath.Join(source, oldDestination))
	if err := os.WriteFile(filepath.Join(legacy, "pending"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	resumed, err := svc.ExecutionWorkspace(ctx, "legacy-relative-task", p)
	if err != nil || resumed != legacy {
		t.Fatal("legacy worktree abandoned", resumed, err)
	}
	data, err := os.ReadFile(filepath.Join(resumed, "pending"))
	if err != nil || string(data) != "original" {
		t.Fatal("legacy pending work lost", err)
	}
}

func TestExecutionWorkspaceCustomDeployBranch(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), "source")
	os.MkdirAll(source, 0700)
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	run("init", "--initial-branch=dev", source)
	os.WriteFile(filepath.Join(source, "README"), []byte("initial"), 0600)
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "Create fixture")
	run("-C", source, "update-ref", "refs/remotes/origin/dev", "HEAD")
	s := NewService(NewMemoryStore(), nil, "fixture-secret", t.TempDir())
	p := &ProjectResponse{
		RepoURL:       "https://github.com/fixture/repo",
		LocalPath:     source,
		DefaultBranch: "dev",
		Metadata:      []byte(`{"cuan_settings":{"deploy_branch":"production"}}`),
	}
	ws, err := s.TaskExecutionWorkspace(ctx, "task-deploy-branch", SnapshotProjectGuidance("Work", p), p)
	if err != nil {
		t.Fatal(err)
	}
	deployOut, err := exec.Command("git", "-C", ws, "config", "--get", "cuan.deployBranch").Output()
	if err != nil || strings.TrimSpace(string(deployOut)) != "production" {
		t.Fatalf("expected cuan.deployBranch %q, got %q (err: %v)", "production", strings.TrimSpace(string(deployOut)), err)
	}
}

func TestExecutionWorkspacePreservesHeadWhenBaseAdvances(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join(t.TempDir(), "source")
	os.MkdirAll(source, 0700)
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--initial-branch=dev", source)
	run("-C", source, "config", "user.name", "Fixture")
	run("-C", source, "config", "user.email", "fixture@example.invalid")
	os.WriteFile(filepath.Join(source, "README"), []byte("initial"), 0600)
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "initial")
	run("-C", source, "update-ref", "refs/remotes/origin/dev", "HEAD")

	s := NewService(NewMemoryStore(), nil, "fixture-secret", t.TempDir())
	p := &ProjectResponse{RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "dev"}
	ws, err := s.TaskExecutionWorkspace(ctx, "task-pin-head", SnapshotProjectGuidance("Work", p), p)
	if err != nil {
		t.Fatal(err)
	}
	// Commit verified work in the task worktree.
	os.WriteFile(filepath.Join(ws, "feature.txt"), []byte("done"), 0600)
	run("-C", ws, "add", "feature.txt")
	run("-C", ws, "commit", "-m", "feature")
	before := run("-C", ws, "rev-parse", "HEAD")

	// Advance origin/dev while the task commit is retained.
	os.WriteFile(filepath.Join(source, "upstream.txt"), []byte("new"), 0600)
	run("-C", source, "add", "upstream.txt")
	run("-C", source, "commit", "-m", "upstream advance")
	run("-C", source, "update-ref", "refs/remotes/origin/dev", "HEAD")

	// Reopening the workspace must NOT silently rebase and rewrite HEAD.
	resumed, err := s.TaskExecutionWorkspace(ctx, "task-pin-head", SnapshotProjectGuidance("Work", p), p)
	if err != nil {
		t.Fatal(err)
	}
	after := run("-C", resumed, "rev-parse", "HEAD")
	if after != before {
		t.Fatalf("ExecutionWorkspace rewrote HEAD from %s to %s when origin/dev advanced", before, after)
	}
}

func TestExecutionWorkspaceFetchesFreshRemoteDefaultBranchForNewWorktree(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	source := filepath.Join(root, "source")
	seed := filepath.Join(root, "seed")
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
	run("init", "--bare", "--initial-branch=main", remote)
	run("init", "--initial-branch=main", source)
	run("-C", source, "config", "user.name", "Fixture")
	run("-C", source, "config", "user.email", "fixture@example.invalid")
	if err := os.WriteFile(filepath.Join(source, "README"), []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", source, "add", "README")
	run("-C", source, "commit", "-m", "v1")
	staleCommit := run("-C", source, "rev-parse", "HEAD")
	run("-C", source, "remote", "add", "origin", "https://github.com/fixture/repo.git")
	run("-C", source, "update-ref", "refs/remotes/origin/main", staleCommit)
	run("-C", source, "push", remote, "HEAD:refs/heads/main")

	// Advance the remote repository beyond the stale local cache in source.
	run("clone", remote, seed)
	run("-C", seed, "config", "user.name", "Fixture")
	run("-C", seed, "config", "user.email", "fixture@example.invalid")
	if err := os.WriteFile(filepath.Join(seed, "README"), []byte("v2"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", seed, "add", "README")
	run("-C", seed, "commit", "-m", "v2")
	freshCommit := run("-C", seed, "rev-parse", "HEAD")
	run("-C", seed, "push", "origin", "HEAD:refs/heads/main")

	quote := func(value string) string { raw, _ := json.Marshal(value); return string(raw) }
	bin := t.TempDir()
	wrapper := "#!/usr/bin/env python3\nimport os,sys\na=sys.argv[1:]\na=[" + quote(remote) + " if x=='https://github.com/fixture/repo.git' else x for x in a]\nos.execv(" + quote(actualGit) + ",['git']+a)\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	encrypted, err := crypto.Encrypt("fixture-token", "fixture-secret")
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	if err := store.CreateProject(ctx, &Project{
		ID:             "proj_fresh",
		Name:           "Fresh",
		RepoURL:        "https://github.com/fixture/repo",
		LocalPath:      source,
		DefaultBranch:  "main",
		EncryptedToken: encrypted,
	}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(store, git.NewClient(), "fixture-secret", filepath.Join(root, "ws"))
	p := &ProjectResponse{ID: "proj_fresh", RepoURL: "https://github.com/fixture/repo", LocalPath: source, DefaultBranch: "main"}
	ws, err := svc.ExecutionWorkspace(ctx, "late-ops-task", p)
	if err != nil {
		t.Fatal(err)
	}
	gotHead := run("-C", ws, "rev-parse", "HEAD")
	if gotHead != freshCommit {
		t.Fatalf("new worktree started from stale %s instead of fresh remote %s", gotHead, freshCommit)
	}
}
