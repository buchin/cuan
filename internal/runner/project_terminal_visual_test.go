package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProjectTerminalVisualSnapshotSelectsChangesWithoutTouchingSource(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@cuan.invalid", "-c", "commit.gpgSign=false"}, args...)...)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, data)
		}
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init")
	write("include.txt", "base")
	write("other.txt", "base")
	run("add", ".")
	run("commit", "-m", "Base")
	write("include.txt", "selected")
	write("other.txt", "staged unrelated")
	run("add", "other.txt")
	write("new.txt", "selected new file")
	write("scratch.txt", "unselected new file")
	before, err := repositoryFingerprint(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	root, base, commit, tree, err := prepareProjectTerminalVisualSnapshot(ctx, repo, t.TempDir(), []string{"include.txt", "new.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if base == commit || tree == "" {
		t.Fatal("expected private snapshot commit and tree")
	}
	for name, want := range map[string]string{"include.txt": "selected\n", "new.txt": "selected new file\n", "other.txt": "base\n"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Fatalf("snapshot %s: %q %v", name, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "scratch.txt")); !os.IsNotExist(err) {
		t.Fatal("unselected file leaked into snapshot")
	}
	after, err := repositoryFingerprint(ctx, repo)
	if err != nil || before != after {
		t.Fatal("visual snapshot changed the terminal repository")
	}
}
