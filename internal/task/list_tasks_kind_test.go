package task

import (
	"context"
	"testing"
	"time"
)

func TestListTasksPopulatesAttemptAndLaunchKindFromBoundLaunch(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	cases := []struct {
		name            string
		attemptStatus   string
		initialKind     string
		launchState     string
		revision        string
		wantAttemptKind string
		wantLaunchKind  string
	}{
		{
			name:            "native release marker",
			attemptStatus:   AttemptStatusRunning,
			launchState:     "running",
			revision:        NativeReleaseIntentMarker + `{"source_commit":"abc123"}`,
			wantAttemptKind: "native_release",
			wantLaunchKind:  "native_release",
		},
		{
			name:            "verification marker",
			attemptStatus:   AttemptStatusRunning,
			launchState:     "running",
			revision:        VerificationIntentMarker + `{"source_commit":"abc123"}`,
			wantAttemptKind: "verification",
			wantLaunchKind:  "verification",
		},
		{
			name:            "live inspection marker",
			attemptStatus:   AttemptStatusQueued,
			launchState:     "queued",
			revision:        LiveInspectionMarker + `{"purpose":"current_outcome"}`,
			wantAttemptKind: "inspection",
			wantLaunchKind:  "inspection",
		},
		{
			name:            "ordinary launch defaults to execution",
			attemptStatus:   AttemptStatusRunning,
			launchState:     "running",
			revision:        "Standard implementation task",
			wantAttemptKind: "execution",
			wantLaunchKind:  "execution",
		},
		{
			name:            "existing attempt kind preserved when launch has no marker",
			attemptStatus:   AttemptStatusRunning,
			initialKind:     "verification",
			launchState:     "running",
			revision:        "Standard implementation task",
			wantAttemptKind: "verification",
			wantLaunchKind:  "verification",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			svc := NewService(store, nil)

			taskID := "task-kind"
			reqID := "req-kind"
			attemptID := attemptRequestID(taskID, reqID)

			if err := store.CreateTask(ctx, &Task{
				ID:        taskID,
				ProjectID: "proj-kind",
				Status:    TaskStatusDoing,
				CreatedAt: now,
				UpdatedAt: now,
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.CreateAttempt(ctx, &TaskAttempt{
				ID:        attemptID,
				TaskID:    taskID,
				AgentName: "agy",
				Status:    tc.attemptStatus,
				Kind:      tc.initialKind,
				CreatedAt: now,
			}); err != nil {
				t.Fatal(err)
			}
			saved, err := store.SaveLaunch(ctx, TaskLaunch{
				TaskID:           taskID,
				ProjectID:        "proj-kind",
				RequestID:        reqID,
				OwnerID:          "owner",
				RoomID:           "room",
				SourceRequestID:  "src",
				AgentID:          "agy",
				Revision:         tc.revision,
				InstructionsHash: "hash",
				State:            tc.launchState,
				CreatedAt:        now,
				AvailableAt:      now,
				ExpiresAt:        now.Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}

			items, err := svc.ListTasks(ctx, TaskFilter{})
			if err != nil {
				t.Fatalf("ListTasks failed: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("got %d tasks, want 1", len(items))
			}
			item := items[0]
			if item.LatestAttempt == nil {
				t.Fatal("expected LatestAttempt to be populated")
			}
			if item.LatestAttempt.Kind != tc.wantAttemptKind {
				t.Fatalf("latest_attempt.kind = %q, want %q", item.LatestAttempt.Kind, tc.wantAttemptKind)
			}
			if item.Launch == nil {
				t.Fatal("expected Launch to be populated")
			}
			if item.Launch.Kind != tc.wantLaunchKind {
				t.Fatalf("launch.kind = %q, want %q", item.Launch.Kind, tc.wantLaunchKind)
			}
			if item.Launch.State != saved.State {
				t.Fatalf("launch.state = %q, want %q", item.Launch.State, saved.State)
			}
		})
	}
}
