package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestParseInboxTaskCancelAndReopen(t *testing.T) {
	// Cancel
	validCancel := "Saya akan membatalkan tugas tersebut.\n```cuan-task-cancel\n{\"task_id\":\"task_abc\",\"reason\":\"Tidak diperlukan lagi\"}\n```"
	clean, cancelAct, err := parseInboxTaskCancel(validCancel)
	if err != nil || cancelAct == nil {
		t.Fatalf("expected valid cancel parse, got: %v", err)
	}
	if clean != "Saya akan membatalkan tugas tersebut." {
		t.Fatalf("unexpected clean text: %s", clean)
	}
	if cancelAct.TaskID != "task_abc" || cancelAct.Reason != "Tidak diperlukan lagi" {
		t.Fatalf("unexpected action: %+v", cancelAct)
	}

	// Reopen
	validReopen := "Saya buka kembali tugas ini untuk perbaikan.\n```cuan-task-reopen\n{\"task_id\":\"task_xyz\",\"reason\":\"Coba lagi setelah migrasi\"}\n```"
	cleanReopen, reopenAct, err := parseInboxTaskReopen(validReopen)
	if err != nil || reopenAct == nil {
		t.Fatalf("expected valid reopen parse, got: %v", err)
	}
	if cleanReopen != "Saya buka kembali tugas ini untuk perbaikan." {
		t.Fatalf("unexpected clean text: %s", cleanReopen)
	}
	if reopenAct.TaskID != "task_xyz" || reopenAct.Reason != "Coba lagi setelah migrasi" {
		t.Fatalf("unexpected action: %+v", reopenAct)
	}

	// Malformed / Empty task_id
	bad := "```cuan-task-cancel\n{\"task_id\":\"\"}\n```"
	if _, _, err := parseInboxTaskCancel(bad); err == nil {
		t.Fatal("expected error for empty task_id")
	}

	badReopen := "```cuan-task-reopen\n{\"task_id\":\"\"}\n```"
	if _, _, err := parseInboxTaskReopen(badReopen); err == nil {
		t.Fatal("expected error for empty task_id in reopen")
	}
}

func TestApplyInboxTaskCancelAndReopen(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "proj_1",
		Title:     "Feature Database Migration",
	})
	if err != nil {
		t.Fatalf("create task failed: %v", err)
	}

	room := db.GenerateUUID()
	msgID := db.GenerateUUID()
	q := db.InboxRequest{
		RoomID:    room,
		MessageID: msgID,
		OwnerID:   "owner_test",
		CreatedAt: time.Now(),
	}

	// Test Cancel
	cancelContent := "Membatalkan task database migration.\n```cuan-task-cancel\n{\"task_id\":\"" + created.ID + "\",\"reason\":\"Superseded by v2\"}\n```"
	cancelReply := s.applyInboxTaskCancel(ctx, q, cancelContent)
	if !strings.Contains(cancelReply, "has been cancelled") {
		t.Fatalf("expected cancellation message, got: %s", cancelReply)
	}

	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatalf("get task detail failed: %v", err)
	}
	if detail.Status != task.TaskStatusCancelled {
		t.Fatalf("expected status cancelled after cancel, got: %s", detail.Status)
	}

	// Test Reopen
	reopenContent := "Membuka kembali task database migration.\n```cuan-task-reopen\n{\"task_id\":\"" + created.ID + "\",\"reason\":\"Perbaikan pipeline database\"}\n```"
	reopenReply := s.applyInboxTaskReopen(ctx, q, reopenContent)
	if !strings.Contains(reopenReply, "has been reopened and moved to Backlog") {
		t.Fatalf("expected reopen message, got: %s", reopenReply)
	}

	detailAfterReopen, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatalf("get task detail after reopen failed: %v", err)
	}
	if detailAfterReopen.Status != task.TaskStatusBacklog {
		t.Fatalf("expected status backlog after reopen, got: %s", detailAfterReopen.Status)
	}
}

