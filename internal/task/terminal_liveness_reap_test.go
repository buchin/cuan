package task

import (
	"context"
	"testing"
	"time"
)

// A terminal task whose last agent attempt just ended is not abandoned. The
// reaper used to decide staleness with LEAST(updated_at, created_at), which is
// always created_at, so any terminal older than five minutes was cancelled the
// moment it had no running attempt - while its PTY was still alive. Production
// task_c6ee87d49562 was cancelled two seconds after its attempt failed on a
// provider quota, and the UI reported the live session as stopped.
func TestReconcileKeepsFreshTerminalTask(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	now := time.Now().UTC()

	created, err := svc.CreateTask(ctx, "user", CreateTaskRequest{
		Title:        "Terminal · fresh",
		ProjectIDs:   []string{"p_term"},
		Instructions: "Interactive terminal session",
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := TaskStatusDoing
	if _, err := svc.UpdateTask(ctx, created.ID, "user", UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}

	// The task was created hours ago but its attempt ended seconds ago.
	store.mu.Lock()
	if tt := store.tasks[created.ID]; tt != nil {
		tt.CreatedAt = now.Add(-20 * time.Hour)
		tt.UpdatedAt = now.Add(-2 * time.Second)
	}
	store.mu.Unlock()

	if err := svc.ReconcileOrphanLaunches(ctx, now); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	updated, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status == TaskStatusCancelled {
		t.Fatal("a terminal with activity seconds ago must not be reaped")
	}
}

// Staleness alone is not enough: a live PTY means the session is still in use
// even when nothing wrote to the task row for a while.
func TestReconcileKeepsStaleTerminalWhilePtyAlive(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	now := time.Now().UTC()

	created, err := svc.CreateTask(ctx, "user", CreateTaskRequest{
		Title:        "Terminal · still open",
		ProjectIDs:   []string{"p_term"},
		Instructions: "Interactive terminal session",
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := TaskStatusBlocked
	if _, err := svc.UpdateTask(ctx, created.ID, "user", UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	if tt := store.tasks[created.ID]; tt != nil {
		tt.CreatedAt = now.Add(-20 * time.Hour)
		tt.UpdatedAt = now.Add(-30 * time.Minute)
	}
	store.mu.Unlock()

	alive := func(id string) bool { return id == created.ID }
	if err := svc.ReconcileOrphanLaunches(ctx, now, alive); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	updated, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status == TaskStatusCancelled {
		t.Fatal("a terminal whose PTY is still alive must not be reaped")
	}

	// The same task is genuinely abandoned once the socket is gone.
	if err := svc.ReconcileOrphanLaunches(ctx, now, func(string) bool { return false }); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	abandoned, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if abandoned.Status != TaskStatusCancelled {
		t.Fatalf("a stale terminal with no live PTY must be reaped, got %q", abandoned.Status)
	}
}
