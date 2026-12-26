package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestTryDeterministicNativeReleaseCompletion(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	s := &Server{taskSvc: task.NewService(store, nil)}
	attID := "att_release_ok"
	item := &task.Task{
		ID:                "msg_det_done",
		Status:            task.TaskStatusReview,
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nAdd unit test.",
		Summary:           "Unit test added and deployed.",
		CompleteNote:      "All checks passed.",
		CommitSHA:         "1111111111111111111111111111111111111111",
		DoDChecklist: []task.DoDItem{
			{Text: "Unit test passes.", Completed: true, Evidence: "go test -count=1 PASS"},
		},
	}
	att := &task.TaskAttempt{
		ID:     attID,
		TaskID: item.ID,
		Kind:   "native_release",
		Status: task.AttemptStatusSucceeded,
	}
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	detail := &task.TaskDetailResponse{
		Task:          *item,
		LatestAttempt: att,
		Activities: []*task.TaskActivity{
			{ID: "a1", TaskID: item.ID, ActivityType: "native_source_review_approved", Author: "coordinator", Message: "{}"},
			{ID: "a2", TaskID: item.ID, AttemptID: &attID, ActivityType: "deployment_verified", Author: "cuan-deploy", Message: `{"health":"healthy","commit_sha":"abc123"}`},
		},
	}

	if !s.tryDeterministicNativeReleaseCompletion(ctx, detail) {
		t.Fatal("expected deterministic completion to succeed")
	}
	got, err := store.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != task.TaskStatusDone {
		t.Fatalf("expected status=done, got %q", got.Status)
	}
}

func TestTryDeterministicNativeReleaseCompletionSkipsWhenIncomplete(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	s := &Server{taskSvc: task.NewService(store, nil)}
	attID := "att_release_inc"
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "msg_det_skip",
			Status:            task.TaskStatusReview,
			ExecutionCategory: task.ExecutionCategoryCode,
			DoDChecklist:      []task.DoDItem{{Text: "Item 1", Completed: false}},
		},
		LatestAttempt: &task.TaskAttempt{
			ID:     attID,
			TaskID: "msg_det_skip",
			Kind:   "native_release",
			Status: task.AttemptStatusSucceeded,
		},
		Activities: []*task.TaskActivity{
			{ID: "a1", TaskID: "msg_det_skip", ActivityType: "native_source_review_approved", Author: "coordinator", Message: "{}"},
			{ID: "a2", TaskID: "msg_det_skip", AttemptID: &attID, ActivityType: "deployment_verified", Author: "cuan-deploy", Message: `{"health":"healthy"}`},
		},
	}
	if s.tryDeterministicNativeReleaseCompletion(ctx, detail) {
		t.Fatal("must not close task when DoD item is incomplete")
	}
}
