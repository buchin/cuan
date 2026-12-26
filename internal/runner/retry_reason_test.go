package runner

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestRetryReasonForAttemptExtractsReason(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	if err := store.CreateTask(ctx, &task.Task{ID: "task_1", Title: "Test", Status: task.TaskStatusDoing}); err != nil {
		t.Fatal(err)
	}
	att1 := "att_1"
	att2 := "att_2"
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID:           "act_1",
		TaskID:       "task_1",
		AttemptID:    &att1,
		ActivityType: task.ActivityTypeRetried,
		Message:      "Attempt att_1 explicitly retried (attempt #2) by owner. Reason: Owner approved Option 1.",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID:           "act_2",
		TaskID:       "task_1",
		AttemptID:    &att2,
		ActivityType: task.ActivityTypeRetried,
		Message:      "Attempt att_2 explicitly retried (attempt #3) by owner.",
	}); err != nil {
		t.Fatal(err)
	}

	svc := &RunnerService{taskStore: store}
	if got := svc.retryReasonForAttempt(ctx, "task_1", att1); got != "Owner approved Option 1." {
		t.Fatalf("got %q, want %q", got, "Owner approved Option 1.")
	}
	if got := svc.retryReasonForAttempt(ctx, "task_1", att2); got != "" {
		t.Fatalf("expected empty reason for att2, got %q", got)
	}
	if got := svc.retryReasonForAttempt(ctx, "task_1", "missing"); got != "" {
		t.Fatalf("expected empty reason for missing attempt, got %q", got)
	}
}
