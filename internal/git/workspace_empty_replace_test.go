package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPrepareTaskWorkspaceReplacesEmptyWorkspaceWithHarnessScaffolding(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	baseRepoDir := filepath.Join(root, "base")
	workspacesDir := filepath.Join(root, "workspaces")
	taskID := "task_empty_harness"

	if err := os.MkdirAll(baseRepoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", args, err, out)
		}
	}
	run(baseRepoDir, "init", "-b", "main")
	run(baseRepoDir, "config", "user.name", "Test")
	run(baseRepoDir, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(baseRepoDir, "composer.json"), []byte(`{"name":"buchin/dojo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	run(baseRepoDir, "add", "composer.json")
	run(baseRepoDir, "commit", "-m", "initial commit")

	// Simulate an empty 0-commit workspace left behind before the repo was
	// connected, with only untracked harness scaffolding (.agents, .gemini).
	staleWorkspace := filepath.Join(workspacesDir, taskID)
	if err := os.MkdirAll(filepath.Join(staleWorkspace, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staleWorkspace, ".gemini", "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(staleWorkspace, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(staleWorkspace, ".agents", "mcp_config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleWorkspace, ".gemini", "config", "mcp_config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	client := NewClient()
	ws, err := client.PrepareTaskWorkspace(ctx, WorkspaceConfig{
		TaskID:            taskID,
		BaseRepoDir:       baseRepoDir,
		WorkspacesBaseDir: workspacesDir,
		DefaultBranch:     "main",
	})
	if err != nil {
		t.Fatalf("PrepareTaskWorkspace failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "composer.json")); err != nil {
		t.Fatalf("expected stale empty workspace with harness scaffolding to be replaced by cloned repo, got: %v", err)
	}
}
