package server

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// The old dead-end sentence was returned on every owner turn with no action.
// The replacement must say what is stuck, why it cannot self-retry, and what
// will move it — and it must never claim blocked work is still running.
func TestAssessmentExhaustedMessageIsActionable(t *testing.T) {
	detail := &task.TaskDetailResponse{
		Task:          task.Task{ID: "task_msg_exhausted", Status: task.TaskStatusBlocked, CommitSHA: strings.Repeat("a", 40)},
		LatestAttempt: &task.TaskAttempt{ID: "att_exhausted", Status: task.AttemptStatusSucceeded},
	}
	message := assessmentExhaustedMessage(detail)

	if strings.Contains(message, "bukti untuk memulai sesi pemeriksaan terpisah belum lengkap") {
		t.Fatal("the dead-end sentence must be gone")
	}
	if !strings.Contains(message, "komit ini") {
		t.Fatalf("message must reference the checked commit: %s", message)
	}
	if !strings.Contains(message, "perbaikan platform atau bukti baru") {
		t.Fatalf("message must say what will move it forward: %s", message)
	}
	if !strings.Contains(message, "/tasks/task_msg_exhausted") {
		t.Fatalf("message must link the task: %s", message)
	}
	if strings.Contains(strings.ToLower(message), "sedang berjalan") {
		t.Fatal("message must not claim the work is still running")
	}
}

// The receipt is what makes the bound observable; without it there is no way to
// tell a scheduled assessment from an exhausted one after a restart.
func TestAssessmentExhaustedReceiptIsRecordedOnce(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Exhausted receipt"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{}); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}

	s.noteAssessmentExhausted(ctx, detail)
	s.noteAssessmentExhausted(ctx, detail)

	stored, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || stored == nil {
		t.Fatalf("stored detail unavailable: %v", err)
	}
	count := 0
	for _, event := range stored.Activities {
		if event != nil && event.ActivityType == assessmentExhaustedActivity {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("receipt must be written exactly once, got %d", count)
	}
}

// The room message must also be posted once per attempt: repeating the same
// bubble on every owner turn is what made the assistant look passive.
func TestAssessmentExhaustedMessageIsPostedOncePerAttempt(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: "88888888-8888-4888-8888-888888888888", ProjectID: "default", Title: "Exhausted"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Post once", SourceRoomID: "88888888-8888-4888-8888-888888888888"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{}); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	q := db.InboxRequest{RoomID: "88888888-8888-4888-8888-888888888888", AgentID: "agent_cuan"}

	s.notifyAssessmentExhausted(ctx, q, detail)
	s.notifyAssessmentExhausted(ctx, q, detail)

	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, "88888888-8888-4888-8888-888888888888")
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	posted := 0
	for _, m := range messages {
		if strings.Contains(m.Content, assessmentExhaustedEventID(created.ID, detail.LatestAttempt.ID)) {
			posted++
		}
	}
	if posted != 1 {
		t.Fatalf("message must be posted once per attempt, got %d", posted)
	}
}

func TestAssessmentExhaustedMessageDeterministicIDUnderConcurrency(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	roomID := "88888888-8888-4888-8888-888888888889"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Exhausted Concurrent"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{ProjectID: "default", Title: "Concurrent exhausted", SourceRoomID: roomID})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{}); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil || detail.LatestAttempt == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	q := db.InboxRequest{RoomID: roomID, AgentID: "agent_cuan"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.notifyAssessmentExhausted(ctx, q, detail)
		}()
	}
	wg.Wait()

	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	wantID := delegationMessageID(assessmentExhaustedEventID(created.ID, detail.LatestAttempt.ID))
	posted := 0
	for _, m := range messages {
		if m.ID == wantID || strings.Contains(m.Content, assessmentExhaustedEventID(created.ID, detail.LatestAttempt.ID)) {
			posted++
		}
	}
	if posted != 1 {
		t.Fatalf("concurrent notifyAssessmentExhausted posted %d bubbles, want 1", posted)
	}
}
