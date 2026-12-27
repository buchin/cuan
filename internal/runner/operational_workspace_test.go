package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// An ops attempt must run in a directory that exists. The provider CLI is
// started with this path as its working directory, and exec refuses to start a
// process when it is missing, so a project without a provisioned workspace
// failed before the agent could act. The OSS "default" project stores no local
// path at all.
func TestOperationalWorkingDirCreatesMissingProjectWorkspace(t *testing.T) {
	projectsDir := t.TempDir()
	claim := ClaimTaskResponse{Task: &task.Task{ID: "ops-task", ProjectID: "default", ExecutionCategory: task.ExecutionCategoryOps}}

	dir, err := operationalWorkingDir(projectsDir, claim, "default")
	if err != nil {
		t.Fatalf("operational working dir: %v", err)
	}
	want := filepath.Join(projectsDir, "default")
	if dir != want {
		t.Fatalf("expected %q, got %q", want, dir)
	}
	info, statErr := os.Stat(dir)
	if statErr != nil || !info.IsDir() {
		t.Fatalf("operational working dir must exist and be a directory: %v", statErr)
	}
	// The whole point is that a provider process can actually start there, so
	// prove the directory is enterable. Process cwd is shared with every other
	// test in this package, so it must be restored.
	original, wdErr := os.Getwd()
	if wdErr != nil {
		t.Fatalf("read working directory: %v", wdErr)
	}
	if chErr := os.Chdir(dir); chErr != nil {
		t.Fatalf("operational working dir is not enterable: %v", chErr)
	}
	if backErr := os.Chdir(original); backErr != nil {
		t.Fatalf("restore working directory: %v", backErr)
	}
}

// Ops work runs arbitrary host commands. The service account's home holds the
// runner's provider logins and CLI profiles, so it must never become the
// working directory of a task.
func TestOperationalWorkingDirNeverFallsBackToHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home available")
	}
	projectsDir := t.TempDir()
	dir, dirErr := operationalWorkingDir(projectsDir, ClaimTaskResponse{Task: &task.Task{ID: "ops-task"}}, "")
	if dirErr != nil {
		t.Fatalf("operational working dir: %v", dirErr)
	}
	want := filepath.Join(filepath.Clean(projectsDir), ".ops-workspace")
	if dir != want {
		t.Fatalf("operational working dir = %q, want %q", dir, want)
	}
	if dir == home || (!strings.HasPrefix(projectsDir, home+string(filepath.Separator)) && strings.HasPrefix(dir, home+string(filepath.Separator))) {
		t.Fatalf("operational working dir resolved into the service account home: %q", dir)
	}
}

// A claimed project workspace is authoritative when the project is provisioned.
func TestOperationalWorkingDirHonoursClaimedWorkspace(t *testing.T) {
	claimed := t.TempDir()
	dir, err := operationalWorkingDir(t.TempDir(), ClaimTaskResponse{WorkingDir: claimed}, "proj")
	if err != nil {
		t.Fatalf("operational working dir: %v", err)
	}
	if dir != filepath.Clean(claimed) {
		t.Fatalf("expected the claimed workspace %q, got %q", claimed, dir)
	}
}

// A symlinked or file-shaped path must be refused rather than silently used.
func TestOperationalWorkingDirRefusesUnusablePath(t *testing.T) {
	projectsDir := t.TempDir()
	filePath := filepath.Join(projectsDir, "default")
	if err := os.WriteFile(filePath, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := operationalWorkingDir(projectsDir, ClaimTaskResponse{}, "default"); err == nil {
		t.Fatal("expected a file-shaped operational workspace to be refused")
	}
}
