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

// Production msg_c848687d: the live ops work finished and reported (exit 0),
// but the runner marked the attempt failed because its local read-only scope
// check could not prove the checkout was unchanged. The audit's deliverable is
// its report, so the watchdog must converge it instead of promoting it to
// review and being refused every cycle.
func TestProactiveWatchdogCompletesReadOnlyTaskWhoseScopeCheckFailedAfterResult(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	now := time.Now().UTC()
	audit := &task.Task{
		ID:                "msg_readonly_scope_failed",
		ProjectID:         "proj_dojo",
		Title:             "Verifikasi dan aktivasi akses akun",
		Status:            task.TaskStatusBlocked,
		Priority:          task.PriorityNormal,
		ExecutionCategory: task.ExecutionCategoryOps,
		Summary:           "Akun terverifikasi di server live; akses diaktifkan dan diperiksa ulang.",
		CompleteNote:      "Bukti lengkap tersimpan; tidak ada perubahan kode, migration, commit, push, atau deploy.",
		DoDChecklist: []task.DoDItem{
			{ID: "d1", Text: "Akun terverifikasi di server live", Completed: true, Evidence: "member-check"},
			{ID: "d2", Text: "Akses aktif dan terverifikasi ulang", Completed: true, Evidence: "render produk"},
			{ID: "d3", Text: "Draf balasan tersedia", Completed: true, Evidence: "draft-balasan.md"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := taskStore.CreateTask(ctx, audit); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att_ro_scope", TaskID: audit.ID, Status: task.AttemptStatusFailed, ExitCode: &zero,
		ErrorMessage: "Read-only scope verification failed: repository state changed or could not be verified. Preserve existing work; do not repair unrelated tests or publish changes.",
		CreatedAt:    now,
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
		t.Fatalf("a finished read-only audit whose scope check failed after its result must reach done, got %q", updated.Status)
	}
}
