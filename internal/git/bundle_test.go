package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateAndImportBranchBundle(t *testing.T) {
	ctx := context.Background()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
		return strings.TrimSpace(string(out))
	}

	// Create shared baseline commit
	remoteDir := t.TempDir()
	runnerDir := t.TempDir()
	serverDir := t.TempDir()

	runGit(remoteDir, "init", "--bare", "-b", "dev")
	runGit(runnerDir, "clone", remoteDir, ".")
	runGit(runnerDir, "checkout", "-b", "task/msg_test")
	if err := os.WriteFile(filepath.Join(runnerDir, "a.txt"), []byte("base\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(runnerDir, "add", "a.txt")
	runGit(runnerDir, "commit", "-m", "base")
	baseCommit := runGit(runnerDir, "rev-parse", "HEAD")
	runGit(runnerDir, "push", "origin", "task/msg_test")

	// Server workspace starts at baseCommit (Attempt 1)
	runGit(serverDir, "clone", "-b", "task/msg_test", remoteDir, ".")
	if got := runGit(serverDir, "rev-parse", "HEAD"); got != baseCommit {
		t.Fatalf("server baseline mismatch: %s != %s", got, baseCommit)
	}

	// Remote runner creates Attempt 3 commit without pushing
	if err := os.WriteFile(filepath.Join(runnerDir, "b.txt"), []byte("from-instabox\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(runnerDir, "add", "b.txt")
	runGit(runnerDir, "commit", "-m", "attempt 3")
	newCommit := runGit(runnerDir, "rev-parse", "HEAD")

	client := NewClient()
	bundlePath, cleanup, err := client.CreateBranchBundle(ctx, runnerDir, "task/msg_test", newCommit)
	if err != nil {
		t.Fatalf("CreateBranchBundle failed: %v", err)
	}
	defer cleanup()

	// Reject mismatched expectedCommit
	fBad, err := os.Open(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	defer fBad.Close()
	if err := client.ImportBranchBundle(ctx, serverDir, fBad, "task/msg_test", baseCommit); err == nil {
		t.Fatal("expected ImportBranchBundle to reject mismatched commit")
	}

	// Accept matching expectedCommit and advance server workspace HEAD
	fGood, err := os.Open(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	defer fGood.Close()
	if err := client.ImportBranchBundle(ctx, serverDir, fGood, "task/msg_test", newCommit); err != nil {
		t.Fatalf("ImportBranchBundle failed: %v", err)
	}
	if got := runGit(serverDir, "rev-parse", "HEAD"); got != newCommit {
		t.Fatalf("expected server HEAD=%s, got %s", newCommit, got)
	}
}
