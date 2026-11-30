package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareTaskWorkspaceFromLocalRepository(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "proj_local")
	createTestBaseRepo(t, base)

	client := NewClient()
	ws, err := client.PrepareTaskWorkspace(context.Background(), WorkspaceConfig{
		TaskID:            "msg_local_workspace",
		ProjectID:         "proj_local",
		BaseRepoDir:       base,
		WorkspacesBaseDir: filepath.Join(root, "workspaces"),
		BranchName:        "cuan/task-local",
		DefaultBranch:     "main",
		RemoteURL:         "file://" + base,
	})
	if err != nil {
		t.Fatalf("PrepareTaskWorkspace must prepare a workspace from an archive repository: %v", err)
	}
	if ws.Path == "" || ws.Path == base {
		t.Fatalf("expected an isolated workspace, got %q", ws.Path)
	}
	if _, err := os.Stat(filepath.Join(ws.Path, "README.md")); err != nil {
		t.Errorf("expected the project file inside the task workspace: %v", err)
	}
	branch := strings.TrimSpace(retentionGit(t, ws.Path, "symbolic-ref", "--short", "HEAD"))
	if branch != "cuan/task-local" {
		t.Errorf("expected the task branch, got %q", branch)
	}
	if !IsCommitHash(ws.BaseCommit) {
		t.Errorf("expected a pinned base commit, got %q", ws.BaseCommit)
	}
}
