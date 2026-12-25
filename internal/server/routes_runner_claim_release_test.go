package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestReleaseFailedClaimPreventsZombieLeaseExpiry(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	created := &task.Task{
		ID:           "task_claim_release",
		ProjectID:    "proj_dojo",
		Title:        "Claim release test",
		Instructions: "Verify claim failure releases attempt",
		Status:       task.TaskStatusQueued,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	if err := s.taskSvc.Store().CreateTask(ctx, created); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{
		ID:            "att_claim_release_1",
		TaskID:        created.ID,
		AttemptNumber: 1,
		RunnerID:      "runner-01",
		Status:        task.AttemptStatusRunning,
		CreatedAt:     time.Now().UTC(),
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	s.releaseFailedClaim(ctx, &runner.ClaimTaskResponse{Task: created, Attempt: att}, "runner-01", "could not decode task capability")

	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LatestAttempt == nil || detail.LatestAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("expected attempt to be released as failed, got %+v", detail.LatestAttempt)
	}
	if !strings.Contains(detail.LatestAttempt.ErrorMessage, "could not decode task capability") {
		t.Fatalf("expected diagnostic reason in error message, got %q", detail.LatestAttempt.ErrorMessage)
	}
}
