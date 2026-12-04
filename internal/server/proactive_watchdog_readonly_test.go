package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A read-only task publishes nothing by design, so its completion is its
// report. Requiring a commit for it stranded a finished audit in blocked
// forever (production: msg_28fd0469 met 5/5 DoD but never reached done). The
// watchdog must converge it — and must NOT claim a live release, since there
// was no deployment.
func TestProactiveWatchdogCompletesFinishedReadOnlyTaskWithoutCommit(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	audit := &task.Task{
		ID:                "msg_readonly_audit_done",
		ProjectID:         "proj_test",
		Title:             "Audit kesiapan VPS",
		Status:            task.TaskStatusBlocked,
		Priority:          task.PriorityNormal,
		ExecutionCategory: task.ExecutionCategoryReadOnly,
		Summary:           "Audit selesai: host LAYAK untuk demo.",
		CompleteNote:      "Seluruh pemeriksaan read-only selesai tanpa perubahan.",
		DoDChecklist: []task.DoDItem{
			{ID: "d1", Text: "OS & web server terverifikasi", Completed: true, Evidence: "ssh"},
			{ID: "d2", Text: "Metrik headroom terukur", Completed: true, Evidence: "df/free"},
		},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := taskStore.CreateTask(ctx, audit); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att_ro_1", TaskID: audit.ID, Status: task.AttemptStatusSucceeded,
		ExitCode: &zero, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.reconcileVerifiedPublicationTasks(ctx)

	updated, err := taskStore.GetTask(ctx, audit.ID)
	if err != nil || updated == nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.Status != task.TaskStatusDone {
		t.Fatalf("finished read-only task with all DoD met must reach done, got %q", updated.Status)
	}
	if strings.Contains(updated.CompleteNote, "diverifikasi aktif pada rilis live") {
		t.Fatalf("must not claim a live release for a task that published nothing: %q", updated.CompleteNote)
	}
}
