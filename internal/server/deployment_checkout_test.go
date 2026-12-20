package server

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectDeployCheckoutPreservesTerminalWorktree(t *testing.T) {
	source, git := setupTestProjectRepo(t)
	head := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(source, "README.md"), []byte("unsaved session work"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "draft.txt"), []byte("untracked session work"), 0600); err != nil {
		t.Fatal(err)
	}
	before := git("status", "--porcelain")
	release, actual, err := prepareIsolatedDeploymentCheckout(context.Background(), source, "project", "main", head, io.Discard, nil)
	if err != nil || actual != head || release == source {
		t.Fatalf("isolated checkout = %q, %q, %v", release, actual, err)
	}
	raw, err := os.ReadFile(filepath.Join(release, "README.md"))
	if err != nil || string(raw) != "# Project Root\n" || git("status", "--porcelain") != before || git("rev-parse", "HEAD") != head {
		t.Fatalf("release copied or rewrote working changes: %s %v", raw, err)
	}
	t.Cleanup(func() { os.RemoveAll(release) })
}