func TestApplyInboxTaskCancel_BlockedAndFailedUnblocksConversationDone(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        room,
		ProjectID: "default",
		Title:     "Blocked task room",
	}); err != nil {
		t.Fatalf("CreateRoom failed: %v", err)
	}

	// 1. Blocked task with a failed attempt
	failedTask, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Blocked task with failed attempt",
		SourceRoomID: room,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, failedTask.ID, "owner", task.CreateAttemptRequest{
		RunnerID:  "local_terminal",
		AgentName: "agent_lifecycle",
	})
	if err != nil {
		t.Fatalf("CreateAttempt failed: %v", err)
	}
	exitCode := 1
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{
		Status:       task.AttemptStatusFailed,
		ExitCode:     &exitCode,
		ErrorMessage: "read-only mode",
	}); err != nil {
		t.Fatalf("UpdateAttemptStatus failed: %v", err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, failedTask.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("UpdateTask failed: %v", err)
	}

	// 2. Blocked task with no attempts
	noAttemptTask, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Blocked task without attempt",
		SourceRoomID: room,
	})
	if err != nil {
		t.Fatalf("CreateTask (no attempt) failed: %v", err)
	}
	if _, err := s.taskSvc.UpdateTask(ctx, noAttemptTask.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("UpdateTask (no attempt) failed: %v", err)
	}

	// Before cancelling, conversation must be blocked from entering done
	if blocker, err := s.conversationResolutionBlocker(ctx, room); err != nil || blocker == "" {
		t.Fatalf("expected conversation resolution blocker before cancel, got blocker=%q err=%v", blocker, err)
	}

	q := db.InboxRequest{
		RoomID:    room,
		MessageID: db.GenerateUUID(),
		OwnerID:   "owner",
		CreatedAt: time.Now(),
	}

	// Cancel both tasks via chat action
	for _, id := range []string{failedTask.ID, noAttemptTask.ID} {
		reply := s.applyInboxTaskCancel(ctx, q, "Membatalkan task.\n```cuan-task-cancel\n{\"task_id\":\""+id+"\",\"reason\":\"Superseded\"}\n```")
		if !strings.Contains(reply, "has been cancelled") {
			t.Fatalf("expected cancellation confirmation for %s, got: %s", id, reply)
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, id)
		if err != nil {
			t.Fatalf("GetTaskDetail(%s) failed: %v", id, err)
		}
		if detail.Status != task.TaskStatusCancelled {
			t.Fatalf("expected task %s status %q, got %q", id, task.TaskStatusCancelled, detail.Status)
		}
	}

	// Cancelled tasks must not appear in backlog
	backlogItems, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusBacklog})
	if err != nil {
		t.Fatalf("ListTasks(backlog) failed: %v", err)
	}
	for _, item := range backlogItems {
		if item.ID == failedTask.ID || item.ID == noAttemptTask.ID {
			t.Fatalf("cancelled task %s must not remain in backlog", item.ID)
		}
	}

	// Conversation resolution must no longer be blocked
	if blocker, err := s.conversationResolutionBlocker(ctx, room); err != nil || blocker != "" {
		t.Fatalf("expected conversation to be unblocked for done after cancel, got blocker=%q err=%v", blocker, err)
	}
}

