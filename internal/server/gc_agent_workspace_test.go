package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

// data/workspaces/<taskID> grew without bound because only its sibling
// task-workspaces had a GC. This pins the new sweep: a terminal task's stale
// workspace is removed, while a still-active task's workspace and the shared
// "verification" tree are always kept.
func TestAgentWorkspaceGCPrunesOnlyStaleTerminalTasks(t *testing.T) {
	base := t.TempDir()
	store := task.NewMemoryStore()
	svc := task.NewService(store, nil)
	ctx := context.Background()

	// Use CreateTask's returned ids so the directory names match real tasks.
	doneTask, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "proj", Title: "done", Instructions: "x", Status: task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	if _, err := svc.UpdateTask(ctx, doneTask.ID, "owner", task.UpdateTaskRequest{Status: &review}); err != nil {
		t.Fatal(err)
	}
	done := task.TaskStatusDone
	if _, err := svc.UpdateTask(ctx, doneTask.ID, "owner", task.UpdateTaskRequest{
		Status:       &done,
		CompleteNote: stringPtr("done with verification evidence"),
		DoDChecklist: &[]task.DoDItem{{ID: "d1", Text: "works", Completed: true}},
	}); err != nil {
		t.Fatal(err)
	}

	activeTask, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "proj", Title: "active", Instructions: "x", Status: task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := svc.UpdateTask(ctx, activeTask.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-72 * time.Hour)
	mustDir := func(name string) string {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}
	doneDir := mustDir(doneTask.ID)
	activeDir := mustDir(activeTask.ID)
	verifiedDir := mustDir("verification")

	s := &Server{cfg: &config.Config{WorkspacesDir: base}, taskSvc: svc}
	s.runAgentWorkspaceGC(48 * time.Hour)

	if _, err := os.Stat(doneDir); !os.IsNotExist(err) {
		t.Fatalf("stale terminal task workspace %s should have been pruned (err=%v)", doneDir, err)
	}
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("active task workspace %s must be kept: %v", activeDir, err)
	}
	if _, err := os.Stat(verifiedDir); err != nil {
		t.Fatalf("shared verification tree must never be pruned: %v", err)
	}
}

func stringPtr(s string) *string { return &s }
