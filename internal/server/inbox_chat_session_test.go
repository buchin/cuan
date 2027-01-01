package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/inboxsandbox"
	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestInboxChatSession_PerTurnEphemeralAuthAndSandboxIsolation(t *testing.T) {
	s, ownerToken := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(context.Background(), ownerToken)
	if err != nil || owner == nil {
		t.Fatalf("failed to validate owner token: %v", err)
	}

	apiSrv := httptest.NewServer(s.Router())
	defer apiSrv.Close()
	s.cfg.RunnerServerURL = apiSrv.URL

	workspace := t.TempDir()
	ctx := context.WithValue(context.Background(), tasteMemberKey{}, owner.ID)
	ctx = context.WithValue(ctx, inboxRequestTraceKey{}, inboxRequestTrace{
		RoomID:    "room-chat-test",
		RequestID: "req-chat-test",
		AgentID:   "agent_cuan",
	})

	sessionPath, cleanup, err := s.prepareInboxChatSession(ctx, workspace, "")
	if err != nil {
		t.Fatalf("prepareInboxChatSession failed: %v", err)
	}
	if sessionPath == "" {
		t.Fatal("expected non-empty chat session path")
	}

	info, err := os.Stat(sessionPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 session file, got err=%v mode=%v", err, info.Mode().Perm())
	}
	raw, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	var session diagnostics.InboxChatSession
	if err := json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	if session.OwnerID != owner.ID || session.Workspace != workspace || session.APIURL != apiSrv.URL || session.AuthToken == "" {
		t.Fatalf("unexpected session payload: %+v", session)
	}
	if session.AuthToken == ownerToken {
		t.Fatal("chat session must mint an ephemeral token rather than reusing ownerToken")
	}

	// Verify the ephemeral token authenticates against the live server API.
	req, _ := http.NewRequest(http.MethodGet, apiSrv.URL+"/api/v1/chat/contacts", nil)
	req.Header.Set("Authorization", "Bearer "+session.AuthToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK with ephemeral token, got %d", resp.StatusCode)
	}

	// Verify sandbox args mount /cuan-inbox-chat.json and mcp_config.json uses --inbox-chat without auth_token.
	home := t.TempDir()
	args, err := inboxsandbox.ArgsWithChat("/bin/sh", home, workspace, nil, "", sessionPath)
	if err != nil {
		t.Fatalf("inboxSandboxArgsWithChat failed: %v", err)
	}
	joined := strings.Join(args, " ")
	canonicalSession, _ := filepath.EvalSymlinks(sessionPath)
	if !strings.Contains(joined, "--ro-bind "+sessionPath+" /cuan-inbox-chat.json") &&
		!strings.Contains(joined, "--ro-bind "+canonicalSession+" /cuan-inbox-chat.json") {
		t.Fatalf("expected /cuan-inbox-chat.json mount in sandbox args: %s", joined)
	}
	if !strings.Contains(joined, "--setenv "+diagnostics.InboxChatSessionFileEnv+" "+inboxSandboxChatSessionPath) ||
		strings.Contains(joined, session.AuthToken) {
		t.Fatal("expected CLI to receive only the private session path")
	}

	mcpConfigPath, err := inboxsandbox.PrepareChatMCPBoundary(home)
	if err != nil {
		t.Fatal(err)
	}
	mcpRaw, _ := os.ReadFile(mcpConfigPath)
	if !strings.Contains(string(mcpRaw), "--inbox-chat") || strings.Contains(string(mcpRaw), "auth_token") || strings.Contains(string(mcpRaw), session.AuthToken) {
		t.Fatalf("invalid chat MCP config: %s", string(mcpRaw))
	}

	// Cleanup must delete the session file and revoke the ephemeral token.
	cleanup()
	if _, err := os.Stat(sessionPath); !os.IsNotExist(err) {
		t.Fatal("expected session file to be removed on cleanup")
	}
	req2, _ := http.NewRequest(http.MethodGet, apiSrv.URL+"/api/v1/chat/contacts", nil)
	req2.Header.Set("Authorization", "Bearer "+session.AuthToken)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after cleanup revocation, got %d", resp2.StatusCode)
	}
}

