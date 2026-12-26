package runner

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestCompleteRequeuesFailedAttemptWithRequeueFeedback(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)
	svc := &RunnerService{store: runnerStore, taskStore: taskStore}

	now := time.Now().UTC()
	if err := taskStore.CreateTask(ctx, &task.Task{
		ID:                "task_requeue",
		Title:             "Test conflict requeue",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
		AssignedAgent:     "agent_cuan",
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_1",
		TaskID:        "task_requeue",
		RunnerID:      "runner-01",
		AgentName:     "agent_cuan",
		Status:        task.AttemptStatusRunning,
		AttemptNumber: 1,
		StartedAt:     &now,
		CreatedAt:     now,
	}); err != nil {
		t.Fatal(err)
	}

	feedback := "Resolve merge conflict against dev in your isolated task worktree for files: foo.go."
	if _, err := svc.Complete(ctx, "att_1", CompleteAttemptRequest{
		RunnerID:        "runner-01",
		Status:          task.AttemptStatusFailed,
		ExitCode:        1,
		ErrorMessage:    "Reconcile conflict on dev",
		RequeueFeedback: feedback,
	}); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	gotTask, err := taskStore.GetTask(ctx, "task_requeue")
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != task.TaskStatusQueued {
		t.Fatalf("expected task status queued, got %s", gotTask.Status)
	}
	latest, err := taskStore.GetLatestAttempt(ctx, "task_requeue")
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.ID == "att_1" || latest.Status != task.AttemptStatusQueued || latest.AttemptNumber != 2 {
		t.Fatalf("unexpected next attempt: %+v", latest)
	}
	if gotReason := svc.retryReasonForAttempt(ctx, "task_requeue", latest.ID); gotReason != feedback {
		t.Fatalf("expected retry reason %q, got %q", feedback, gotReason)
	}
}
