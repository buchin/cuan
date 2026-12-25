package task

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateVerificationSourceReportsCommitDrift(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Now().UTC()

	oldSHA := "0ba16779b6087dc4414c8fc0086aaa521ad354d3"
	newSHA := "ddca41631f9169666356d77cd8ee05de0bd8651e"
	taskItem := &Task{
		ID:           "task_verif_drift",
		ProjectID:    "proj_dojo",
		SourceRoomID: "room_dojo",
		Title:        "DP links",
		Instructions: "Implement DP links",
		CommitSHA:    newSHA,
		Status:       TaskStatusReview,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := store.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("Project verification: registered PHPUnit targets (exit 0)"))
	intent := VerificationIntent{
		SourceCommit:           oldSHA,
		RoomID:                 "room_dojo",
		OwnerID:                "owner",
		SourceRequestID:        "req_src",
		SourceAttemptID:        "att_src",
		AssessmentRequestID:    "req_assess",
		SourceVerificationHash: hex.EncodeToString(sum[:]),
		InstructionsHash:       LaunchInstructionsHash(taskItem.Instructions),
	}
	raw, _ := json.Marshal(intent)
	reqID := VerificationRequestID(taskItem.ID, oldSHA)
	if _, err := store.SaveLaunch(ctx, TaskLaunch{
		ID:               LaunchID(taskItem.ID, reqID),
		TaskID:           taskItem.ID,
		ProjectID:        taskItem.ProjectID,
		RequestID:        reqID,
		SourceRequestID:  "req_src",
		OwnerID:          "owner",
		RoomID:           "room_dojo",
		AgentID:          "agent_cuan",
		Revision:         VerificationIntentMarker + string(raw),
		InstructionsHash: intent.InstructionsHash,
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	_, err := ValidateVerificationSource(ctx, store, taskItem, AttemptRequestID(taskItem.ID, reqID))
	if !errors.Is(err, ErrInvalidTaskInput) {
		t.Fatalf("expected ErrInvalidTaskInput, got %v", err)
	}
	if !strings.Contains(err.Error(), "verification source commit changed") {
		t.Fatalf("expected explicit commit drift reason, got %q", err.Error())
	}
	if RetryWorthy(err.Error()) {
		t.Fatalf("stale verification commit drift must not be retry-worthy: %q", err.Error())
	}
}
