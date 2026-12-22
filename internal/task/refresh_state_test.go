package task

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRefreshStateTracksTaskAttemptAndActivities(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	updatedAt := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	if err := store.CreateTask(ctx, &Task{ID: "task-refresh", Status: TaskStatusDoing, CreatedAt: updatedAt}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &TaskAttempt{ID: "attempt-refresh", TaskID: "task-refresh", AttemptNumber: 1, Status: AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateActivity(ctx, &TaskActivity{ID: "activity-refresh", TaskID: "task-refresh", ActivityType: "progress", Message: "Saved progress"}); err != nil {
		t.Fatal(err)
	}

	state, err := NewService(store, nil).RefreshState(ctx, "task-refresh")
	if err != nil {
		t.Fatal(err)
	}
	if state.TaskID != "task-refresh" || state.UpdatedAt != updatedAt || state.Status != TaskStatusDoing {
		t.Fatalf("unexpected task refresh state: %#v", state)
	}
	if state.LatestAttemptID != "attempt-refresh" || state.LatestAttemptStatus != AttemptStatusRunning || state.ActivityCount != 1 {
		t.Fatalf("refresh state omitted the detail change token: %#v", state)
	}
}

func TestRefreshStateReturnsNotFound(t *testing.T) {
	_, err := NewService(NewMemoryStore(), nil).RefreshState(context.Background(), "missing")
	if !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}
}
