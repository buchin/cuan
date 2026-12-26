package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestEnforcePassEvidenceRoutesSucceededNativeReleaseGapsToVerification(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	s := &Server{taskSvc: task.NewService(store, nil)}
	d := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "msg_release_gap",
			Status:            task.TaskStatusReview,
			ExecutionCategory: task.ExecutionCategoryCode,
			Instructions:      "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nImplement the requested unit test.",
			DoDChecklist: []task.DoDItem{
				{Text: "Unit test added and passing.", Completed: true},
				{Text: "Perubahan siap diverifikasi dan dipublikasikan melalui pipeline rilis bawaan Cuan ke branch dev.", Completed: false},
			},
		},
		LatestAttempt: &task.TaskAttempt{
			ID:     "att_release_1",
			TaskID: "msg_release_gap",
			Kind:   "native_release",
			Status: task.AttemptStatusSucceeded,
		},
	}
	if err := store.CreateTask(ctx, &d.Task); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, d.LatestAttempt); err != nil {
		t.Fatal(err)
	}

	got := s.enforcePassEvidenceAndScope(ctx, d, inboxReviewEvaluation{
		Decision:         "pass",
		RequestedOutcome: "completed",
		RemainingWork:    "none",
	})
	if got.Decision != "revise" {
		t.Fatalf("expected revise when checklist gap remains, got %q", got.Decision)
	}
	if got.RemainingWork != "verification" {
		t.Fatalf("expected remaining_work=verification after succeeded native_release, got %q (revision=%q)", got.RemainingWork, got.Revision)
	}
}
