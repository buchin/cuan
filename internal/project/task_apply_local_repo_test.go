package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsLocalGitRepository(t *testing.T) {
	emptyDir := t.TempDir()
	if isLocalGitRepository(emptyDir) {
		t.Fatalf("expected empty dir %q not to be a git repository", emptyDir)
	}
	if isLocalGitRepository("") {
		t.Fatal("expected empty path not to be a git repository")
	}

	repoDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(repoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if !isLocalGitRepository(repoDir) {
		t.Fatalf("expected dir with .git %q to be a git repository", repoDir)
	}
}

func TestIsLocalGitRepositoryWhitespace(t *testing.T) {
	if isLocalGitRepository("   ") {
		t.Fatal("expected whitespace path not to be a git repository")
	}
}
