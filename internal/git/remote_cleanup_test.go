package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitTestCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
	}
	return strings.TrimSpace(string(out))
}

func TestDeleteMergedRemoteTaskBranches_OnlyDeletesMergedTaskBranches(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	work := filepath.Join(root, "work")

	if err := os.MkdirAll(remote, 0755); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, remote, "init", "--bare", "-b", "main")
	runGitTestCmd(t, root, "clone", remote, work)
	runGitTestCmd(t, work, "config", "user.name", "Test")
	runGitTestCmd(t, work, "config", "user.email", "test@example.com")

	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, work, "add", "a.txt")
	runGitTestCmd(t, work, "commit", "-m", "initial")
	runGitTestCmd(t, work, "push", "-u", "origin", "main")

	// Merged task branch (should be deleted).
	runGitTestCmd(t, work, "checkout", "-b", "task/merged-1")
	if err := os.WriteFile(filepath.Join(work, "b.txt"), []byte("merged\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, work, "add", "b.txt")
	runGitTestCmd(t, work, "commit", "-m", "merged task")
	runGitTestCmd(t, work, "push", "-u", "origin", "task/merged-1")
	runGitTestCmd(t, work, "checkout", "main")
	runGitTestCmd(t, work, "merge", "--ff-only", "task/merged-1")
	runGitTestCmd(t, work, "push", "origin", "main")

	// Unmerged task branch (MUST be preserved).
	runGitTestCmd(t, work, "checkout", "-b", "task/open-2")
	if err := os.WriteFile(filepath.Join(work, "c.txt"), []byte("open\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, work, "add", "c.txt")
	runGitTestCmd(t, work, "commit", "-m", "open task")
	runGitTestCmd(t, work, "push", "-u", "origin", "task/open-2")

	// Non-task merged branch (MUST be preserved).
	runGitTestCmd(t, work, "checkout", "main")
	runGitTestCmd(t, work, "checkout", "-b", "release/v1")
	runGitTestCmd(t, work, "push", "-u", "origin", "release/v1")

	client := NewClient()
	deleted, err := client.DeleteMergedRemoteTaskBranches(ctx, work, "file://"+remote, "main", "dummy-token")
	if err != nil {
		t.Fatalf("DeleteMergedRemoteTaskBranches failed: %v", err)
	}
	if len(deleted) != 1 || deleted[0] != "task/merged-1" {
		t.Fatalf("expected only task/merged-1 deleted, got %v", deleted)
	}

	remaining := runGitTestCmd(t, remote, "branch", "--list")
	if strings.Contains(remaining, "task/merged-1") {
		t.Fatalf("merged task branch still present on remote:\n%s", remaining)
	}
	for _, keep := range []string{"main", "task/open-2", "release/v1"} {
		if !strings.Contains(remaining, keep) {
			t.Fatalf("expected %q preserved on remote, got:\n%s", keep, remaining)
		}
	}
}

func TestFetchAndRebaseOntoRemoteBranch_RebasesCleanlyAndAbortsOnConflict(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	cloneA := filepath.Join(root, "a")
	cloneB := filepath.Join(root, "b")

	if err := os.MkdirAll(remote, 0755); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, remote, "init", "--bare", "-b", "main")
	runGitTestCmd(t, root, "clone", remote, cloneA)
	runGitTestCmd(t, cloneA, "config", "user.name", "A")
	runGitTestCmd(t, cloneA, "config", "user.email", "a@example.com")
	if err := os.WriteFile(filepath.Join(cloneA, "shared.txt"), []byte("base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, cloneA, "add", "shared.txt")
	runGitTestCmd(t, cloneA, "commit", "-m", "base")
	runGitTestCmd(t, cloneA, "push", "-u", "origin", "main")

	runGitTestCmd(t, root, "clone", remote, cloneB)
	runGitTestCmd(t, cloneB, "config", "user.name", "B")
	runGitTestCmd(t, cloneB, "config", "user.email", "b@example.com")

	// Diverge cleanly: A writes a.txt, B writes b.txt.
	if err := os.WriteFile(filepath.Join(cloneA, "a.txt"), []byte("from A\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, cloneA, "add", "a.txt")
	runGitTestCmd(t, cloneA, "commit", "-m", "commit A")
	runGitTestCmd(t, cloneA, "push", "origin", "main")

	if err := os.WriteFile(filepath.Join(cloneB, "b.txt"), []byte("from B\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, cloneB, "add", "b.txt")
	runGitTestCmd(t, cloneB, "commit", "-m", "commit B")

	client := NewClient()
	rebasedHead, err := client.FetchAndRebaseOntoRemoteBranch(ctx, cloneB, "file://"+remote, "main", "dummy-token")
	if err != nil || !IsCommitHash(rebasedHead) {
		t.Fatalf("expected clean rebase, got head=%q err=%v", rebasedHead, err)
	}
	runGitTestCmd(t, cloneB, "push", "origin", rebasedHead+":refs/heads/main")
	if _, statErr := os.Stat(filepath.Join(cloneB, "a.txt")); statErr != nil {
		t.Fatalf("expected rebased cloneB to contain a.txt from A: %v", statErr)
	}

	// Conflict case: A and B modify the same line of shared.txt.
	runGitTestCmd(t, cloneA, "pull", "--ff-only", "origin", "main")
	if err := os.WriteFile(filepath.Join(cloneA, "shared.txt"), []byte("from A conflict\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, cloneA, "add", "shared.txt")
	runGitTestCmd(t, cloneA, "commit", "-m", "A conflict")
	runGitTestCmd(t, cloneA, "push", "origin", "main")

	if err := os.WriteFile(filepath.Join(cloneB, "shared.txt"), []byte("from B conflict\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, cloneB, "add", "shared.txt")
	runGitTestCmd(t, cloneB, "commit", "-m", "B conflict")

	_, conflictErr := client.FetchAndRebaseOntoRemoteBranch(ctx, cloneB, "file://"+remote, "main", "dummy-token")
	if conflictErr == nil || !strings.Contains(conflictErr.Error(), "shared.txt") {
		t.Fatalf("expected explicit conflict error mentioning shared.txt, got %v", conflictErr)
	}
	if dirty, _ := client.WorktreeHasForeignChanges(ctx, cloneB); dirty {
		t.Fatal("expected rebase --abort to leave worktree clean after conflict")
	}
}
