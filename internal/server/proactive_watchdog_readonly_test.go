package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// The watchdog can finish a reviewed audit without a commit or deployment.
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
	attemptID := "att_ro_1"
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID: attemptID, TaskID: audit.ID, RunnerID: "runner", Status: task.AttemptStatusSucceeded,
		ExitCode: &zero, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID: "scope-receipt", TaskID: audit.ID, AttemptID: &attemptID,
		ActivityType: "repository_scope_verified", NewStatus: "read_only", Author: "runner",
	}); err != nil {
		t.Fatal(err)
	}
	saveWatchdogReview(t, taskSvc, audit.ID, "pass")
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

// Even a complete operational report needs the scope check it was reviewed against.
func TestProactiveWatchdogKeepsReadOnlyTaskOpenAfterFailedScopeCheck(t *testing.T) {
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
	if updated.Status != task.TaskStatusBlocked {
		t.Fatalf("a failed scope check should keep the audit blocked, got %q", updated.Status)
	}
}

// A saved audit and its baseline commit survive a retry. Neither supplies
// evidence for an interrupted verification or an unresolved review finding.
func TestWatchdogKeepsAuditOpenWithoutCurrentAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name, status, verdict string
	}{
		{name: "verification interrupted", status: task.AttemptStatusInterrupted, verdict: "pass"},
		{name: "current review requests verification", status: task.AttemptStatusSucceeded, verdict: "revise"},
		{name: "current report awaits review", status: task.AttemptStatusSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := task.NewMemoryStore()
			svc := task.NewService(store, nil)
			repo := db.NewMemoryProjectStudioRepository()
			now := time.Now().UTC()
			item := &task.Task{
				ID: "audit", Title: "Pemeliharaan rutin", ExecutionCategory: task.ExecutionCategoryCode,
				Instructions: "Review build and confirm the report reached the logbook.",
				Status:       task.TaskStatusBlocked, CommitSHA: strings.Repeat("a", 40),
				Summary:      "Build berhasil; logbook masih perlu diverifikasi.",
				CompleteNote: "Build lulus. Pengiriman laporan belum terbukti.",
				DiffSummary:  "Native comparison found no code changes relative to the execution baseline.",
				CreatedAt:    now, UpdatedAt: now,
			}
			if err := store.CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			earlier := &task.TaskAttempt{ID: "earlier", TaskID: item.ID, AttemptNumber: 1, Status: task.AttemptStatusSucceeded, CreatedAt: now}
			if err := store.CreateAttempt(ctx, earlier); err != nil {
				t.Fatal(err)
			}
			if tc.status == task.AttemptStatusInterrupted {
				saveWatchdogReview(t, svc, item.ID, tc.verdict)
			}
			current := &task.TaskAttempt{ID: "current", TaskID: item.ID, AttemptNumber: 2, Status: tc.status, CreatedAt: now.Add(time.Minute)}
			if err := store.CreateAttempt(ctx, current); err != nil {
				t.Fatal(err)
			}
			if tc.status == task.AttemptStatusSucceeded {
				if err := store.CreateActivity(ctx, &task.TaskActivity{ID: "final-report", TaskID: item.ID, AttemptID: &current.ID, ActivityType: "agent_report", NewStatus: task.TaskStatusReview, CreatedAt: current.CreatedAt}); err != nil {
					t.Fatal(err)
				}
				if tc.verdict != "" {
					saveWatchdogReview(t, svc, item.ID, tc.verdict)
				}
			}
			srv := &Server{taskSvc: svc, projectStudioRepo: repo}
			srv.reconcileVerifiedPublicationTasks(ctx)
			got, err := store.GetTask(ctx, item.ID)
			if err != nil || got.Status != task.TaskStatusBlocked {
				t.Fatalf("watchdog should preserve the open audit, got %+v, err=%v", got, err)
			}
		})
	}
}

func saveWatchdogReview(t *testing.T, svc *task.Service, taskID, verdict string) {
	t.Helper()
	ctx := context.Background()
	detail, err := svc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	assessment := inboxReviewEvaluation{Decision: verdict, Explanation: "Audit diperiksa.", RemainingWork: "none"}
	if verdict == "revise" {
		assessment.RemainingWork = "verification"
		assessment.Revision = "Verify delivery to the logbook."
	}
	raw, err := json.Marshal(reviewAssessmentRecord{
		RequestID: "audit-review", InstructionsHash: task.LaunchInstructionsHash(detail.Instructions),
		EvidenceDigest: inboxReviewEvidenceDigest(detail), Assessment: assessment,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID: "review-" + detail.LatestAttempt.ID, TaskID: detail.ID, AttemptID: &detail.LatestAttempt.ID,
		ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	detail, err = svc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reviewAssessment(detail, "audit-review"); !ok {
		t.Fatal("fixture did not store a current review")
	}
}
