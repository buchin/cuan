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

func TestProactiveWatchdogPreservesUnfinishedReviewForOpsReport(t *testing.T) {
	ctx := context.Background()
	srv, _, _, _ := inboxFixture(t)
	now := time.Now().UTC()
	roomID, sourceMessageID := db.GenerateUUID(), db.GenerateUUID()
	if err := srv.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj_cuan", Title: "Daily Ship Log"}); err != nil {
		t.Fatal(err)
	}

	item := &task.Task{
		ID: "ops_report_with_unfinished_review", ProjectID: "proj_cuan", SourceRoomID: roomID, SourceMessageID: sourceMessageID,
		Title: "Daily Ship Log", ExecutionCategory: task.ExecutionCategoryOps, Status: task.TaskStatusBlocked,
		Summary:      "Draft is saved; Inbox approval card has not been delivered.",
		CompleteNote: "The current report is blocked because this worker cannot access the Owner Inbox.",
		CreatedAt:    now.Add(-time.Hour), UpdatedAt: now,
	}
	store := srv.taskSvc.Store()
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: "ops-report-prior-success", TaskID: item.ID, Status: task.AttemptStatusSucceeded, ExitCode: &zero, CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: "ops-report-latest-blocked", TaskID: item.ID, Status: task.AttemptStatusFailed, ExitCode: &zero, ErrorMessage: "Agent reported a blocker; saved findings require review.", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	latestAttemptID := "ops-report-latest-blocked"
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID: "ops-report-latest-report", TaskID: item.ID, AttemptID: &latestAttemptID,
		ActivityType: "agent_report", Author: "agent_cuan", NewStatus: task.TaskStatusBlocked,
		Message: "The proposal was not delivered; Owner Inbox access is unavailable to this worker.", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := db.InboxRequest{OwnerID: "owner", AgentID: "agent_cuan", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, err = srv.saveReviewAssessment(ctx, detail, request, inboxReviewEvaluation{
		Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "implementation",
		Finding: "Inbox approval card is missing.", Explanation: "The requested proposal has not been delivered.",
		Revision: "Complete delivery of the approved Inbox proposal.", ManagerAction: "replan", ManagerReason: "The current report confirms the requested output is missing.",
	}); err != nil {
		t.Fatal(err)
	}

	srv.reconcileVerifiedPublicationTasks(ctx)
	updated, err := store.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != task.TaskStatusBlocked {
		t.Fatalf("report-only watchdog must preserve the blocked task while the current review says revise, got %q", updated.Status)
	}
}

