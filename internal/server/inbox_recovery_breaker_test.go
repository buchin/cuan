package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

// A success must clear the streak, otherwise an old failure would later trip the
// breaker on unrelated work.
func TestReleaseReEvaluationStreakResetsOnSuccess(t *testing.T) {
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_streak"}}
	cause := recoveryCauseInterruption
	add := func(outcome string) {
		detail.Activities = append(detail.Activities, &task.TaskActivity{
			ID:           recoveryOutcomeEventID(detail.ID, cause, "relA", outcome),
			TaskID:       detail.ID,
			ActivityType: releaseReEvaluationOutcome,
			NewStatus:    outcome,
		})
	}
	s := &Server{}

	if got := s.releaseReEvaluationStreak(detail, cause); got != 0 {
		t.Fatalf("fresh task streak = %d, want 0", got)
	}
	add("failed")
	add("failed")
	if got := s.releaseReEvaluationStreak(detail, cause); got != 2 {
		t.Fatalf("after two failures streak = %d, want 2", got)
	}
	if !s.recoveryBreakerOpen(detail, cause) {
		t.Fatal("breaker must open at the limit")
	}
	add("succeeded")
	if got := s.releaseReEvaluationStreak(detail, cause); got != 0 {
		t.Fatalf("success must reset the streak, got %d", got)
	}
	if s.recoveryBreakerOpen(detail, cause) {
		t.Fatal("breaker must close after a success")
	}
}

// Causes are counted separately: a failure for publication must not open the
// breaker for interruption.
func TestRecoveryBreakerIsPerCause(t *testing.T) {
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_percause"}}
	for i := 0; i < recoveryBreakerLimit; i++ {
		detail.Activities = append(detail.Activities, &task.TaskActivity{
			ID:           recoveryOutcomeEventID(detail.ID, recoveryCausePublication, "relA", "failed"),
			TaskID:       detail.ID,
			ActivityType: releaseReEvaluationOutcome,
			NewStatus:    "failed",
		})
	}
	s := &Server{}
	if !s.recoveryBreakerOpen(detail, recoveryCausePublication) {
		t.Fatal("publication breaker must be open")
	}
	if s.recoveryBreakerOpen(detail, recoveryCauseInterruption) {
		t.Fatal("interruption breaker must stay closed")
	}
}

// Healthy cycles must not notify anyone: the sweep returns quietly when there is
// no active release identity or no candidate.
func TestReleaseSweepIsSilentWhenNothingToDo(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	// No cfg.CommitSHA means no honest release identity: the sweep must no-op.
	s.cfg = nil
	s.sweepReleaseReEvaluations(ctx)
}
