package task

import (
	"context"
	"testing"
	"time"
)

// Cancelling is an owner decision, not evidence that the work is defective.
// Four production tasks sat in "blocked" with zero failed attempts only because
// the owner cancelled them, so the board showed a failure that never happened.
func TestCancelReturnsTaskToQueueNotBlocked(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	created, _ := svc.CreateTask(ctx, "fixture", CreateTaskRequest{Title: "Cancel me"})
	if _, err := svc.CreateAttempt(ctx, created.ID, "owner", CreateAttemptRequest{RunnerID: "local_terminal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelTask(ctx, created.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != TaskStatusCancelled {
		t.Fatalf("cancelled task should be recorded as cancelled, got %q", detail.Status)
	}
	if detail.LatestAttempt.Status != AttemptStatusCanceled {
		t.Fatalf("attempt should be recorded as cancelled, got %q", detail.LatestAttempt.Status)
	}
}

// Returning a cancelled task to the queue must not hide an unknown outcome. An
// attempt whose process died without a result is still a blocker, otherwise the
// board would offer to run work whose real state nobody knows.
func TestUnknownOutcomeAfterCancelStillBlocks(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	created, _ := svc.CreateTask(ctx, "fixture", CreateTaskRequest{Title: "Cancel then die"})
	first, err := svc.CreateAttempt(ctx, created.ID, "owner", CreateAttemptRequest{RunnerID: "local_terminal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateAttemptStatus(ctx, first.ID, "runner", UpdateAttemptRequest{Status: AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelTask(ctx, created.ID, "owner"); err != nil {
		t.Fatal(err)
	}

	// A later attempt loses its process without reporting an outcome.
	second, err := svc.CreateAttempt(ctx, created.ID, "owner", CreateAttemptRequest{RunnerID: "local_terminal"})
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Second)
	second.LeaseExpiresAt = &past
	if err := store.UpdateAttempt(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecoverLocalAttempts(ctx); err != nil {
		t.Fatal(err)
	}

	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LatestAttempt.Status != AttemptStatusInterrupted {
		t.Fatalf("unknown outcome should be interrupted, got %q", detail.LatestAttempt.Status)
	}
	if detail.Status != TaskStatusBlocked {
		t.Fatalf("unknown outcome must block the task, got %q", detail.Status)
	}
}

func TestCancelIdempotentOnFailedAttempt(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	created, _ := svc.CreateTask(ctx, "fixture", CreateTaskRequest{Title: "Cancel failed"})
	att, err := svc.CreateAttempt(ctx, created.ID, "owner", CreateAttemptRequest{RunnerID: "local_terminal"})
	if err != nil {
		t.Fatal(err)
	}
	// Attempt fails
	failed := AttemptStatusFailed
	if _, err := svc.UpdateAttemptStatus(ctx, att.ID, "runner", UpdateAttemptRequest{Status: failed}); err != nil {
		t.Fatal(err)
	}

	// Cancelling an already-failed attempt must be idempotent and move the task to cancelled
	blocked := TaskStatusBlocked
	if _, err := svc.UpdateTask(ctx, created.ID, "runner", UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}

	cancelledAtt, err := svc.CancelTask(ctx, created.ID, "owner")
	if err != nil {
		t.Fatalf("expected cancel to succeed idempotently on failed attempt, got error: %v", err)
	}
	if !cancelledAtt.CancelRequested {
		t.Fatalf("expected cancel requested to be set on attempt")
	}
	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != TaskStatusCancelled {
		t.Fatalf("cancelled task should be recorded as cancelled, got %q", detail.Status)
	}
	if eff := EffectiveStatus(detail.Status, detail.LatestAttempt.Status, ""); eff != "canceled" {
		t.Fatalf("expected effective status canceled, got %q", eff)
	}
	backlogItems, err := svc.ListTasks(ctx, TaskFilter{Status: TaskStatusBacklog})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range backlogItems {
		if item.ID == created.ID {
			t.Fatalf("cancelled task %s must not appear in backlog", created.ID)
		}
	}
}
