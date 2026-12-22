package server

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
)

func TestServer_GCSchedulers(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "cuan-gc-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	s := &Server{
		cfg: &config.Config{
			ProjectsDir: tmpDir,
		},
	}

	// 1. Task workspace GC: with empty/non-existent task-workspaces
	s.runTaskWorkspaceGC()

	// 2. Release GC: non-existent /opt/cuan/releases should return cleanly
	s.runReleaseGC()

	// 3. Log GC: non-existent /var/log/nginx & postgresql should return cleanly
	s.runLogGC()
}

func TestTaskWorkspaceGC_SkipsBranchPruningForRepositorylessProject(t *testing.T) {
	tmpDir := t.TempDir()
	projectDir := filepath.Join(tmpDir, "proj_empty")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", projectDir, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("initialize empty project workspace: %s (%v)", out, err)
	}

	// Prove this repository shape is exactly what makes unconditional branch
	// pruning fail: a local .git directory exists, but HEAD has no commit.
	if _, err := git.NewClient().PruneMergedCuanBranches(context.Background(), projectDir, "main"); err == nil {
		t.Fatal("expected branch pruning of an empty repository to fail on unborn HEAD")
	}

	store := project.NewMemoryStore()
	if err := store.CreateProject(context.Background(), &project.Project{
		ID: "proj_empty", Name: "Empty workspace", LocalPath: projectDir, DefaultBranch: "main",
	}); err != nil {
		t.Fatal(err)
	}
	svc := project.NewService(store, nil, "", tmpDir)

	var logs bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousWriter) })

	server := &Server{cfg: &config.Config{ProjectsDir: tmpDir}, projectSvc: svc}
	server.runTaskWorkspaceGC()
	if strings.Contains(logs.String(), "branch prune error for proj_empty") {
		t.Fatalf("GC should skip repositoryless project branches, logs: %s", logs.String())
	}
}

func TestServer_ReleaseGC_RetentionLogic(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "cuan-release-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create 5 dummy release dirs
	now := time.Now()
	for i := 1; i <= 5; i++ {
		relPath := filepath.Join(tmpDir, "rel-"+string(rune('0'+i)))
		if err := os.MkdirAll(relPath, 0755); err != nil {
			t.Fatalf("failed to mkdir: %v", err)
		}
		mod := now.Add(time.Duration(i) * time.Hour)
		_ = os.Chtimes(relPath, mod, mod)
	}
}