func TestInboxRuntimeStream_AllowsAllNativeMCPTools(t *testing.T) {
	tools := []string{
		"cuan-inspect/list_inbox_conversations",
		"cuan-inspect/get_inbox_messages",
		"cuan-inspect/read_inbox_attachment",
		"cuan-inspect/resolve_inbox_conversation",
		"cuan-inspect/delete_inbox_message",
		"cuan-inspect/list_tasks",
		"cuan-inspect/get_task",
		"cuan-inspect/list_projects",
		"cuan-inspect/get_project",
		"cuan-inspect/list_project_deployments",
		"cuan-inspect/get_project_deployment",
		"cuan-inspect/list_provider_accounts",
		"cuan-inspect/list_team_members",
		"cuan-inspect/get_brand_memory",
	}
	for _, tool := range tools {
		if !isSafeInboxTool(tool) {
			t.Fatalf("expected %s to be allowed by isSafeInboxTool", tool)
		}
	}
}

func TestInboxChatSession_PrereqDiagnosisAndTraceOnMissingOwner(t *testing.T) {
	if got := diagnoseInboxChatSessionPrereqs(context.Background(), true); got != "missing_trace" {
		t.Fatalf("expected missing_trace, got %q", got)
	}
	ctx := context.WithValue(context.Background(), inboxRequestTraceKey{}, inboxRequestTrace{RequestID: "req-1"})
	if got := diagnoseInboxChatSessionPrereqs(ctx, true); got != "missing_room_id" {
		t.Fatalf("expected missing_room_id, got %q", got)
	}
	ctx = context.WithValue(context.Background(), inboxRequestTraceKey{}, inboxRequestTrace{RoomID: "room-1"})
	if got := diagnoseInboxChatSessionPrereqs(ctx, true); got != "missing_request_id" {
		t.Fatalf("expected missing_request_id, got %q", got)
	}
	ctx = context.WithValue(context.Background(), inboxRequestTraceKey{}, inboxRequestTrace{RoomID: "room-1", RequestID: "req-1"})
	if got := diagnoseInboxChatSessionPrereqs(ctx, true); got != "missing_owner" {
		t.Fatalf("expected missing_owner, got %q", got)
	}
	ctx = context.WithValue(ctx, tasteMemberKey{}, "owner-1")
	if got := diagnoseInboxChatSessionPrereqs(ctx, false); got != "auth_service_unavailable" {
		t.Fatalf("expected auth_service_unavailable, got %q", got)
	}
	if got := diagnoseInboxChatSessionPrereqs(ctx, true); got != "" {
		t.Fatalf("expected empty reason when all prereqs satisfied, got %q", got)
	}

	s, _ := setupTestChatServer(t)
	s.cfg.Environment = "staging"
	home := t.TempDir()
	workspace := t.TempDir()
	var steps []string
	// Missing tasteMemberKey should trigger explicit chat_session skip trace + execution_metadata, not silent fallback.
	noOwnerCtx := context.WithValue(context.Background(), inboxRequestTraceKey{}, inboxRequestTrace{RoomID: "room-trace", RequestID: "req-trace", AgentID: "agent_cuan"})
	_, _ = s.executeInboxCLIWithSafety(noOwnerCtx, "Coordinator", "agy", "Cek inbox", home, workspace, func(k, v string) {
		steps = append(steps, k+":"+v)
	}, nil)

	joined := strings.Join(steps, "\n")
	if !strings.Contains(joined, "chat_session:") || !strings.Contains(joined, "missing_owner") {
		t.Fatalf("expected chat_session skip diagnostic with missing_owner in steps, got:\n%s", joined)
	}
	if !strings.Contains(joined, "execution_metadata:") || !strings.Contains(joined, "harness=agy") || !strings.Contains(joined, "chat_session_attached=false") {
		t.Fatalf("expected execution_metadata step with harness and chat_session_attached=false, got:\n%s", joined)
	}
}

