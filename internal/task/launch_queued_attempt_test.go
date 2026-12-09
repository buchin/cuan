package task

import (
	"context"
	"testing"
	"time"
)

// ReconcileStartupLaunches marks a launch "started" as soon as an attempt row
// exists, even while that attempt is still queued and no worker holds the lease.
// That pair could not be claimed (ClaimLaunch only took queued launches, or
// claimed ones with an expired lease) and the orphan rules skip it because the
// attempt is queued, so a server restart stranded queued work until something
// unrelated freed it. Production msg_7b524f2f and msg_d3f0a51c both waited
// 10-18 minutes in exactly that pair.
func TestStartedLaunchWithQueuedAttemptStaysClaimable(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	now := time.Now().UTC()

	launch := seedQueuedAttemptLaunch(t, svc, store, now, "req-started-queued")

	if err := svc.ReconcileStartupLaunches(ctx, now); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	reconciled, err := svc.GetLaunch(ctx, launch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.State != "started" {
		t.Fatalf("expected the startup reconciler to mark the launch started, got %q", reconciled.State)
	}

	claimed, err := svc.ClaimLaunch(ctx, now.Add(time.Minute), "worker", launch.ID)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if claimed == nil {
		t.Fatal("a started launch whose attempt never began must be claimable after a restart")
	}
}

// A launch whose attempt is genuinely running must not be handed to a second
// worker; that would double-run the same admission.
func TestStartedLaunchWithRunningAttemptIsNotClaimable(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, nil)
	now := time.Now().UTC()

	launch := seedQueuedAttemptLaunch(t, svc, store, now, "req-started-running")
	boxed := attemptRequestID(launch.TaskID, launch.RequestID)
	store.mu.Lock()
	store.attempts[boxed].Status = AttemptStatusRunning
	store.mu.Unlock()
	if err := svc.ReconcileStartupLaunches(ctx, now); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	claimed, err := svc.ClaimLaunch(ctx, now.Add(time.Minute), "worker", launch.ID)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if claimed != nil {
		t.Fatal("a running attempt must not be claimable by another worker")
	}
}

func seedQueuedAttemptLaunch(t *testing.T, svc *Service, store *MemoryStore, now time.Time, requestID string) *TaskLaunch {
	t.Helper()
	ctx := context.Background()
	created, err := svc.CreateTask(ctx, "user", CreateTaskRequest{
		ProjectID:    "p_lane",
		Title:        "Queued work",
		Instructions: "Cuan managed delegation v1.\ndo the work",
		Status:       TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	launch, err := svc.SaveLaunch(ctx, TaskLaunch{
		TaskID:           created.ID,
		ProjectID:        "p_lane",
		RequestID:        requestID,
		SourceRequestID:  "src-" + requestID,
		OwnerID:          "user",
		RoomID:           "room-" + requestID,
		AgentID:          "agent-cuan",
		InstructionsHash: LaunchInstructionsHash("Cuan managed delegation v1.\ndo the work"),
		AvailableAt:      now.Add(-time.Minute),
		ExpiresAt:        now.Add(time.Hour),
		CreatedAt:        now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	store.attempts[attemptRequestID(launch.TaskID, launch.RequestID)] = &TaskAttempt{
		ID:            attemptRequestID(launch.TaskID, launch.RequestID),
		TaskID:        launch.TaskID,
		Status:        AttemptStatusQueued,
		AttemptNumber: 1,
		CreatedAt:     now,
	}
	store.mu.Unlock()
	return launch
}
