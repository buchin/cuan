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
