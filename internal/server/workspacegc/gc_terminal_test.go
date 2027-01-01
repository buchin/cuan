package workspacegc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	projectpkg "github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestRunTerminalTaskWorkspaceGC_PrunesDoneWithIgnoredArtifactsAndProtectsActive(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	projectsDir := filepath.Join(root, "projects")
	repoDir := filepath.Join(projectsDir, "termapi")
	wsBase := filepath.Join(projectsDir, "task-workspaces")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wsBase, 0755); err != nil {
		t.Fatal(err)
	}
	resolvedRepo, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	projStore := projectpkg.NewMemoryStore()
	if err := projStore.CreateProject(ctx, &projectpkg.Project{
		ID:        "proj_termapi",
		Name:      "termapi",
		LocalPath: repoDir,
	}); err != nil {
		t.Fatal(err)
	}
	projSvc := projectpkg.NewService(projStore, nil, "", projectsDir)

	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	doneTask, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Finished task"})
	if err != nil {
		t.Fatal(err)
	}
	doneTask.Status = task.TaskStatusDone
	if err := taskStore.UpdateTask(ctx, doneTask); err != nil {
		t.Fatal(err)
	}
	doingTask, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Active task"})
	if err != nil {
		t.Fatal(err)
	}
	doingStatus := task.TaskStatusDoing
	if _, err := taskSvc.UpdateTask(ctx, doingTask.ID, "owner", task.UpdateTaskRequest{Status: &doingStatus}); err != nil {
		t.Fatal(err)
	}

	keyFor := func(id string) string {
		sum := sha256.Sum256([]byte(id + "\x00" + resolvedRepo))
		return hex.EncodeToString(sum[:])
	}
	doneDir := filepath.Join(wsBase, keyFor(doneTask.ID))
	doingDir := filepath.Join(wsBase, keyFor(doingTask.ID))
	oldTime := time.Now().Add(-12 * time.Hour)
	for _, dir := range []string{doneDir, doingDir} {
		if err := os.MkdirAll(filepath.Join(dir, "vendor"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_ENV=local\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	r := &Runner{
		Cfg:        &config.Config{ProjectsDir: projectsDir},
		ProjectSvc: projSvc,
		TaskSvc:    taskSvc,
	}
	pruned := r.RunTerminalTaskWorkspaceGC(wsBase, 6*time.Hour, 25)
	if pruned != 1 {
		t.Fatalf("expected 1 terminal workspace pruned, got %d", pruned)
	}
	if _, err := os.Stat(doneDir); !os.IsNotExist(err) {
		t.Fatalf("expected done task workspace with ignored files removed, got err=%v", err)
	}
	if _, err := os.Stat(doingDir); err != nil {
		t.Fatalf("expected doing task workspace protected, got err=%v", err)
	}
}
