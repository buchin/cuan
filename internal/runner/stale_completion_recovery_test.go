package runner

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestExpiredLeasePreservesValidQueuedLaunchRevision(t *testing.T) {
	ctx := context.Background()
	tasks := task.NewMemoryStore()
	store := NewMemoryStore(tasks)
	now := time.Now().UTC()
	expired := now.Add(-time.Minute)

	revisedInstructions := "revised instructions with push enabled"
	tk := &task.Task{
		ID:                "task-rev-1",
		Title:             "Revised work",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      revisedInstructions,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := tasks.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if err := tasks.CreateAttempt(ctx, &task.TaskAttempt{
		ID:             "att-old-1",
		TaskID:         tk.ID,
		RunnerID:       "runner-1",
		Status:         task.AttemptStatusRunning,
		LeaseExpiresAt: &expired,
		CreatedAt:      now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "runner-1", Hostname: "host-1", Status: StatusBusy, CurrentAttemptID: "att-old-1", CurrentTaskID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	activeLaunch, err := tasks.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           tk.ID,
		ProjectID:        "proj-1",
		RequestID:        "req-1",
		OwnerID:          "owner",
		RoomID:           "91000000-0000-4000-8000-000000000001",
		SourceRequestID:  "src-1",
		AgentID:          "agent",
		InstructionsHash: task.LaunchInstructionsHash("old instructions"),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := tasks.ClaimLaunch(ctx, now, "worker-1", activeLaunch.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim failed: %v", err)
	}
	if err := tasks.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "started", now, ""); err != nil {
		t.Fatal(err)
	}
	queuedRev, err := tasks.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           tk.ID,
		ProjectID:        "proj-1",
		RequestID:        "req-2",
		OwnerID:          "owner",
		RoomID:           "91000000-0000-4000-8000-000000000001",
		SourceRequestID:  "src-2",
		AgentID:          "agent",
		InstructionsHash: task.LaunchInstructionsHash(revisedInstructions),
		CreatedAt:        now.Add(time.Second),
		AvailableAt:      now.Add(time.Second),
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	interrupted, err := store.MarkInterruptedLeases(ctx)
	if err != nil || len(interrupted) != 1 {
		t.Fatalf("expected 1 interrupted attempt, got %d (%v)", len(interrupted), err)
	}
	gotTask, err := tasks.GetTask(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != task.TaskStatusQueued {
		t.Fatalf("expected task moved back to queued when valid queued launch exists, got %q", gotTask.Status)
	}
	gotQueued, err := tasks.GetLaunch(ctx, queuedRev.ID)
	if err != nil || gotQueued.State != "queued" {
		t.Fatalf("expected newer queued launch preserved, got %+v (%v)", gotQueued, err)
	}
	gotStarted, err := tasks.GetLaunch(ctx, activeLaunch.ID)
	if err != nil || gotStarted.State != "stopped" {
		t.Fatalf("expected stale active launch stopped, got %+v (%v)", gotStarted, err)
	}
}

func TestFailRejectedCompletionSettlesAttemptAndPreservesQueuedRevision(t *testing.T) {
	ctx := context.Background()
	tasks := task.NewMemoryStore()
	store := NewMemoryStore(tasks)
	svc := NewService(store, tasks)
	now := time.Now().UTC()

	if _, err := svc.Heartbeat(ctx, HeartbeatRequest{RunnerID: "runner-1", Hostname: "host-1"}, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	revisedInstructions := "revised instructions with allow_push=true"
	tk := &task.Task{
		ID:                "task-conflict-1",
		Title:             "Stale completion recovery",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      revisedInstructions,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := tasks.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if err := tasks.CreateAttempt(ctx, &task.TaskAttempt{
		ID:        "att-queued-1",
		TaskID:    tk.ID,
		Status:    task.AttemptStatusQueued,
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := store.ClaimNextQueuedAttempt(ctx, "runner-1", 5*time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("claim attempt failed: %v", err)
	}
	queuedRev, err := tasks.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           tk.ID,
		ProjectID:        "proj-1",
		RequestID:        "req-rev",
		OwnerID:          "owner",
		RoomID:           "91000000-0000-4000-8000-000000000001",
		SourceRequestID:  "src-rev",
		AgentID:          "agent",
		InstructionsHash: task.LaunchInstructionsHash(revisedInstructions),
		CreatedAt:        now.Add(time.Second),
		AvailableAt:      now.Add(time.Second),
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	settled, err := svc.FailRejectedCompletion(ctx, claimed.ID, CompleteAttemptRequest{
		RunnerID: "runner-1",
		Status:   task.AttemptStatusSucceeded,
		ExitCode: 0,
	}, "execution context changed")
	if err != nil || !settled {
		t.Fatalf("expected FailRejectedCompletion to settle attempt cleanly, settled=%v err=%v", settled, err)
	}

	gotAtt, err := tasks.GetAttempt(ctx, claimed.ID)
	if err != nil || gotAtt.Status != task.AttemptStatusInterrupted {
		t.Fatalf("expected attempt interrupted immediately, got %+v (%v)", gotAtt, err)
	}
	gotTask, err := tasks.GetTask(ctx, tk.ID)
	if err != nil || gotTask.Status != task.TaskStatusQueued {
		t.Fatalf("expected task queued immediately for revision, got %+v (%v)", gotTask, err)
	}
	gotRunner, err := svc.GetRunner(ctx, "runner-1")
	if err != nil || gotRunner.Status != StatusIdle {
		t.Fatalf("expected runner released to idle, got %+v (%v)", gotRunner, err)
	}
	gotLaunch, err := tasks.GetLaunch(ctx, queuedRev.ID)
	if err != nil || gotLaunch.State != "queued" {
		t.Fatalf("expected queued launch preserved, got %+v (%v)", gotLaunch, err)
	}
}
