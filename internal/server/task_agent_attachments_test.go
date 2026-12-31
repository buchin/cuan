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
	if _, err := s.crmUpsertWithSession(ctx, "fixture_guest", "fixture", "Fixture Contact", "", room.RoomID); err != nil {
		t.Fatal(err)
	}
	contact, err := s.crmContactForSession(ctx, room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	const memoryBody = "fixture contact memory available only in source room"
	if _, err := s.memorySave(ctx, ContactMemory{ID: db.GenerateUUID(), ContactID: contact.ID, Kind: "note", Body: memoryBody, RecordedBy: "You", SourceRoomID: room.RoomID, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	search := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/resources/search?category=context", nil)
	search.Header.Set("Authorization", "Bearer "+capability)
	searchResult := httptest.NewRecorder()
	s.Router().ServeHTTP(searchResult, search)
	if searchResult.Code != http.StatusOK || !strings.Contains(searchResult.Body.String(), "context:attachment:"+input.ID) || !strings.Contains(searchResult.Body.String(), "context:contact-memory:") || strings.Contains(searchResult.Body.String(), memoryBody) {
		t.Fatalf("task context catalog did not expose only scoped metadata: status=%d body=%s", searchResult.Code, searchResult.Body.String())
	}
	readContext := func(id string) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"`+id+`"}`))
		request.Header.Set("Authorization", "Bearer "+capability)
		result := httptest.NewRecorder()
		s.Router().ServeHTTP(result, request)
		if result.Code != http.StatusOK {
			t.Fatalf("task-scoped context read %s status=%d body=%s", id, result.Code, result.Body.String())
		}
		return result.Body.String()
	}
	if !strings.Contains(readContext("context:attachment:"+input.ID), "approved source attachment") {
		t.Fatal("approved task attachment was not pulled on demand")
	}
	var contactResources struct {
		Resources []taskResource `json:"resources"`
	}
	if err := json.Unmarshal(searchResult.Body.Bytes(), &contactResources); err != nil {
		t.Fatal(err)
	}
	var memoryID string
	for _, resource := range contactResources.Resources {
		if strings.HasPrefix(resource.ID, "context:contact-memory:") {
			memoryID = resource.ID
			break
		}
	}
	if memoryID == "" || !strings.Contains(readContext(memoryID), memoryBody) {
		t.Fatal("source-room contact memory was not pulled on demand")
	}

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

func TestBoundTaskCanDownloadOnlySameTaskDeliveredAttachments(t *testing.T) {
	s, token, _, _ := inboxFixture(t)
	ctx := context.Background()
	owner, err := s.authSvc.ValidateToken(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	now := time.Now().UTC()

	accept := func(message string) db.InboxRequest {
		t.Helper()
		request := db.InboxRequest{
			OwnerID: owner.ID, AgentID: "agent_lifecycle", RoomID: room.RoomID,
			RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), ReplyID: db.GenerateUUID(),
			State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour), PayloadHash: db.GenerateUUID(),
		}
		if _, _, err := s.projectStudioRepo.(db.InboxRequestRepository).AcceptInboxRequest(ctx, request, &db.ProjectMessage{
			ID: request.MessageID, RoomID: room.RoomID, AuthorType: "user", AuthorID: "operator_user", Content: message, CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		return request
	}

	makeTaskWithDelivery := func(title, fileName, content string) (*task.TaskDetailResponse, *task.TaskAttempt, conversationAttachment) {
		t.Helper()
		req := accept("Approve " + title)
		created, err := s.taskSvc.CreateTaskFromMessage(ctx, owner.ID, req.MessageID, task.CreateTaskRequest{
			SourceRoomID: room.RoomID, ProjectID: "default", Title: title, Instructions: "Deliver " + fileName, AssignedAgent: req.AgentID,
		})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, owner.ID, task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: req.AgentID})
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
		detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		file := preparedTaskArtifact{
			attachment: conversationAttachment{
				ID:   delegationMessageID("delivered:" + attempt.ID),
				Name: fileName,
				Type: "text/plain; charset=utf-8",
				Size: int64(len(content)),
				URL:  "/api/v1/chat/attachments/" + delegationMessageID("delivered:"+attempt.ID),
			},
			data: []byte(content),
		}
		if err := s.publishTaskArtifacts(ctx, detail, owner.ID, []preparedTaskArtifact{file}); err != nil {
			t.Fatal(err)
		}
		return detail, attempt, file.attachment
	}

	taskA, attemptA, deliveredA := makeTaskWithDelivery("Task A", "screenshot-a.txt", "task A deliverable")
	_, _, deliveredB := makeTaskWithDelivery("Task B", "screenshot-b.txt", "task B secret deliverable")

	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attemptA.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	verifierAttempt, err := s.taskSvc.CreateAttempt(ctx, taskA.ID, owner.ID, task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, verifierAttempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	_, _, capability, cleanup, err := s.issueTaskAgent(ctx, taskA.ID, verifierAttempt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	get := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+taskA.ID, nil)
	get.Header.Set("Authorization", "Bearer "+capability)
	getResult := httptest.NewRecorder()
	s.Router().ServeHTTP(getResult, get)
	if getResult.Code != http.StatusOK {
		t.Fatalf("task get status=%d body=%s", getResult.Code, getResult.Body.String())
	}
	var payload struct {
		DeliveredArtifacts []map[string]string `json:"delivered_artifacts"`
	}
	if err := json.Unmarshal(getResult.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.DeliveredArtifacts) != 1 || payload.DeliveredArtifacts[0]["attachment_id"] != deliveredA.ID || payload.DeliveredArtifacts[0]["url"] != "/attachments/"+deliveredA.ID {
		t.Fatalf("unexpected delivered_artifacts metadata: %#v", payload.DeliveredArtifacts)
	}

	download := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+taskA.ID+"/attachments/"+deliveredA.ID, nil)
	download.Header.Set("Authorization", "Bearer "+capability)
	downloadResult := httptest.NewRecorder()
	s.Router().ServeHTTP(downloadResult, download)
	if downloadResult.Code != http.StatusOK || downloadResult.Body.String() != "task A deliverable" {
		t.Fatalf("same-task delivered download status=%d body=%q", downloadResult.Code, downloadResult.Body.String())
	}
	if downloadResult.Header().Get("Cache-Control") != "private, no-store" || downloadResult.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("delivered attachment response lacks private download headers")
	}

	other := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+taskA.ID+"/attachments/"+deliveredB.ID, nil)
	other.Header.Set("Authorization", "Bearer "+capability)
	otherResult := httptest.NewRecorder()
	s.Router().ServeHTTP(otherResult, other)
	if otherResult.Code != http.StatusNotFound || strings.Contains(otherResult.Body.String(), "secret") {
		t.Fatalf("other task deliverable escaped task scope: status=%d", otherResult.Code)
	}
}
