package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestTaskAgentIsolatedChatLifecycleAndOwnerIsolation(t *testing.T) {
	s, ownerRoomID, ownerCall, _ := inboxFixture(t)
	ctx := context.Background()
	if err := s.agentRepo.CreateAgent(ctx, &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Harness: "agy", Enabled: true, Status: db.AgentStatusActive}); err != nil {
		t.Fatal(err)
	}
	uuidOwnerRoomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: uuidOwnerRoomID, ProjectID: "default", Title: "Owner Room", Topic: "agent-topic:agent_cuan"}); err != nil {
		t.Fatal(err)
	}

	// Create Task A (active)
	taskA, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "QA Live Chat Test A", Instructions: "Test isolated chat"})
	if err != nil {
		t.Fatal(err)
	}
	attA, err := s.taskSvc.CreateAttempt(ctx, taskA.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_qa"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	_, _ = s.taskSvc.UpdateTask(ctx, taskA.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	_, _ = s.taskSvc.UpdateAttemptStatus(ctx, attA.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, tokenA, cleanupA, err := s.issueTaskAgent(ctx, taskA.ID, attA.ID, "agent_qa")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupA()

	// Create Task B (active) to verify cross-task isolation
	taskB, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "QA Live Chat Test B", Instructions: "Other task"})
	if err != nil {
		t.Fatal(err)
	}
	attB, err := s.taskSvc.CreateAttempt(ctx, taskB.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_qa"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.taskSvc.UpdateTask(ctx, taskB.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	_, _ = s.taskSvc.UpdateAttemptStatus(ctx, attB.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, tokenB, cleanupB, err := s.issueTaskAgent(ctx, taskB.ID, attB.ID, "agent_qa")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupB()

	// 1. Task A creates an isolated test room
	isoRoomID := db.GenerateUUID()
	createBody, _ := json.Marshal(map[string]string{
		"agent_id":   "agent_cuan",
		"request_id": isoRoomID,
		"title":      "QA Isolated Room",
	})
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+taskA.ID+"/chat/conversations", bytes.NewReader(createBody))
	createReq.Header.Set("Authorization", "Bearer "+tokenA)
	createRec := httptest.NewRecorder()
	s.router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("expected 200 creating isolated room, got %d: %s", createRec.Code, createRec.Body.String())
	}

	var contact ChatContact
	if err := json.Unmarshal(createRec.Body.Bytes(), &contact); err != nil {
		t.Fatal(err)
	}
	if contact.ActorType != db.ActorTypeTaskSession || contact.ActorHandle != db.TaskSessionActorHandle || contact.CreatedByTaskID != taskA.ID {
		t.Fatalf("unexpected contact actor metadata: %+v", contact)
	}

	storedRoom, err := s.projectStudioRepo.GetRoomByID(ctx, isoRoomID)
	if err != nil {
		t.Fatalf("expected stored room, got err: %v", err)
	}
	if storedRoom.ActorType != db.ActorTypeTaskSession || storedRoom.ActorHandle != db.TaskSessionActorHandle || storedRoom.CreatedByTaskID != taskA.ID {
		t.Fatalf("stored room missing actor metadata: %+v", storedRoom)
	}
	ownerContact := func(query string, wantPresent bool, wantMessages bool) {
		t.Helper()
		rec := ownerCall(http.MethodGet, "/api/v1/chat/contacts"+query, "")
		var response struct{ Contacts []ChatContact }
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil {
			t.Fatalf("owner inbox: %d %s", rec.Code, rec.Body.String())
		}
		for _, contact := range response.Contacts {
			if contact.ConversationID == isoRoomID {
				if !wantPresent || contact.HasMessages != wantMessages {
					t.Fatalf("unexpected inbox contact: %+v", contact)
				}
				return
			}
		}
		if wantPresent {
			t.Fatalf("room missing from owner inbox for %s", query)
		}
	}
	ownerContact("?status=discussion", false, false)
	ownerContact("?q=QA%20Isolated%20Room", true, false)

	// 2. Task A sends a message into its own isolated room
	msgReqID := db.GenerateUUID()
	sendBody, _ := json.Marshal(map[string]string{
		"message":    "Halo @cuan, ini pesan uji dari @qa",
		"request_id": msgReqID,
	})
	sendReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+taskA.ID+"/chat/conversations/"+isoRoomID+"/messages", bytes.NewReader(sendBody))
	sendReq.Header.Set("Authorization", "Bearer "+tokenA)
	sendRec := httptest.NewRecorder()
	s.router.ServeHTTP(sendRec, sendReq)
	if sendRec.Code != http.StatusAccepted && sendRec.Code != http.StatusOK {
		t.Fatalf("expected 202/200 sending isolated message, got %d: %s", sendRec.Code, sendRec.Body.String())
	}

	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, isoRoomID)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 stored message, got %d (err=%v)", len(msgs), err)
	}
	if msgs[0].AuthorID != "task_qa:"+taskA.ID || msgs[0].AuthorName != db.TaskSessionActorHandle {
		t.Fatalf("expected task-session author %q, got id=%q name=%q", db.TaskSessionActorHandle, msgs[0].AuthorID, msgs[0].AuthorName)
	}
	if msgs[0].ActorType != db.ActorTypeTaskSession || msgs[0].ActorHandle != db.TaskSessionActorHandle || msgs[0].SourceTaskID != taskA.ID {
		t.Fatalf("stored message missing task actor metadata: %+v", msgs[0])
	}
	ownerContact("?status=discussion", true, true)

	// 3. Task A reads messages from its own isolated room and sees actor metadata in DTO
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+taskA.ID+"/chat/conversations/"+isoRoomID+"/messages", nil)
	getReq.Header.Set("Authorization", "Bearer "+tokenA)
	getRec := httptest.NewRecorder()
	s.router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 reading isolated messages, got %d: %s", getRec.Code, getRec.Body.String())
	}
	var msgResp struct {
		Contact  ChatContact      `json:"contact"`
		Messages []ChatMessageDTO `json:"messages"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &msgResp); err != nil {
		t.Fatal(err)
	}
	if msgResp.Contact.ActorType != db.ActorTypeTaskSession || msgResp.Contact.ActorHandle != db.TaskSessionActorHandle {
		t.Fatalf("expected contact actor metadata in GET messages, got %+v", msgResp.Contact)
	}
	if len(msgResp.Messages) != 1 || msgResp.Messages[0].ActorType != db.ActorTypeTaskSession || msgResp.Messages[0].ActorHandle != db.TaskSessionActorHandle || msgResp.Messages[0].SourceTaskID != taskA.ID {
		t.Fatalf("expected message actor metadata in DTO, got %+v", msgResp.Messages)
	}

	// 4. Internal Task A can list its isolated room and internal Owner rooms (read-only),
	// while never seeing another task's isolated test room.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+taskA.ID+"/chat/conversations", nil)
	listReq.Header.Set("Authorization", "Bearer "+tokenA)
	listRec := httptest.NewRecorder()
	s.router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing rooms, got %d: %s", listRec.Code, listRec.Body.String())
	}
	if !strings.Contains(listRec.Body.String(), isoRoomID) {
		t.Fatalf("task session list missing its own isolated room %s", isoRoomID)
	}
	if !strings.Contains(listRec.Body.String(), uuidOwnerRoomID) {
		t.Fatalf("internal task session should be able to list internal Owner room %s read-only", uuidOwnerRoomID)
	}

	// 4b. Internal Task A can read internal Owner room messages (read-only), for cross-chat context.
	readReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+taskA.ID+"/chat/conversations/"+uuidOwnerRoomID+"/messages", nil)
	readReq.Header.Set("Authorization", "Bearer "+tokenA)
	readRec := httptest.NewRecorder()
	s.router.ServeHTTP(readRec, readReq)
	if readRec.Code != http.StatusOK {
		t.Fatalf("internal task read of %s: expected 200, got %d (%s)", uuidOwnerRoomID, readRec.Code, readRec.Body.String())
	}

	// 5. Strict Isolation: writes to Owner rooms, create collisions, and cross-task isolated reads/writes remain DENIED.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
		token  string
	}{
		{"send to owner room", http.MethodPost, "/api/v1/task-agent/" + taskA.ID + "/chat/conversations/" + ownerRoomID + "/messages", `{"message":"intrusion"}`, tokenA},
		{"send to uuid owner room", http.MethodPost, "/api/v1/task-agent/" + taskA.ID + "/chat/conversations/" + uuidOwnerRoomID + "/messages", `{"message":"intrusion"}`, tokenA},
		{"send to non-uuid default owner room", http.MethodPost, "/api/v1/task-agent/" + taskA.ID + "/chat/conversations/agent_cuan/messages", `{"message":"intrusion"}`, tokenA},
		{"create collision on owner room", http.MethodPost, "/api/v1/task-agent/" + taskA.ID + "/chat/conversations", `{"agent_id":"agent_cuan","request_id":"` + uuidOwnerRoomID + `"}`, tokenA},
		{"task B read task A isolated room", http.MethodGet, "/api/v1/task-agent/" + taskB.ID + "/chat/conversations/" + isoRoomID + "/messages", "", tokenB},
		{"task B send to task A isolated room", http.MethodPost, "/api/v1/task-agent/" + taskB.ID + "/chat/conversations/" + isoRoomID + "/messages", `{"message":"cross-task"}`, tokenB},
	} {
		var rBody *bytes.Reader
		if tc.body != "" {
			rBody = bytes.NewReader([]byte(tc.body))
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(tc.method, tc.path, rBody)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403 Forbidden, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
}
