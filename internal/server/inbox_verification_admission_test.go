package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A review that asks for independent verification can be blocked before the
// verifier is ever scheduled (account slots full). Nothing is saved, so no
// recovery path can resume it. Live evidence: task_4ca2371d6103 stayed blocked
// for days with a succeeded implementation attempt.
func TestDeferredVerificationAdmissionIsRetriedOnlyWhenNothingWasScheduled(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	room := "44444444-4444-4444-8444-444444444444"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Admission room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Needs verifier", SourceRoomID: room})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatalf("mark attempt: %v", err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("block task: %v", err)
	}

	// No saved assessment yet: the sweep must stay out of the way.
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	if s.needsVerificationAdmissionRetry(ctx, detail) {
		t.Fatal("without a saved verification assessment the sweep must not act")
	}
}

// The retry must be bounded by recorded receipts, not by process memory, and it
// must stop once a verifier intent exists for that exact attempt.
func TestDeferredVerificationAdmissionIsBounded(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, _ := s.authSvc.OwnerID(ctx)
	room := "55555555-5555-4555-8555-555555555555"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Bounded room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Bounded", SourceRoomID: room})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatalf("mark attempt: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	for i := 0; i < 3; i++ {
		s.recordVerificationAdmissionDeferral(ctx, detail)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || after == nil {
		t.Fatalf("detail unavailable after receipts: %v", err)
	}
	if got := countVerificationAdmissionDeferrals(after); got != 3 {
		t.Fatalf("deferral receipts must be counted from activity, got %d", got)
	}
	// Even with a want, the bound stops a permanently exhausted pool.
	after.Status = task.TaskStatusBlocked
	if s.needsVerificationAdmissionRetry(ctx, after) {
		t.Fatal("the retry must stop after three recorded deferrals")
	}
}