func TestProactiveWatchdogReopensPrematureDoneAfterFailedAttempt(t *testing.T) {
	ctx := context.Background()
	srv, _, _, _ := inboxFixture(t)
	now := time.Now().UTC()
	roomID := db.GenerateUUID()
	if err := srv.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj_cuan", Title: "Daily Ship Log"}); err != nil {
		t.Fatal(err)
	}
	item := &task.Task{
		ID: "ops_report_premature_done", ProjectID: "proj_cuan", SourceRoomID: roomID, SourceMessageID: db.GenerateUUID(),
		Title: "Daily Ship Log", ExecutionCategory: task.ExecutionCategoryOps, Status: task.TaskStatusDone,
		Summary: "Draft saved; approval card is still missing.", CompleteNote: "The current attempt reports the missing approval card.",
		CreatedAt: now.Add(-time.Hour), UpdatedAt: now,
	}
	store := srv.taskSvc.Store()
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: "ops-report-prior-success-for-reopen", TaskID: item.ID, Status: task.AttemptStatusSucceeded, ExitCode: &zero, CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: "ops-report-failed-latest", TaskID: item.ID, Status: task.AttemptStatusFailed, ExitCode: &zero, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	latestAttemptID := "ops-report-failed-latest"
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID: "ops-report-failed-latest-report", TaskID: item.ID, AttemptID: &latestAttemptID,
		ActivityType: "agent_report", Author: "agent_cuan", NewStatus: task.TaskStatusBlocked,
		Message: "The approval card was not delivered.", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := db.InboxRequest{OwnerID: "owner", AgentID: "agent_cuan", RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, err := srv.saveReviewAssessment(ctx, detail, request, inboxReviewEvaluation{
		Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "implementation",
		Finding: "The approval card was not delivered.", Explanation: "The current result is incomplete.",
		Revision: "Deliver the approved Inbox proposal.", ManagerAction: "replan", ManagerReason: "The requested output remains missing.",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateActivity(ctx, &task.TaskActivity{
		ID: "ops-report-premature-done", TaskID: item.ID,
		ActivityType: task.ActivityTypeStatusChange, Author: "scrum_master", NewStatus: task.TaskStatusDone,
		Message: "Watchdog marked the report done despite its current unfinished review.", CreatedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	srv.reopenWatchdogClosedInboxTasks(ctx)
	updated, err := store.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != task.TaskStatusReview {
		t.Fatalf("watchdog should reopen a prematurely completed task even when its latest attempt failed, got %q", updated.Status)
	}
}

func TestProactiveWatchdogDoesNotTreatInvestigateAndFixCodeTaskAsReportOnly(t *testing.T) {
	srv, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	roomID, sourceMessageID := db.GenerateUUID(), db.GenerateUUID()
	if err := srv.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "proj_dracin", Title: "Dracin"}); err != nil {
		t.Fatal(err)
	}
	ownerID := "owner-code-investigation"
	origin := db.InboxRequest{
		OwnerID: ownerID, AgentID: "agent_cuan", RoomID: roomID, RequestID: db.GenerateUUID(),
		MessageID: sourceMessageID, ReplyID: db.GenerateUUID(), PayloadHash: db.GenerateUUID(),
		State: "completed", CreatedAt: now.Add(-time.Hour), Deadline: now.Add(time.Hour),
	}
	if _, _, err := srv.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, origin, &db.ProjectMessage{
		ID: sourceMessageID, RoomID: roomID, AuthorType: "user", AuthorID: "operator_user",
		Content: "Investigasi dan perbaiki error EOF", CreatedAt: origin.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	item := &task.Task{
		ID: "msg_investigate_and_fix_code", ProjectID: "proj_dracin", SourceRoomID: roomID, SourceMessageID: sourceMessageID,
		Title:             "Investigasi dan perbaiki error EOF saat unggah paket Dracin ke VPS",
		ExecutionCategory: task.ExecutionCategoryCode, Status: task.TaskStatusBlocked,
		BranchName: "task/inbox-investigation", CommitSHA: "57737e4ccad50825c320b6ecfa4b5a5bc0f97285",
		DiffSummary:  "launcher/internal/sshclient/ssh.go | 24 +++++",
		Summary:      "Uploader diperbaiki dan tes lokal lulus.",
		CompleteNote: "Penyebab EOF customer dan pemasangan normal di VPS uji masih belum diketahui.",
		DoDChecklist: []task.DoDItem{{ID: "customer-cause", Text: "Temukan penyebab EOF customer", Completed: true, Evidence: "Penyebab belum terkonfirmasi."}},
		CreatedAt:    now.Add(-time.Hour), UpdatedAt: now,
	}
	store := srv.taskSvc.Store()
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att_investigate_and_fix_code", TaskID: item.ID, RunnerID: "runner-01", Status: task.AttemptStatusSucceeded,
		ExitCode: &zero, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	reviewRequest := db.InboxRequest{
		OwnerID: ownerID, AgentID: origin.AgentID, RoomID: roomID, RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(), PayloadHash: db.GenerateUUID(),
		State: "completed", CreatedAt: now.Add(time.Minute), Deadline: now.Add(time.Hour),
	}
	if _, err := srv.saveReviewAssessment(ctx, detail, reviewRequest, inboxReviewEvaluation{
		Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "publication",
		Finding: "The verified source is not published to the authorized branch.", Explanation: "The original task remains unfinished.",
		Revision: "Continue the authorized verification.", ManagerAction: "replan", ManagerReason: "The existing evidence does not satisfy the original request.",
	}); err != nil {
		t.Fatal(err)
	}

	srv.reconcileVerifiedPublicationTasks(ctx)
	updated, err := store.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != task.TaskStatusBlocked {
		t.Fatalf("code changes with an investigation title and an unfinished review must not auto-complete, got %q", updated.Status)
	}
	blockedDetail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	if _, err := srv.taskSvc.UpdateTask(ctx, item.ID, "coordinator", task.UpdateTaskRequest{Status: &review, ExpectedUpdatedAt: &blockedDetail.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	reviewDetail, err := srv.taskSvc.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	done := task.TaskStatusDone
	if _, err := srv.taskSvc.UpdateTask(ctx, item.ID, "scrum_master", task.UpdateTaskRequest{Status: &done, ExpectedUpdatedAt: &reviewDetail.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	srv.reconcileVerifiedPublicationTasks(ctx)
	updated, err = store.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != task.TaskStatusReview {
		t.Fatalf("a scrum_master completion that supersedes an unfinished current review must reopen to review and stay there for coordinator acceptance, got %q", updated.Status)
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
