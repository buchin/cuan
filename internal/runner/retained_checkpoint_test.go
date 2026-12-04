package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
)

// A retry used to be told only that "a resumed task may have older commits", so
// it repeated the approved implementation and the earlier commit was lost. The
// branch must be resumed, not recreated: name the retained checkpoint.
func TestRetainedTaskCheckpointNamesThePriorAttemptCommit(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "project")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) string {
		out, err := execGit(t, dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(base, "init", "-b", "main")
	runGit(base, "config", "user.email", "fixture@example.com")
	runGit(base, "config", "user.name", "Fixture")
	if err := os.WriteFile(filepath.Join(base, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(base, "add", ".")
	runGit(base, "commit", "-m", "project baseline")
	baseline := runGit(base, "rev-parse", "HEAD")

	client := git.NewClient()
	ws, err := client.PrepareTaskWorkspace(context.Background(), git.WorkspaceConfig{
		TaskID:            "task_retained",
		BaseRepoDir:       base,
		WorkspacesBaseDir: filepath.Join(root, "workspaces"),
		BranchName:        "task/retained",
		DefaultBranch:     "main",
		AuthorName:        "Fixture",
		AuthorEmail:       "fixture@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{RunnerID: "fixture", WorkspacesDir: filepath.Join(root, "workspaces")}, nil)
	r.gitClient = client

	// A branch that holds only the pinned baseline has no retained checkpoint.
	if got := r.retainedTaskCheckpoint(context.Background(), ws); got != "" {
		t.Fatalf("a fresh branch must not report a retained checkpoint, got %q", got)
	}

	// The prior attempt's checkpoint on the task branch is what must be named.
	if err := os.WriteFile(filepath.Join(ws.Path, "feature.go"), []byte("package app\n\n// approved change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	priorCommit, err := client.CommitChanges(context.Background(), ws.Path, "feat: approved change", "Fixture", "fixture@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if priorCommit == baseline || !git.IsCommitHash(priorCommit) {
		t.Fatalf("fixture did not leave a distinct commit: %q", priorCommit)
	}
	if got := r.retainedTaskCheckpoint(context.Background(), ws); got != priorCommit {
		t.Fatalf("retained checkpoint = %q, want the prior attempt commit %q", got, priorCommit)
	}
}

// A respawned workspace resumes the task branch in place. This is the invariant
// behind the prompt: the next attempt inherits the commit instead of starting over.
func TestRetainedWorkspaceResumesTheTaskBranchCommit(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "project")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) string {
		out, err := execGit(t, dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(base, "init", "-b", "main")
	runGit(base, "config", "user.email", "fixture@example.com")
	runGit(base, "config", "user.name", "Fixture")
	if err := os.WriteFile(filepath.Join(base, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(base, "add", ".")
	runGit(base, "commit", "-m", "project baseline")

	client := git.NewClient()
	cfg := git.WorkspaceConfig{
		TaskID:            "task_resume",
		BaseRepoDir:       base,
		WorkspacesBaseDir: filepath.Join(root, "workspaces"),
		BranchName:        "task/resume",
		DefaultBranch:     "main",
		AuthorName:        "Fixture",
		AuthorEmail:       "fixture@example.com",
	}
	ws, err := client.PrepareTaskWorkspace(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, "feature.go"), []byte("package app\n\n// approved change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	priorCommit, err := client.CommitChanges(context.Background(), ws.Path, "feat: approved change", "Fixture", "fixture@example.com")
	if err != nil {
		t.Fatal(err)
	}

	resumed, err := client.PrepareTaskWorkspace(context.Background(), cfg)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	head, err := client.GetLatestCommitSHA(context.Background(), resumed.Path)
	if err != nil {
		t.Fatal(err)
	}
	// A resumed branch may carry a reconciliation commit on top of the prior
	// attempt's work; what matters is that the work is retained, not discarded.
	contained, err := client.CommitContained(context.Background(), resumed.Path, priorCommit, head)
	if err != nil || !contained {
		t.Fatalf("resumed workspace dropped the prior attempt commit %q (head %q): %v", priorCommit, head, err)
	}
	if data, err := os.ReadFile(filepath.Join(resumed.Path, "feature.go")); err != nil || !strings.Contains(string(data), "approved change") {
		t.Fatalf("resumed workspace lost the retained change: %v %q", err, string(data))
	}
}

func execGit(t *testing.T, dir string, args ...string) ([]byte, error) {
	t.Helper()
	return exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
}
