package server

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// Many tasks carry no DoD checklist at all (42 already reached done that way).
// The convergence gate treated "no checklist" as "not all items met", so such a
// task with a complete report could never converge and sat in review/blocked
// forever (production: a Daily Ship Log drafting task with 0 DoD items).
func TestWatchdogConvergesReportedTaskWithoutDoDChecklist(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	item := &task.Task{
		ID:                "msg_no_dod_report",
		ProjectID:         "proj_test_no_dod",
		Title:             "Daily Ship Log draft",
		Status:            task.TaskStatusBlocked,
		Priority:          task.PriorityNormal,
		ExecutionCategory: task.ExecutionCategoryCode,
		Summary:           "Daily Ship Log — ringkasan 24 jam selesai.",
		CompleteNote:      "Draft disusun terhadap 47 commit.",
		DiffSummary:       "Native comparison found no code changes relative to the execution baseline; existing clean source retained.",
		DoDChecklist:      nil,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
	}
	if err := taskStore.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att_no_dod", TaskID: item.ID, Status: task.AttemptStatusSucceeded,
		ExitCode: &zero, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.reconcileVerifiedPublicationTasks(ctx)

	updated, err := taskStore.GetTask(ctx, item.ID)
	if err != nil || updated == nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.Status != task.TaskStatusDone {
		t.Fatalf("a reported task with no DoD checklist must converge, got %q", updated.Status)
	}
}

// A task with no DoD checklist but no delivered report must NOT converge: there
// is nothing to accept.
func TestWatchdogDoesNotConvergeEmptyTaskWithoutDoDChecklist(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	item := &task.Task{
		ID:                "msg_no_dod_empty",
		ProjectID:         "proj_test_no_dod_empty",
		Title:             "Nothing delivered",
		Status:            task.TaskStatusBlocked,
		Priority:          task.PriorityNormal,
		ExecutionCategory: task.ExecutionCategoryCode,
		Summary:           "",
		CompleteNote:      "",
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
	}
	if err := taskStore.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att_no_dod_empty", TaskID: item.ID, Status: task.AttemptStatusSucceeded,
		ExitCode: &zero, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.reconcileVerifiedPublicationTasks(ctx)

	updated, err := taskStore.GetTask(ctx, item.ID)
	if err != nil || updated == nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.Status == task.TaskStatusDone {
		t.Fatal("an empty task with no DoD checklist must not be accepted as done")
	}
}
