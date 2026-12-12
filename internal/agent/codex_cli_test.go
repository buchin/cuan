package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexWorkspaceTrustLeavesRepositoryConfigurationForUserConsent(t *testing.T) {
	repo, worktree := t.TempDir(), filepath.Join(t.TempDir(), "Task worktree")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "--allow-empty", "-qm", "Fixture")
	git("worktree", "add", "--detach", worktree, "HEAD")
	canonical, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		t.Fatal(err)
	}
	if args := CodexWorkspaceTrustArgs(worktree); len(args) != 2 || !strings.Contains(args[1], canonical) {
		t.Fatalf("Fresh workspace did not receive a scoped trust decision: %q", args)
	}
	if err := os.Mkdir(filepath.Join(repo, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, worktree} {
		if args := CodexWorkspaceTrustArgs(dir); len(args) != 0 {
			t.Fatalf("Cuan implicitly trusted repository configuration for %q: %q", dir, args)
		}
	}
}
