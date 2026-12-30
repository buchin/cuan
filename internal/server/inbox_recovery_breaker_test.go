package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A success must clear the streak, otherwise an old failure would later trip the
// breaker on unrelated work.
func TestReleaseReEvaluationStreakResetsOnSuccess(t *testing.T) {
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_streak"}}
	cause := recoveryCauseInterruption
	add := func(release, outcome string) {
		detail.Activities = append(detail.Activities, &task.TaskActivity{
			ID:           recoveryOutcomeEventID(detail.ID, cause, release, outcome),
			TaskID:       detail.ID,
			ActivityType: releaseReEvaluationOutcome,
			NewStatus:    outcome,
			Message:      `{"cause":"interruption","release":"` + release + `"}`,
			CreatedAt:    time.Now().UTC(),
		})
	}
	s := &Server{}

	if got := s.releaseReEvaluationStreak(detail, cause); got != 0 {
		t.Fatalf("fresh task streak = %d, want 0", got)
	}
	for i := 0; i < recoveryBreakerLimit; i++ {
		add(fmt.Sprintf("rel%d", i), "failed")
	}
	if got := s.releaseReEvaluationStreak(detail, cause); got != recoveryBreakerLimit {
		t.Fatalf("after %d failures streak = %d, want %d", recoveryBreakerLimit, got, recoveryBreakerLimit)
	}
	if !s.recoveryBreakerOpen(detail, cause) {
		t.Fatal("breaker must open at the limit")
	}
	add("relC", "succeeded")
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
		release := "rel" + string(rune('A'+i))
		detail.Activities = append(detail.Activities, &task.TaskActivity{
			ID:           recoveryOutcomeEventID(detail.ID, recoveryCausePublication, release, "failed"),
			TaskID:       detail.ID,
			ActivityType: releaseReEvaluationOutcome,
			NewStatus:    "failed",
			Message:      `{"cause":"publication","release":"` + release + `"}`,
			CreatedAt:    time.Now().UTC(),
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

// End to end: the sweep records an outcome, and after the limit it must escalate
// once instead of re-running. This is the guard that keeps a merged fix from
// turning into an infinite retry loop across releases.
func TestReleaseSweepOpensBreakerAndEscalatesOnce(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	s.cfg.CommitSHA = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	roomID := "77777777-7777-4777-8777-777777777777"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Breaker room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Failing work",
		SourceRoomID: roomID,
		Instructions: "Cuan managed delegation v1.\nDo the approved work.",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	exitCode := 137
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{
		Status:       task.AttemptStatusInterrupted,
		ExitCode:     &exitCode,
		ErrorMessage: "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun.",
	}); err != nil {
		t.Fatalf("update attempt: %v", err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("block task: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	cause := s.classifyInboxRecoveryCause(ctx, detail)
	if !isRetryableRecoveryCause(cause) {
		t.Fatalf("fixture must be a retryable cause, got %q", cause)
	}

	for i := 0; i < recoveryBreakerLimit; i++ {
		s.recordReleaseReEvaluationOutcome(ctx, detail, cause, fmt.Sprintf("release-%d", i), false)
	}
	// The breaker reads recorded activity, so re-read like a watchdog cycle does.
	if detail, err = s.taskSvc.GetTaskDetail(ctx, created.ID); err != nil || detail == nil {
		t.Fatalf("detail unavailable after outcomes: %v", err)
	}
	if !s.recoveryBreakerOpen(detail, cause) {
		t.Fatalf("breaker must be open after %d failures", recoveryBreakerLimit)
	}

	// The sweep must escalate exactly once for this task+cause.
	s.sweepReleaseReEvaluations(ctx)
	s.sweepReleaseReEvaluations(ctx)
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	escalations := 0
	for _, m := range messages {
		if strings.Contains(m.Content, "recovery-breaker:"+created.ID+":"+string(cause)) {
			escalations++
		}
	}
	if escalations != 1 {
		t.Fatalf("breaker must escalate exactly once, got %d", escalations)
	}
	// The breaker informs, it does not pin: the sweep must still have spent its
	// one attempt for this release, otherwise a real fix could never land.
	detail, err = s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail unavailable after sweep: %v", err)
	}
	if !s.releaseReEvaluationAttempted(ctx, detail, cause, s.cfg.CommitSHA) {
		t.Fatal("an open breaker must not block the once-per-release attempt")
	}
}

// Production recorded two failed re-evaluations before the JSON payload existed.
// Those receipts must still count, otherwise the breaker ignores real failures
// and keeps retrying past its own limit.
func TestRecoveryStreakCountsLegacyReceipts(t *testing.T) {
	finished := time.Now().UTC()
	code := 137
	detail := &task.TaskDetailResponse{
		Task: task.Task{ID: "task_legacy"},
		LatestAttempt: &task.TaskAttempt{
			ID:           "att_legacy",
			Status:       task.AttemptStatusInterrupted,
			ExitCode:     &code,
			ErrorMessage: "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun.",
			FinishedAt:   &finished,
		},
	}
	// Pre-payload receipts: plain prose ids, no JSON.
	for i := 0; i < recoveryBreakerLimit; i++ {
		rel := fmt.Sprintf("old-%d", i)
		detail.Activities = append(detail.Activities, &task.TaskActivity{
			ID:           "release-reeval-outcome-old-" + rel,
			TaskID:       detail.ID,
			ActivityType: releaseReEvaluationOutcome,
			NewStatus:    "failed",
			Message:      "Automatic re-evaluation did not change the outcome. The recorded failure still stands.",
			CreatedAt:    finished.Add(time.Duration(i) * time.Minute),
		})
	}
	s := &Server{}
	if got := s.releaseReEvaluationStreak(detail, recoveryCauseInterruption); got != recoveryBreakerLimit {
		t.Fatalf("legacy receipts must count, streak = %d, want %d", got, recoveryBreakerLimit)
	}
	if !s.recoveryBreakerOpen(detail, recoveryCauseInterruption) {
		t.Fatal("breaker must open from legacy receipts")
	}
}

// A usage limit must be explained as AI capacity, not as a platform fault.
func TestLegacyOutcomeCauseReportsCapacityForUsageLimit(t *testing.T) {
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_capacity"}}
	detail.LatestAttempt = &task.TaskAttempt{
		ID:           "att_capacity",
		Status:       task.AttemptStatusFailed,
		ErrorMessage: "The AI provider reported a usage limit. The run was stopped; saved work will be continued when capacity is available.",
		ExitCode:     intPtr(75),
	}
	if got := legacyOutcomeCause(detail); got != recoveryCauseCapacity {
		t.Fatalf("usage limit cause = %q, want %q", got, recoveryCauseCapacity)
	}
	message := recoveryCauseOwnerMessage(recoveryCauseCapacity)
	if !strings.Contains(message, "Kapasitas AI") {
		t.Fatalf("owner message must name the AI capacity limit: %q", message)
	}

	// An ordinary interruption keeps its own wording.
	detail.LatestAttempt = &task.TaskAttempt{ID: "att_interrupted", Status: task.AttemptStatusInterrupted}
	if got := legacyOutcomeCause(detail); got != recoveryCauseInterruption {
		t.Fatalf("interruption cause = %q, want %q", got, recoveryCauseInterruption)
	}
}

// The breaker stops automatic retries, so its message must also say what the
// owner can do; a bare notice left the conversation open with no next step.
func TestRecoveryBreakerOffersAnOwnerNextStep(t *testing.T) {
	for _, cause := range []inboxRecoveryCause{recoveryCauseInterruption, recoveryCauseStorage, recoveryCauseTransport, recoveryCauseUnclassified} {
		step := recoveryCauseOwnerNextStep(cause, "proj_x")
		if !strings.Contains(step, "lanjutkan") {
			t.Fatalf("%s next step must say how to continue: %q", cause, step)
		}
	}
	if step := recoveryCauseOwnerNextStep(recoveryCausePublication, "proj_x"); strings.Contains(step, "/settings") || !strings.Contains(step, "Lanjutkan") {
		t.Fatalf("publication next step must offer Lanjutkan without blaming project settings: %q", step)
	}
}

func intPtr(v int) *int { return &v }
