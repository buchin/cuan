package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A read-only audit must be able to prove its own repository did not change. The
// audit used to fingerprint a shared operational checkout that unrelated builds
// write to, so three production audits failed for reasons they never caused.
// These tests pin the primitives that let the audit run in its own snapshot.
func TestHasGitDir(t *testing.T) {
	dir := t.TempDir()
	if HasGitDir(dir) {
		t.Fatal("a plain directory is not a git work tree")
	}
	if HasGitDir("") {
		t.Fatal("empty path is not a git work tree")
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !HasGitDir(dir) {
		t.Fatal("a directory with .git must be recognised")
	}
}

func TestSnapshotHeadMatchesCheckedOutCommit(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", ".")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "init")

	c := NewClient()
	head, err := c.SnapshotHead(t.Context(), dir)
	if err != nil {
		t.Fatalf("SnapshotHead: %v", err)
	}
	if len(head) != 40 {
		t.Fatalf("expected a full commit sha, got %q", head)
	}
}

func TestSnapshotRefOrHeadPrefersRemoteTrackingBranch(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q", ".")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "stale head")
	c := NewClient()
	staleHead, err := c.SnapshotHead(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Create a newer commit on refs/remotes/origin/dev while leaving HEAD on staleHead.
	run("checkout", "-q", "-b", "origin-dev-tmp")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "fresh remote dev")
	freshSHA, err := c.SnapshotHead(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	run("update-ref", "refs/remotes/origin/dev", freshSHA)
	run("checkout", "-q", "--detach", staleHead)

	got, err := c.SnapshotRefOrHead(t.Context(), dir, "dev")
	if err != nil {
		t.Fatalf("SnapshotRefOrHead(dev): %v", err)
	}
	if got != freshSHA {
		t.Fatalf("expected refreshed origin/dev %s, got %s", freshSHA, got)
	}
	fallback, err := c.SnapshotRefOrHead(t.Context(), dir, "missing")
	if err != nil {
		t.Fatalf("SnapshotRefOrHead(missing): %v", err)
	}
	if fallback != staleHead {
		t.Fatalf("expected fallback to HEAD %s, got %s", staleHead, fallback)
	}
	emptyBranch, err := c.SnapshotRefOrHead(t.Context(), dir, "")
	if err != nil {
		t.Fatalf("SnapshotRefOrHead(empty): %v", err)
	}
	if emptyBranch != staleHead {
		t.Fatalf("expected empty branch fallback to HEAD %s, got %s", staleHead, emptyBranch)
	}
}
