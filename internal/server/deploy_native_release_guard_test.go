package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestHasActiveNativeRelease(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	svc := task.NewService(store, nil)
	s := &Server{taskSvc: svc}

	if s.hasActiveNativeRelease(ctx, "proj_1") {
		t.Fatal("expected false with no tasks")
	}

	// Regular running execution attempt must NOT block webhook deploys.
	if err := store.CreateTask(ctx, &task.Task{
		ID:        "task_exec",
		ProjectID: "proj_1",
		Title:     "Coding",
		Status:    task.TaskStatusDoing,
	}); err != nil {
		t.Fatalf("create task_exec: %v", err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_exec",
		TaskID:        "task_exec",
		AttemptNumber: 1,
		Kind:          "execution",
		Status:        task.AttemptStatusRunning,
	}); err != nil {
		t.Fatalf("create att_exec: %v", err)
	}
	if s.hasActiveNativeRelease(ctx, "proj_1") {
		t.Fatal("expected false when only execution attempt is running")
	}

	// Running native_release on a different project must NOT block proj_1.
	if err := store.CreateTask(ctx, &task.Task{
		ID:        "task_other_rel",
		ProjectID: "proj_2",
		Title:     "Release other",
		Status:    task.TaskStatusDoing,
	}); err != nil {
		t.Fatalf("create task_other_rel: %v", err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_other_rel",
		TaskID:        "task_other_rel",
		AttemptNumber: 1,
		Kind:          "native_release",
		Status:        task.AttemptStatusRunning,
	}); err != nil {
		t.Fatalf("create att_other_rel: %v", err)
	}
	if s.hasActiveNativeRelease(ctx, "proj_1") {
		t.Fatal("expected false when native_release is on another project")
	}

	// Running native_release on proj_1 MUST block automatic duplicate builds.
	if err := store.CreateTask(ctx, &task.Task{
		ID:        "task_rel",
		ProjectID: "proj_1",
		Title:     "Release",
		Status:    task.TaskStatusDoing,
	}); err != nil {
		t.Fatalf("create task_rel: %v", err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_rel",
		TaskID:        "task_rel",
		AttemptNumber: 1,
		Kind:          "native_release",
		Status:        task.AttemptStatusRunning,
	}); err != nil {
		t.Fatalf("create att_rel: %v", err)
	}
	if !s.hasActiveNativeRelease(ctx, "proj_1") {
		t.Fatal("expected true when native_release attempt is running on proj_1")
	}

	// Once the native_release succeeds, automatic deploys may proceed again.
	att, _ := store.GetAttempt(ctx, "att_rel")
	att.Status = task.AttemptStatusSucceeded
	if err := store.UpdateAttempt(ctx, att); err != nil {
		t.Fatalf("update att_rel: %v", err)
	}
	if s.hasActiveNativeRelease(ctx, "proj_1") {
		t.Fatal("expected false after native_release succeeded")
	}
}
