package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestBoundTaskCanListAndDownloadOnlyAuthorizedSourceAttachments(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")

	upload := func(name string, content []byte) conversationAttachment {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/attachments", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("upload status=%d body=%s", w.Code, w.Body.String())
		}
		var attachment conversationAttachment
		if err := json.Unmarshal(w.Body.Bytes(), &attachment); err != nil {
			t.Fatal(err)
		}
		return attachment
	}

	input := upload("approved-reference.txt", []byte("approved source attachment"))
	unrelated := upload("unrelated.txt", []byte("must remain unavailable"))
	now := time.Now().UTC()
	messageAt := now
	accept := func(message string, attachmentIDs ...string) db.InboxRequest {
		t.Helper()
		request := db.InboxRequest{
			OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID,
			RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
			State: "completed", CreatedAt: messageAt, Deadline: messageAt.Add(time.Hour), PayloadHash: db.GenerateUUID(),
		}
		content := encodeAttachmentMessage(message, attachmentIDs)
		if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, request, &db.ProjectMessage{
			ID: request.MessageID, RoomID: room.RoomID, AuthorType: "user", AuthorID: "operator_user", Content: content, CreatedAt: messageAt,
		}); err != nil {
			t.Fatal(err)
		}
		messageAt = messageAt.Add(time.Second)
		return request
	}

	_ = accept("Here is the reference", input.ID)
	approved := accept("Approve this plan")
	created, err := s.taskSvc.CreateTaskFromMessage(ctx, owner.ID, approved.MessageID, task.CreateTaskRequest{
		SourceRoomID: room.RoomID, ProjectID: "default", Title: "Use approved reference", Instructions: "Inspect the approved reference.", AssignedAgent: approved.AgentID,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, owner.ID, task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: approved.AgentID})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, owner.ID, task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	_, _, capability, cleanup, err := s.issueTaskAgent(ctx, created.ID, attempt.ID, approved.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	get := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID, nil)
	get.Header.Set("Authorization", "Bearer "+capability)
	getResult := httptest.NewRecorder()
	s.Router().ServeHTTP(getResult, get)
	if getResult.Code != http.StatusOK {
		t.Fatalf("task get status=%d body=%s", getResult.Code, getResult.Body.String())
	}
	var detail struct {
		SourceAttachments []taskAgentInputAttachment `json:"source_attachments"`
	}
	if err := json.Unmarshal(getResult.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.SourceAttachments) != 1 || detail.SourceAttachments[0].ID != input.ID || detail.SourceAttachments[0].URL != "/attachments/"+input.ID {
		t.Fatalf("task did not receive the authorized source attachment metadata: %#v", detail.SourceAttachments)
	}
	_, inputPath, err := loadAttachment(owner.ID, input.ID)
	if err != nil || strings.Contains(getResult.Body.String(), inputPath) {
		t.Fatal("task get exposed the server's attachment storage path")
	}

	download := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/attachments/"+input.ID, nil)
	download.Header.Set("Authorization", "Bearer "+capability)
	downloadResult := httptest.NewRecorder()
	s.Router().ServeHTTP(downloadResult, download)
	if downloadResult.Code != http.StatusOK || downloadResult.Body.String() != "approved source attachment" {
		t.Fatalf("bound source download status=%d body=%q", downloadResult.Code, downloadResult.Body.String())
	}
	if downloadResult.Header().Get("Cache-Control") != "private, no-store" || downloadResult.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("source attachment response lacks private download headers")
	}

	for _, id := range []string{unrelated.ID, db.GenerateUUID()} {
		foreign := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/attachments/"+id, nil)
		foreign.Header.Set("Authorization", "Bearer "+capability)
		foreignResult := httptest.NewRecorder()
		s.Router().ServeHTTP(foreignResult, foreign)
		if foreignResult.Code != http.StatusNotFound || strings.Contains(foreignResult.Body.String(), "must remain unavailable") {
			t.Fatalf("unreferenced attachment %s escaped task scope: status=%d", id, foreignResult.Code)
		}
	}
	crossTask := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/another-task/attachments/"+input.ID, nil)
	crossTask.Header.Set("Authorization", "Bearer "+capability)
	crossTaskResult := httptest.NewRecorder()
	s.Router().ServeHTTP(crossTaskResult, crossTask)
	if crossTaskResult.Code != http.StatusForbidden {
		t.Fatalf("task capability crossed into another task: status=%d", crossTaskResult.Code)
	}
}