func TestApplyInboxTaskClose_MarksDeferredCriteriaAndClosesTask(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Close test"}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Ship core feature",
		SourceRoomID: room,
		Status:       task.TaskStatusBacklog,
		DoDChecklist: []task.DoDItem{
			{ID: "c1", Text: "Core tests pass", Completed: true, Evidence: "go test PASS"},
			{ID: "c2", Text: "Follow-up polish", Completed: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	q := db.InboxRequest{RoomID: room, MessageID: db.GenerateUUID(), OwnerID: "owner", CreatedAt: time.Now()}
	reply := s.applyInboxTaskClose(ctx, q, "Siap, ane tutup sekarang.\n```cuan-task-close\n{\"task_id\":\""+created.ID+"\",\"reason\":\"Deferred polish to follow-up task per Owner decision\",\"not_applicable_ids\":[\"c2\"]}\n```")
	if !strings.Contains(reply, "has been closed as Done") {
		t.Fatalf("expected close confirmation, got: %s", reply)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != task.TaskStatusDone {
		t.Fatalf("expected done status, got %q", detail.Status)
	}
	if !detail.DoDChecklist[1].NotApplicable || detail.DoDChecklist[1].Completed {
		t.Fatalf("expected c2 marked not_applicable, got %+v", detail.DoDChecklist[1])
	}
	if detail.DoDChecklist[1].Evidence == "" {
		t.Fatalf("expected deferral evidence on c2, got %+v", detail.DoDChecklist[1])
	}
}

func TestApplyInboxTaskClose_DefersRemainingUnverifiedItemsWhenOwnerClosesWithReason(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Close unverified"}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Feature shipped, 2 items deferred",
		SourceRoomID: room,
		Status:       task.TaskStatusBacklog,
		DoDChecklist: []task.DoDItem{
			{ID: "c1", Text: "Core passes", Completed: true, Evidence: "go test PASS"},
			{ID: "c2", Text: "Deferred item A", Completed: false},
			{ID: "c3", Text: "Deferred item B", Completed: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &review}); err != nil {
		t.Fatal(err)
	}
	q := db.InboxRequest{RoomID: room, MessageID: db.GenerateUUID(), OwnerID: "owner", CreatedAt: time.Now()}
	reply := s.applyInboxTaskClose(ctx, q, "Siap ditutup.\n```cuan-task-close\n{\"task_id\":\""+created.ID+"\",\"reason\":\"Owner requested closing and deferring remaining items\"}\n```")
	if !strings.Contains(reply, "has been closed as Done") {
		t.Fatalf("expected close confirmation, got: %s", reply)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != task.TaskStatusDone {
		t.Fatalf("expected done, got %q", detail.Status)
	}
	if !detail.DoDChecklist[0].Completed || !detail.DoDChecklist[1].NotApplicable || !detail.DoDChecklist[2].NotApplicable {
		t.Fatalf("expected c1 completed and c2/c3 not_applicable, got %+v", detail.DoDChecklist)
	}
}

func TestApplyInboxResourceGrant_GrantsAndRejectsUnauthenticated(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Grant test"}); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated conversation must fail closed.
	unauth := db.InboxRequest{RoomID: room, MessageID: db.GenerateUUID(), OwnerID: "", CreatedAt: time.Now()}
	denied := s.applyInboxResourceGrant(ctx, unauth, "Oke.\n```cuan-resource-grant\n{\"project_id\":\"default\",\"resource_id\":\"secret:NEW_VPS_SSH_PRIVATE_KEY\",\"scope\":\"project\"}\n```")
	if !strings.Contains(denied, "Only an authenticated Owner") {
		t.Fatalf("expected unauthenticated denial, got: %s", denied)
	}

	// Authenticated Owner grant must record grant and strip fence.
	auth := db.InboxRequest{RoomID: room, MessageID: db.GenerateUUID(), OwnerID: "owner", CreatedAt: time.Now()}
	reply := s.applyInboxResourceGrant(ctx, auth, "Siap, akses SSH VPS baru sudah diizinkan.\n```cuan-resource-grant\n{\"project_id\":\"default\",\"resource_id\":\"secret:NEW_VPS_SSH_PRIVATE_KEY\",\"scope\":\"project\"}\n```")
	if strings.Contains(reply, "cuan-resource-grant") || strings.Contains(reply, "⚠️") {
		t.Fatalf("expected clean grant reply without fence or warning, got: %s", reply)
	}
	if !strings.Contains(reply, "sudah diizinkan") {
		t.Fatalf("expected confirmation text, got: %s", reply)
	}

	// Invalid resource identifier must fail closed.
	invalid := s.applyInboxResourceGrant(ctx, auth, "Oke.\n```cuan-resource-grant\n{\"project_id\":\"default\",\"resource_id\":\"secret:bad key!\",\"scope\":\"project\"}\n```")
	if !strings.Contains(invalid, "Could not grant access") {
		t.Fatalf("expected invalid resource rejection, got: %s", invalid)
	}

	// Coordinator response parser must accept resource_grant.
	parsed, err := decodeInboxCoordinatorResponse(`{"reply":"Siap, akses diizinkan.","topic_title":"","action":{"kind":"resource_grant","payload":{"project_id":"default","resource_id":"secret:NEW_VPS_SSH_PRIVATE_KEY","scope":"project","retry_task":true}}}`)
	if err != nil {
		t.Fatalf("expected resource_grant schema to validate, got: %v", err)
	}
	if !strings.Contains(parsed, "```cuan-resource-grant") {
		t.Fatalf("expected canonical fence marker in normalized output, got: %s", parsed)
	}
}