func TestInboxContactsIncludeProjectIDAndEnforceOwnerAuth(t *testing.T) {
	s, ownerToken := setupTestChatServer(t)
	ctx := context.Background()

	for _, proj := range []struct{ id, name string }{
		{"proj_alpha", "Alpha"},
		{"proj_beta", "Beta"},
	} {
		if s.projectSvc != nil && s.projectSvc.Store() != nil {
			_ = s.projectSvc.Store().CreateProject(ctx, &project.Project{
				ID:   proj.id,
				Name: proj.name,
			})
		}
		if s.projectRepo != nil {
			_ = s.projectRepo.CreateProject(ctx, &db.Project{
				ID:   proj.id,
				Name: proj.name,
			})
		}
	}

	roomA := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_alpha",
		Title:     "Alpha Discussion",
		Topic:     "agent-topic:agent_cuan",
	}
	roomB := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_beta",
		Title:     "Beta Discussion",
		Topic:     "agent-topic:agent_cuan",
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, roomA); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, roomB); err != nil {
		t.Fatal(err)
	}

	tDone, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "proj_alpha",
		SourceRoomID: roomA.ID,
		Title:        "Alpha Done Task",
		Instructions: "Done work",
	})
	if err != nil {
		t.Fatal(err)
	}
	reviewStatus := task.TaskStatusReview
	completeNote := "Verified"
	if _, err := s.taskSvc.UpdateTask(ctx, tDone.ID, "owner", task.UpdateTaskRequest{Status: &reviewStatus, CompleteNote: &completeNote}); err != nil {
		t.Fatal(err)
	}
	doneStatus := task.TaskStatusDone
	if _, err := s.taskSvc.UpdateTask(ctx, tDone.ID, "owner", task.UpdateTaskRequest{Status: &doneStatus}); err != nil {
		t.Fatal(err)
	}

	tFail, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "proj_alpha",
		SourceRoomID: roomA.ID,
		Title:        "Alpha Blocked Task",
		Instructions: "Blocked work",
	})
	if err != nil {
		t.Fatal(err)
	}
	blockedStatus := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, tFail.ID, "owner", task.UpdateTaskRequest{Status: &blockedStatus}); err != nil {
		t.Fatal(err)
	}

	// 1. Unauthenticated requests to protected Owner Inbox & task endpoints must be rejected with 401.
	for _, path := range []string{
		"/api/v1/chat/contacts",
		"/api/v1/chat/conversations/" + roomA.ID + "/messages",
		"/api/v1/tasks",
		"/api/v1/tasks/" + tDone.ID,
	} {
		rec := httptest.NewRecorder()
		s.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated GET %s, got %d", path, rec.Code)
		}
	}

	// 2. Bound task capability token cannot call Owner Inbox endpoints or read Owner rooms.
	tRunning, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "proj_beta",
		SourceRoomID: roomB.ID,
		Title:        "Beta Running Task",
		Instructions: "Running work",
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, tRunning.ID, "runner", task.CreateAttemptRequest{RunnerID: "r1", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	_, _ = s.taskSvc.UpdateTask(ctx, tRunning.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	_, _ = s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, taskCapToken, cleanupCap, err := s.issueTaskAgent(context.WithValue(ctx, taskAgentWorkspaceKey{}, t.TempDir()), tRunning.ID, att.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupCap()

	reqTaskToOwner := httptest.NewRequest(http.MethodGet, "/api/v1/chat/conversations/"+roomA.ID+"/messages", nil)
	reqTaskToOwner.Header.Set("Authorization", "Bearer "+taskCapToken)
	recTaskToOwner := httptest.NewRecorder()
	s.Router().ServeHTTP(recTaskToOwner, reqTaskToOwner)
	if recTaskToOwner.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when task capability token calls Owner Inbox endpoint, got %d", recTaskToOwner.Code)
	}

	reqTaskScoped := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+tRunning.ID+"/chat/conversations/"+roomA.ID+"/messages", nil)
	reqTaskScoped.Header.Set("Authorization", "Bearer "+taskCapToken)
	recTaskScoped := httptest.NewRecorder()
	s.Router().ServeHTTP(recTaskScoped, reqTaskScoped)
	if recTaskScoped.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when task capability reads Owner room via task-agent endpoint, got %d (%s)", recTaskScoped.Code, recTaskScoped.Body.String())
	}

	// 3. Authenticated Owner / coordinator session filters by project_id and gets project_id + task breakdown.
	apiSrv := httptest.NewServer(s.Router())
	defer apiSrv.Close()
	s.cfg.RunnerServerURL = apiSrv.URL
	owner, err := s.authSvc.ValidateToken(ctx, ownerToken)
	if err != nil || owner == nil {
		t.Fatalf("validate owner token: %v", err)
	}
	chatCtx := context.WithValue(ctx, tasteMemberKey{}, owner.ID)
	chatCtx = context.WithValue(chatCtx, inboxRequestTraceKey{}, inboxRequestTrace{
		RoomID:    roomA.ID,
		RequestID: "req-inbox-inspect",
		AgentID:   "agent_cuan",
	})
	sessPath, sessCleanup, err := s.prepareInboxChatSession(chatCtx, t.TempDir(), "")
	if err != nil || sessPath == "" {
		t.Fatalf("prepareInboxChatSession failed: path=%q err=%v", sessPath, err)
	}
	defer sessCleanup()

	rawSess, _ := os.ReadFile(sessPath)
	var sess diagnostics.InboxChatSession
	_ = json.Unmarshal(rawSess, &sess)

	reqContacts := httptest.NewRequest(http.MethodGet, "/api/v1/chat/contacts?project_id=proj_alpha", nil)
	reqContacts.Header.Set("Authorization", "Bearer "+sess.AuthToken)
	recContacts := httptest.NewRecorder()
	s.Router().ServeHTTP(recContacts, reqContacts)
	if recContacts.Code != http.StatusOK {
		t.Fatalf("expected 200 for filtered contacts, got %d: %s", recContacts.Code, recContacts.Body.String())
	}
	var payload struct {
		Contacts []ChatContact `json:"contacts"`
	}
	if err := json.Unmarshal(recContacts.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Contacts) != 1 || payload.Contacts[0].ConversationID != roomA.ID || payload.Contacts[0].ProjectID != "proj_alpha" {
		t.Fatalf("expected only roomA for proj_alpha, got: %+v", payload.Contacts)
	}
	if payload.Contacts[0].TaskCount != 2 || payload.Contacts[0].DoneTasks != 1 || payload.Contacts[0].FailedTasks != 1 {
		t.Fatalf("expected task breakdown (total=2 done=1 failed=1), got: %+v", payload.Contacts[0])
	}

	// Verify diagnostics.CuanClient.ListConversationsPage works identically for both project ID and project name.
	diagClient := &diagnostics.CuanClient{
		BaseURL:    apiSrv.URL,
		AuthToken:  sess.AuthToken,
		HTTPClient: apiSrv.Client(),
	}
	for _, filter := range []string{"proj_alpha", "Alpha"} {
		page, err := diagClient.ListConversationsPage(ctx, filter, 10, 0)
		if err != nil {
			t.Fatalf("ListConversationsPage(%q) failed: %v", filter, err)
		}
		if page.TotalCount != 1 || len(page.Conversations) != 1 {
			t.Fatalf("ListConversationsPage(%q) expected 1 conversation, got %d (%+v)", filter, len(page.Conversations), page.Conversations)
		}
		if page.Conversations[0]["id"] != roomA.ID || page.Conversations[0]["project_id"] != "proj_alpha" {
			t.Fatalf("ListConversationsPage(%q) returned unexpected conversation: %+v", filter, page.Conversations[0])
		}
	}
}
