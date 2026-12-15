package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func TestServer_TaskTerminalWebSocket_RootAndV1Endpoints(t *testing.T) {
	tempBase := t.TempDir()

	cfg := &config.Config{
		WorkspacesDir: tempBase,
		AppMode:       "studio",
	}

	srv := NewServer(cfg, nil)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	testPaths := []string{
		"/api/tasks/task-root-1/terminal",
		"/api/v1/tasks/task-v1-1/terminal",
		"/api/projects/tasks/task-alias-1/terminal",
	}

	for _, taskID := range []string{"task-root-1", "task-v1-1", "task-alias-1"} {
		_ = srv.taskSvc.Store().CreateTask(context.Background(), &task.Task{ID: taskID, Title: "Test Task"})
		_, _ = srv.terminalManager.GetOrCreateSession(context.Background(), taskID, "interactive", 80, 24)
	}

	for _, path := range testPaths {
		wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + path
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("Dial %s failed: %v", path, err)
		}

		if resp.StatusCode != http.StatusSwitchingProtocols {
			t.Errorf("expected 101 Switching Protocols for %s, got %d", path, resp.StatusCode)
		}

		// Read handshake message
		_, payload, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage from %s failed: %v", path, err)
		}

		var msg terminal.TerminalMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			t.Fatalf("unmarshal handshake from %s: %v", path, err)
		}
		if msg.Type != "connected" {
			t.Errorf("expected connected msg from %s, got %s", path, msg.Type)
		}

		conn.Close()
	}
}

func TestServer_TaskTerminalWebSocket_InteractiveTakeOverAndResize(t *testing.T) {
	tempBase := t.TempDir()

	cfg := &config.Config{
		WorkspacesDir: tempBase,
		AppMode:       "studio",
	}

	srv := NewServer(cfg, nil)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	taskID := "task-interactive-drill"
	_ = srv.taskSvc.Store().CreateTask(context.Background(), &task.Task{ID: taskID, Title: "Test Task"})
	_, _ = srv.terminalManager.GetOrCreateSession(context.Background(), taskID, "interactive", 80, 24)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/tasks/" + taskID + "/terminal"

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	// 1. Drain handshake
	_, _, _ = conn.ReadMessage()

	// 2. Resize
	if err := conn.WriteJSON(terminal.TerminalMessage{Type: "resize", Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("write resize: %v", err)
	}

	// 3. Send echo
	marker := "CUAN_STUDIO_TERMINAL_VERIFIED"
	if err := conn.WriteJSON(terminal.TerminalMessage{Type: "input", Data: "echo '" + marker + "'\n"}); err != nil {
		t.Fatalf("write input: %v", err)
	}

	// 4. Verify output received
	found := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		_, chunk, rErr := conn.ReadMessage()
		if rErr != nil {
			continue
		}
		if strings.Contains(string(chunk), marker) {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("did not observe %s in terminal WebSocket stream", marker)
	}

	// 5. Query active sessions status endpoint
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/terminal/sessions", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/terminal/sessions: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from sessions status, got %d", resp.StatusCode)
	}

	var statusResp struct {
		Count    int `json:"count"`
		Sessions []struct {
			TaskID  string `json:"task_id"`
			Cols    uint16 `json:"cols"`
			Rows    uint16 `json:"rows"`
			WorkDir string `json:"work_dir"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		t.Fatalf("decode sessions status: %v", err)
	}

	if statusResp.Count < 1 {
		t.Fatalf("expected at least 1 active session, got %d", statusResp.Count)
	}

	foundTask := false
	for _, s := range statusResp.Sessions {
		if s.TaskID == taskID {
			foundTask = true
			if s.Cols != 100 || s.Rows != 30 {
				t.Errorf("expected 100x30, got %dx%d", s.Cols, s.Rows)
			}
			expectedWorkDir := filepath.Join(tempBase, taskID)
			if s.WorkDir != expectedWorkDir {
				t.Errorf("expected workDir %s, got %s", expectedWorkDir, s.WorkDir)
			}
		}
	}
	if !foundTask {
		t.Errorf("task %s not found in sessions status", taskID)
	}

	// 6. Close session via DELETE endpoint
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/tasks/"+taskID+"/terminal", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE /api/tasks/{id}/terminal: %v", err)
	}
	defer delResp.Body.Close()

	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for delete session, got %d", delResp.StatusCode)
	}
}

func TestServer_TaskTerminalWebSocket_WatchMode(t *testing.T) {
	tempBase := t.TempDir()

	cfg := &config.Config{
		WorkspacesDir: tempBase,
	}

	srv := NewServer(cfg, nil)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	taskID := "task-watch-drill"
	_ = srv.taskSvc.Store().CreateTask(context.Background(), &task.Task{ID: taskID, Title: "Test Task"})
	_, _ = srv.terminalManager.GetOrCreateSession(context.Background(), taskID, "watch", 80, 24)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/tasks/" + taskID + "/terminal?mode=watch"

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	// Drain handshake
	_, payload, _ := conn.ReadMessage()
	var msg terminal.TerminalMessage
	_ = json.Unmarshal(payload, &msg)
	if msg.Mode != "watch" {
		t.Fatalf("expected watch mode, got %s", msg.Mode)
	}

	// Writing input in watch mode must return error
	_ = conn.WriteJSON(terminal.TerminalMessage{Type: "input", Data: "echo 'blocked'\n"})

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, errChunk, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	var errMsg terminal.TerminalMessage
	_ = json.Unmarshal(errChunk, &errMsg)
	if errMsg.Type != "error" {
		t.Fatalf("expected error message in watch mode, got: %s", errMsg.Type)
	}
}

func TestServer_TaskTerminalWebSocket_Authentication(t *testing.T) {
	tempBase := t.TempDir()

	memStore := auth.NewMemoryStore()
	authSvc := auth.NewService(memStore)
	authResp, err := authSvc.Setup(context.Background(), "buchin@dropsugar.com", "supersecretpassword123")
	if err != nil {
		t.Fatalf("auth setup failed: %v", err)
	}
	validToken := authResp.Token

	cfg := &config.Config{
		WorkspacesDir: tempBase,
	}

	srv := NewServer(cfg, nil, authSvc)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	taskID := "task-auth-drill"
	_ = srv.taskSvc.Store().CreateTask(context.Background(), &task.Task{ID: taskID, Title: "Test Task"})
	_, _ = srv.terminalManager.GetOrCreateSession(context.Background(), taskID, "interactive", 80, 24)
	baseURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/tasks/task-auth-drill/terminal"

	// 1. Unauthenticated request without token must fail (401 Unauthorized)
	_, resp, err := websocket.DefaultDialer.Dial(baseURL, nil)
	if err == nil {
		t.Fatal("expected dial error without token, got nil")
	}
	if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
	}

	// 2. Authenticated request with query parameter ?token=...
	wsURLWithToken := baseURL + "?token=" + validToken
	conn1, resp1, err := websocket.DefaultDialer.Dial(wsURLWithToken, nil)
	if err != nil {
		t.Fatalf("dial with query token failed: %v", err)
	}
	if resp1.StatusCode != http.StatusSwitchingProtocols {
		t.Errorf("expected 101 Switching Protocols, got %d", resp1.StatusCode)
	}
	conn1.Close()

	// 3. Authenticated request with Authorization header
	header := make(http.Header)
	header.Set("Authorization", "Bearer "+validToken)
	conn2, resp2, err := websocket.DefaultDialer.Dial(baseURL, header)
	if err != nil {
		t.Fatalf("dial with auth header failed: %v", err)
	}
	if resp2.StatusCode != http.StatusSwitchingProtocols {
		t.Errorf("expected 101 Switching Protocols, got %d", resp2.StatusCode)
	}
	conn2.Close()

	// 4. Authenticated request with WebSocket subprotocol (token.<token>)
	dialer := &websocket.Dialer{
		Subprotocols: []string{"cuan-terminal", "token." + validToken},
	}
	conn3, resp3, err := dialer.Dial(baseURL, nil)
	if err != nil {
		t.Fatalf("dial with subprotocol failed: %v", err)
	}
	if resp3.StatusCode != http.StatusSwitchingProtocols {
		t.Errorf("expected 101 Switching Protocols, got %d", resp3.StatusCode)
	}
	conn3.Close()
}

func TestServer_RunTaskAgentEndpoint(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	taskID := "task-sprint22-runner"
	_ = srv.taskSvc.Store().CreateTask(context.Background(), &task.Task{ID: taskID, Title: "Test Task"})
	_ = srv.agentRepo.CreateAgent(context.Background(), &cuanDB.Agent{
		ID: "worker-flash", Name: "Worker Flash", Harness: "agy", Enabled: true, Status: cuanDB.AgentStatusActive,
	})

	// 1. Trigger POST /api/v1/tasks/{id}/run-agent
	runURL := ts.URL + "/api/v1/tasks/" + taskID + "/run-agent"
	reqPayload := `{"agent_id":"worker-flash","binary":"agy","prompt":"Write unit test for S22","runner_id":"local_terminal"}`
	req, err := http.NewRequest("POST", runURL, strings.NewReader(reqPayload))
	if err != nil {
		t.Fatalf("create POST /run-agent request failed: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /run-agent failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /run-agent, got %d", resp.StatusCode)
	}

	var runResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&runResp); err != nil {
		t.Fatalf("unmarshal run-agent response: %v", err)
	}

	if runResp["status"] != "running" {
		t.Errorf("expected status 'running', got %v", runResp["status"])
	}
	if runResp["session_id"] == nil || runResp["session_id"] == "" {
		t.Errorf("expected non-empty session_id")
	}
	if runResp["pid"] == nil || runResp["pid"].(float64) <= 0 {
		t.Errorf("expected valid pid > 0, got %v", runResp["pid"])
	}

	// 2. Connect to the WebSocket terminal for this task
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/tasks/" + taskID + "/terminal?token=" + token
	conn, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial /terminal WebSocket failed: %v", err)
	}
	defer conn.Close()

	if wsResp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", wsResp.StatusCode)
	}

	// Read handshake connected message
	_, hsPayload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read websocket handshake failed: %v", err)
	}
	var hsMsg terminal.TerminalMessage
	if err := json.Unmarshal(hsPayload, &hsMsg); err != nil || hsMsg.Type != "connected" {
		t.Errorf("expected connected handshake, got %s", hsMsg.Type)
	}

	// 3. Check history endpoint
	histURL := ts.URL + "/api/v1/tasks/" + taskID + "/run-agent/history"
	histReq, err := http.NewRequest("GET", histURL, nil)
	if err != nil {
		t.Fatalf("create GET /run-agent/history request failed: %v", err)
	}
	histReq.Header.Set("Authorization", "Bearer "+token)
	histResp, err := http.DefaultClient.Do(histReq)
	if err != nil {
		t.Fatalf("GET /run-agent/history failed: %v", err)
	}
	defer histResp.Body.Close()

	if histResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /run-agent/history, got %d", histResp.StatusCode)
	}

	var histData map[string]interface{}
	if err := json.NewDecoder(histResp.Body).Decode(&histData); err != nil {
		t.Fatalf("unmarshal history data: %v", err)
	}
	if histData["count"].(float64) < 1 {
		t.Errorf("expected at least 1 history record, got %v", histData["count"])
	}

	// Clean up session
	_ = srv.TerminalManager().CloseSession(taskID)
}

func TestServer_AgentCLIOnboardingAndBinariesEndpoints(t *testing.T) {
	tempBase := t.TempDir()

	cfg := &config.Config{
		WorkspacesDir: tempBase,
		AppMode:       "studio",
	}

	srv := NewServer(cfg, nil)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// 1. GET /api/v1/agents/binaries
	respBins, err := http.Get(ts.URL + "/api/v1/agents/binaries")
	if err != nil {
		t.Fatalf("GET /agents/binaries failed: %v", err)
	}
	defer respBins.Body.Close()

	if respBins.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /agents/binaries, got %d", respBins.StatusCode)
	}

	var binsData map[string]interface{}
	if err := json.NewDecoder(respBins.Body).Decode(&binsData); err != nil {
		t.Fatalf("unmarshal binaries: %v", err)
	}
	if binsData["count"].(float64) < 1 {
		t.Errorf("expected detected host binaries, got %v", binsData["count"])
	}

	// 2. POST /api/v1/agents/pair
	pairPayload := `{"device_code":"CUAN-TEST-99","member_id":"buchin","agent_id":"worker-flash","provider":"antigravity"}`
	respPair, err := http.Post(ts.URL+"/api/v1/agents/pair", "application/json", strings.NewReader(pairPayload))
	if err != nil {
		t.Fatalf("POST /agents/pair failed: %v", err)
	}
	defer respPair.Body.Close()

	if respPair.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /agents/pair, got %d", respPair.StatusCode)
	}

	var pairData map[string]interface{}
	if err := json.NewDecoder(respPair.Body).Decode(&pairData); err != nil {
		t.Fatalf("unmarshal pair data: %v", err)
	}
	if pairData["status"] != "paired" {
		t.Errorf("expected status 'paired', got %v", pairData["status"])
	}
	sessObj := pairData["session"].(map[string]interface{})
	sessID := sessObj["id"].(string)

	// 3. GET /api/v1/agents/sessions
	respList, err := http.Get(ts.URL + "/api/v1/agents/sessions?member_id=buchin")
	if err != nil {
		t.Fatalf("GET /agents/sessions failed: %v", err)
	}
	defer respList.Body.Close()

	if respList.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /agents/sessions, got %d", respList.StatusCode)
	}

	// 4. DELETE /api/v1/agents/sessions/{id}
	reqDel, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/agents/sessions/"+sessID, nil)
	respDel, err := http.DefaultClient.Do(reqDel)
	if err != nil {
		t.Fatalf("DELETE /agents/sessions failed: %v", err)
	}
	defer respDel.Body.Close()

	if respDel.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for delete session, got %d", respDel.StatusCode)
	}
}

func TestServer_TaskTerminal_RunTaskAgent_BYOAgentHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping BYO agent CLI harness test in short mode")
	}
	repo := cuanDB.NewMemoryAgentRepository()
	studioRepo := cuanDB.NewMemoryProjectStudioRepository()

	byoAgent := &cuanDB.Agent{
		ID:           cuanDB.GenerateUUID(),
		Name:         "@dev",
		Harness:      "agy",
		ConnectionID: "conn_byo_runner_test",
		Enabled:      true,
		Provider:     "agy",
		Status:       cuanDB.AgentStatusActive,
	}
	if err := repo.CreateAgent(context.Background(), byoAgent); err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}

	taskID := cuanDB.GenerateUUID()
	projectID := cuanDB.GenerateUUID()
	err := studioRepo.CreateTask(context.Background(), &cuanDB.ProjectTask{
		ID:          taskID,
		ProjectID:   projectID,
		Title:       "Sprint 23 BYO Runner Task",
		Description: "Implement automated test runner",
		Status:      "todo",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	srv, token := setupTestChatServer(t)
	srv.SetAgentRepository(repo)
	srv.SetProjectStudioRepository(studioRepo)

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	// Trigger run-agent with registered BYO Agent
	runPayload := map[string]interface{}{
		"agent_id": byoAgent.ID,
		"prompt":   "Execute S23.4 BYO Agent Runner",
	}
	bodyBytes, _ := json.Marshal(runPayload)

	req, err := http.NewRequest("POST", ts.URL+"/api/v1/tasks/"+taskID+"/run-agent", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("create POST /run-agent request failed: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /run-agent failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /run-agent, got %d", resp.StatusCode)
	}

	var runResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&runResp); err != nil {
		t.Fatalf("failed to decode run-agent response: %v", err)
	}

	if runResp["status"] != "running" {
		t.Errorf("expected status 'running', got %v", runResp["status"])
	}
	if runResp["agent_name"] != "@dev" {
		t.Errorf("expected agent_name '@dev', got %v", runResp["agent_name"])
	}
	if runResp["agent_id"] != byoAgent.ID {
		t.Errorf("expected agent_id %s, got %v", byoAgent.ID, runResp["agent_id"])
	}

	// Verify task in studioRepo was updated to running with assigned agent
	updatedTask, err := studioRepo.GetTaskByID(context.Background(), taskID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if updatedTask.AssigneeID == nil || *updatedTask.AssigneeID != byoAgent.ID {
		t.Errorf("expected assignee_id %s, got %v", byoAgent.ID, updatedTask.AssigneeID)
	}
	if updatedTask.ExecutionStatus != "running" && updatedTask.ExecutionStatus != "failed" && updatedTask.ExecutionStatus != "completed" {
		t.Errorf("expected valid execution_status, got %s", updatedTask.ExecutionStatus)
	}
}

func TestServer_TaskTerminal_RunTaskAgent_CommandCodeHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	binDir := t.TempDir()
	fakeCmd := filepath.Join(binDir, "commandcode")
	if err := os.WriteFile(fakeCmd, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	repo := cuanDB.NewMemoryAgentRepository()
	studioRepo := cuanDB.NewMemoryProjectStudioRepository()

	ccAgent := &cuanDB.Agent{
		ID:           cuanDB.GenerateUUID(),
		Name:         "@dev2",
		Harness:      "commandcode",
		ConnectionID: "conn_cc_runner_test",
		Enabled:      true,
		Provider:     "commandcode",
		Status:       cuanDB.AgentStatusActive,
	}
	if err := repo.CreateAgent(context.Background(), ccAgent); err != nil {
		t.Fatalf("failed to seed agent: %v", err)
	}

	taskID := cuanDB.GenerateUUID()
	projectID := cuanDB.GenerateUUID()
	if err := studioRepo.CreateTask(context.Background(), &cuanDB.ProjectTask{
		ID:              taskID,
		ProjectID:       projectID,
		Title:           "CommandCode Terminal Task",
		Status:          "todo",
		ExecutionStatus: "idle",
	}); err != nil {
		t.Fatalf("failed to seed task: %v", err)
	}

	srv, token := setupTestChatServer(t)
	srv.SetAgentRepository(repo)
	srv.SetProjectStudioRepository(studioRepo)

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	bodyBytes, _ := json.Marshal(map[string]interface{}{
		"agent_id": ccAgent.ID,
		"prompt":   "echo commandcode ready",
	})
	req, err := http.NewRequest("POST", ts.URL+"/api/v1/tasks/"+taskID+"/run-agent", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("create POST /run-agent request failed: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /run-agent failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for CommandCode agent /run-agent, got %d", resp.StatusCode)
	}

	var runResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&runResp); err != nil {
		t.Fatalf("failed to decode run-agent response: %v", err)
	}

	if runResp["status"] != "running" {
		t.Errorf("expected status 'running', got %v", runResp["status"])
	}
	if runResp["agent_name"] != "@dev2" {
		t.Errorf("expected agent_name '@dev2', got %v", runResp["agent_name"])
	}
}

func TestS25NoImplicitTaskWorker(t *testing.T) {
	srv := NewServer(&config.Config{AppMode: "studio"}, nil)
	for _, payload := range []string{`{}`, `{"agent_id":"worker-flash"}`} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/test/run-agent", strings.NewReader(payload))
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			t.Fatal("unregistered worker was launched")
		}
	}
}

func TestServer_GetTaskRunHistory_LiveSessionAttemptResolution(t *testing.T) {
	srv, token := setupTestChatServer(t)

	// Seed task
	detail, err := srv.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
		Title: "History Test Task",
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attempt, err := srv.taskSvc.CreateAttempt(context.Background(), detail.ID, "owner", task.CreateAttemptRequest{
		RunnerID:  "local_terminal",
		AgentName: "agent_dev",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// Create a dummy session directly in terminalManager
	sess, err := srv.terminalManager.GetOrCreateSession(context.Background(), detail.ID, terminal.ModeInteractive, 80, 24)
	if err != nil {
		t.Fatalf("failed to create terminal session: %v", err)
	}
	defer sess.Close()

	// Query GET /api/v1/tasks/{id}/run-agent/history
	req := httptest.NewRequest("GET", "/api/v1/tasks/"+detail.ID+"/run-agent/history", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()

	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var res struct {
		TaskID      string                 `json:"task_id"`
		LiveSession map[string]interface{} `json:"live_session"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to parse json: %v", err)
	}

	if res.LiveSession == nil {
		t.Fatalf("expected live_session to be populated, got nil")
	}
	if res.LiveSession["session_id"] != sess.ID() {
		t.Errorf("expected session_id %s, got %v", sess.ID(), res.LiveSession["session_id"])
	}
	if res.LiveSession["attempt_id"] != attempt.ID {
		t.Errorf("expected attempt_id %s, got %v", attempt.ID, res.LiveSession["attempt_id"])
	}
}

func TestServer_GetTaskRunHistory_DecoupledRunnerRequiresCurrentRunningAttempt(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	detail, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Decoupled history"})
	if err != nil {
		t.Fatal(err)
	}
	att, err := srv.taskSvc.CreateAttempt(ctx, detail.ID, "owner", task.CreateAttemptRequest{RunnerID: "runner", AgentName: "agent_dev"})
	if err != nil {
		t.Fatal(err)
	}
	proc, err := terminal.SpawnPTY(ctx, terminal.PTYConfig{TaskID: detail.ID, WorkDir: t.TempDir(), Shell: "/bin/sh", Args: []string{"-c", "sleep 8"}})
	if err != nil {
		t.Fatal(err)
	}
	session := terminal.NewSession("runner-sess-"+att.ID, detail.ID, proc, terminal.ModeInteractive)
	defer session.Close()
	bridge, err := terminal.NewSocketBridge(session, terminal.SocketPath(att.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	readLive := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/tasks/"+detail.ID+"/run-agent/history", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("history status %d", rec.Code)
		}
		var result struct {
			Live map[string]any `json:"live_session"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Live
	}
	if readLive() != nil {
		t.Fatal("queued attempt exposed terminal")
	}
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	live := readLive()
	if live == nil || live["attempt_id"] != att.ID || live["session_id"] != "runner-sess-"+att.ID {
		t.Fatal("current runner socket not exposed", live)
	}
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	if readLive() != nil {
		t.Fatal("finished attempt exposed leftover socket")
	}
}

func TestServer_DedicatedTerminal_LiveScopedSocketOverridesCancelledState(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	projID := "proj-live-scoped-" + time.Now().Format("150405.000000")
	if err := srv.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projID,
		Name:      "Live Scoped Project",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:      "Terminal · Live Scoped",
		ProjectID:  projID,
		ProjectIDs: []string{projID},
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := srv.taskSvc.CreateAttempt(ctx, detail.ID, "owner", task.CreateAttemptRequest{
		RunnerID:  "local_terminal",
		AgentName: "agent_cuan",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, att.ID, "recovery", task.UpdateAttemptRequest{
		Status:       task.AttemptStatusInterrupted,
		ErrorMessage: "Execution was interrupted during server restart.",
	}); err != nil {
		t.Fatal(err)
	}
	cancelled := task.TaskStatusCancelled
	if _, err := srv.taskSvc.UpdateTask(ctx, detail.ID, "zombie_reaper", task.UpdateTaskRequest{Status: &cancelled}); err != nil {
		t.Fatal(err)
	}

	proc, err := terminal.SpawnPTY(ctx, terminal.PTYConfig{
		TaskID:  detail.ID,
		WorkDir: t.TempDir(),
		Shell:   "/bin/sh",
		Args:    []string{"-c", "echo SCOPED_ALIVE; sleep 8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionKey := terminal.ProjectSessionKey(projID, detail.ID)
	session := terminal.NewSession(sessionKey, sessionKey, proc, terminal.ModeInteractive)
	defer session.Close()
	bridge, err := terminal.NewSocketBridge(session, terminal.ProjectSocketPath(projID, detail.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	readLive := func() map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/tasks/"+detail.ID+"/run-agent/history", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("history status %d: %s", rec.Code, rec.Body.String())
		}
		var result struct {
			Live map[string]any `json:"live_session"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Live
	}

	live := readLive()
	if live == nil || live["session_id"] != sessionKey {
		t.Fatalf("expected live_session %q for live scoped socket despite cancelled status, got %+v", sessionKey, live)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/tasks/" + detail.ID + "/terminal"
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("expected WS attach to surviving scoped socket, got err=%v status=%d", err, status)
	}
	var seen strings.Builder
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(seen.String(), "SCOPED_ALIVE") {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		_, msg, rErr := conn.ReadMessage()
		if rErr != nil {
			break
		}
		seen.Write(msg)
	}
	_ = conn.Close()
	if !strings.Contains(seen.String(), "SCOPED_ALIVE") {
		t.Fatalf("expected live output from surviving scoped socket, got %q", seen.String())
	}

	_ = bridge.Close()
	_ = session.Close()

	if liveAfter := readLive(); liveAfter != nil {
		t.Fatalf("expected nil live_session after scoped socket closed, got %+v", liveAfter)
	}
	_, goneResp, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err == nil {
		t.Fatal("expected WS dial to fail once scoped socket closed")
	}
	if goneResp == nil || goneResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone for dead cancelled terminal, got %+v", goneResp)
	}
}

func TestServer_TaskTerminal_OnExit_ExitCode137_WithAgentReviewReady(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	taskID := "task-exit137-ready"
	tItem := &task.Task{
		ID:           taskID,
		Title:        "Feature: Terminal Exit 137 Test",
		Instructions: "Verify exit code 137 with AgentReviewReady true succeeds",
		ProjectID:    "default",
		SourceRoomID: "room-exit-137",
		Status:       task.TaskStatusDoing,
		Summary:      "Task completed before SIGKILL",
		CompleteNote: "Targeted tests passed and verified",
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tItem); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attID := "att-exit137-1"
	att := &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "local_terminal",
		Status:        task.AttemptStatusRunning,
		CreatedAt:     time.Now().UTC(),
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	if err := srv.taskSvc.RequireAgentReport(ctx, taskID, attID, "runner"); err != nil {
		t.Fatalf("failed to require agent report: %v", err)
	}
	// Record an agent report marking the attempt review-ready
	if err := srv.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           "act-report-exit137",
		TaskID:       taskID,
		AttemptID:    &attID,
		ActivityType: "agent_report",
		Author:       "runner",
		NewStatus:    "done",
		Message:      "Task finished and ready for review",
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("failed to create report activity: %v", err)
	}

	ready, err := srv.taskSvc.AgentReviewReady(ctx, taskID, attID)
	if err != nil || !ready {
		t.Fatalf("expected AgentReviewReady to be true, got %v, err: %v", ready, err)
	}

	// Simulate the OnExit logic from terminal_handlers.go
	h := &terminal.TaskRunHistory{
		ExitCode:  137,
		Status:    "stopped",
		EndReason: "stopped",
	}
	output := newTaskOutputRecorder(srv.taskSvc, attID)
	state := task.AttemptStatusFailed
	note := output.failureNote()
	isReady, e := srv.taskSvc.AgentReviewReady(ctx, taskID, attID)
	if e == nil && isReady {
		state = task.AttemptStatusSucceeded
		note = ""
	}
	_ = note
	if state != task.AttemptStatusSucceeded {
		t.Fatalf("expected state to be AttemptStatusSucceeded for exit 137 with ready report, got %s", state)
	}

	updatedAttempt, err := srv.taskSvc.FinishReportedAttempt(ctx, attID, h.ExitCode)
	if err != nil {
		t.Fatalf("FinishReportedAttempt failed: %v", err)
	}
	if updatedAttempt.Status != task.AttemptStatusSucceeded {
		t.Errorf("expected attempt status 'succeeded', got '%s'", updatedAttempt.Status)
	}
	if updatedAttempt.ExitCode == nil || *updatedAttempt.ExitCode != 137 {
		t.Errorf("expected exit code 137 preserved, got %v", updatedAttempt.ExitCode)
	}

	if err := srv.taskSvc.ReconcileLocalTask(ctx, taskID, attID); err != nil {
		t.Fatalf("ReconcileLocalTask failed: %v", err)
	}

	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if detail.Status != task.TaskStatusReview {
		t.Errorf("expected task status 'review', got '%s'", detail.Status)
	}
}

func TestServer_TaskTerminal_OnExit_ExitCode137_WithoutAgentReviewReady(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	taskID := "task-exit137-notready"
	tItem := &task.Task{
		ID:           taskID,
		Title:        "Feature: Terminal Exit 137 Failed Test",
		Instructions: "Verify exit code 137 without AgentReviewReady marks attempt failed",
		ProjectID:    "default",
		SourceRoomID: "room-exit-137-fail",
		Status:       task.TaskStatusDoing,
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tItem); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attID := "att-exit137-fail-1"
	att := &task.TaskAttempt{
		ID:            attID,
		TaskID:        taskID,
		AttemptNumber: 1,
		RunnerID:      "local_terminal",
		Status:        task.AttemptStatusRunning,
		CreatedAt:     time.Now().UTC(),
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	if err := srv.taskSvc.RequireAgentReport(ctx, taskID, attID, "runner"); err != nil {
		t.Fatalf("failed to require agent report: %v", err)
	}

	ready, err := srv.taskSvc.AgentReviewReady(ctx, taskID, attID)
	if err != nil || ready {
		t.Fatalf("expected AgentReviewReady to be false, got %v, err: %v", ready, err)
	}

	// Simulate OnExit logic when not ready
	h := &terminal.TaskRunHistory{
		ExitCode:  137,
		Status:    "stopped",
		EndReason: "stopped",
	}
	output := newTaskOutputRecorder(srv.taskSvc, attID)
	output.append([]byte("Process killed by SIGKILL"))
	state := task.AttemptStatusFailed
	note := output.failureNote()
	isReady, e := srv.taskSvc.AgentReviewReady(ctx, taskID, attID)
	if e == nil && isReady {
		state = task.AttemptStatusSucceeded
		note = ""
	}

	updatedAttempt, err := srv.taskSvc.UpdateAttemptStatus(ctx, attID, "runner", task.UpdateAttemptRequest{Status: state, ExitCode: &h.ExitCode, ErrorMessage: note})
	if err != nil {
		t.Fatalf("UpdateAttemptStatus failed: %v", err)
	}
	if updatedAttempt.Status != task.AttemptStatusFailed {
		t.Errorf("expected attempt status 'failed', got '%s'", updatedAttempt.Status)
	}

	if err := srv.taskSvc.ReconcileLocalTask(ctx, taskID, attID); err != nil {
		t.Fatalf("ReconcileLocalTask failed: %v", err)
	}

	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if detail.Status != task.TaskStatusBlocked {
		t.Errorf("expected task status 'blocked', got '%s'", detail.Status)
	}
}

func TestServer_TerminalSessionsStatus_IncludesDetachedAndMetadata(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tempBase := t.TempDir()
	projStore := project.NewMemoryStore()
	projSvc := project.NewService(projStore, nil, "fixture-secret", tempBase)
	srv.projectSvc = projSvc

	proj := &project.Project{
		ID:            "proj-switcher-test",
		Name:          "Website Utama",
		DefaultBranch: "main",
	}
	if err := projSvc.Store().CreateProject(ctx, proj); err != nil {
		t.Fatalf("create project: %v", err)
	}

	// 1. Detached dedicated project terminal (socket-bridged, not in terminalManager.ActiveSessions)
	dedicatedTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:     "Terminal · Website Utama",
		ProjectID: proj.ID,
	})
	if err != nil {
		t.Fatalf("create dedicated task: %v", err)
	}
	doing := task.TaskStatusDoing
	if _, err := srv.taskSvc.UpdateTask(ctx, dedicatedTask.ID, "runner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatalf("update dedicated task status: %v", err)
	}
	dedicatedAtt, err := srv.taskSvc.CreateAttempt(ctx, dedicatedTask.ID, "owner", task.CreateAttemptRequest{
		RunnerID:  "local_terminal",
		AgentName: "agent_cuan",
	})
	if err != nil {
		t.Fatalf("create dedicated attempt: %v", err)
	}
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, dedicatedAtt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatalf("update dedicated attempt: %v", err)
	}
	dedSessionKey := terminal.ProjectSessionKey(proj.ID, dedicatedTask.ID)
	srv.terminalManager.RegisterTaskAlias(dedicatedTask.ID, dedSessionKey)
	dedProc, err := terminal.SpawnPTY(ctx, terminal.PTYConfig{
		TaskID:  dedSessionKey,
		WorkDir: tempBase,
		Shell:   "/bin/sh",
		Args:    []string{"-c", "sleep 8"},
	})
	if err != nil {
		t.Fatalf("spawn dedicated pty: %v", err)
	}
	dedSess := terminal.NewSession("proj-sess-"+dedicatedTask.ID, dedSessionKey, dedProc, terminal.ModeInteractive)
	defer dedSess.Close()
	dedBridge, err := terminal.NewSocketBridge(dedSess, terminal.ProjectSocketPath(proj.ID, dedicatedTask.ID))
	if err != nil {
		t.Fatalf("dedicated socket bridge: %v", err)
	}
	defer dedBridge.Close()

	// 2. Running detached task attempt (socket-bridged) linked to an Inbox room
	room := &cuanDB.ProjectRoom{
		ID:        cuanDB.GenerateUUID(),
		ProjectID: proj.ID,
		Title:     "Checkout Support",
		Topic:     "agent-topic:support",
	}
	if err := srv.projectStudioRepo.CreateRoom(ctx, room); err != nil {
		t.Fatalf("create room: %v", err)
	}
	runningTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:        "Perbaiki halaman checkout",
		ProjectID:    proj.ID,
		SourceRoomID: room.ID,
	})
	if err != nil {
		t.Fatalf("create running task: %v", err)
	}
	if _, err := srv.taskSvc.UpdateTask(ctx, runningTask.ID, "runner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatalf("update running task status: %v", err)
	}
	runningAtt, err := srv.taskSvc.CreateAttempt(ctx, runningTask.ID, "runner", task.CreateAttemptRequest{
		RunnerID:  "runner-1",
		AgentName: "@cuan",
	})
	if err != nil {
		t.Fatalf("create running attempt: %v", err)
	}
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, runningAtt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatalf("update running attempt: %v", err)
	}
	runProc, err := terminal.SpawnPTY(ctx, terminal.PTYConfig{
		TaskID:  runningTask.ID,
		WorkDir: tempBase,
		Shell:   "/bin/sh",
		Args:    []string{"-c", "sleep 8"},
	})
	if err != nil {
		t.Fatalf("spawn running pty: %v", err)
	}
	runSess := terminal.NewSession("runner-sess-"+runningAtt.ID, runningTask.ID, runProc, terminal.ModeInteractive)
	defer runSess.Close()
	runBridge, err := terminal.NewSocketBridge(runSess, terminal.SocketPath(runningAtt.ID))
	if err != nil {
		t.Fatalf("running socket bridge: %v", err)
	}
	defer runBridge.Close()

	// 3. Queued task and canceled task must NOT appear in active terminal sessions
	queuedTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:     "Antrean berikutnya",
		ProjectID: proj.ID,
	})
	if err != nil {
		t.Fatalf("create queued task: %v", err)
	}
	if _, err := srv.taskSvc.CreateAttempt(ctx, queuedTask.ID, "runner", task.CreateAttemptRequest{RunnerID: "runner-1", AgentName: "@cuan"}); err != nil {
		t.Fatalf("create queued attempt: %v", err)
	}

	canceledTask, err := srv.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:     "Terminal · Dibatalkan",
		ProjectID: proj.ID,
	})
	if err != nil {
		t.Fatalf("create canceled task: %v", err)
	}
	cancelled := task.TaskStatusCancelled
	if _, err := srv.taskSvc.UpdateTask(ctx, canceledTask.ID, "owner", task.UpdateTaskRequest{Status: &cancelled}); err != nil {
		t.Fatalf("cancel task: %v", err)
	}

	// 4. The brain serving both sessions: bound to agent_cuan (dedicated
	// terminal's attempt agent) and labelled "@cuan" (running task's attempt
	// agent), so harness/model resolution must find it either way.
	owner, err := srv.authSvc.ValidateToken(ctx, token)
	if err != nil || owner == nil {
		t.Fatalf("validate test owner: %v", err)
	}
	brain, err := agent.SaveCodexSubscription(owner.ID, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-access","refresh_token":"fixture-refresh"}}`))
	if err != nil {
		t.Fatalf("save fixture brain: %v", err)
	}
	if _, err := agent.UpdateProviderAccountSettings(owner.ID, brain.ID, "@cuan", "gpt-6.2-sol"); err != nil {
		t.Fatalf("set fixture brain model: %v", err)
	}
	if err := agent.BindProviderAccount(owner.ID, brain.ID, "agent_cuan", "conn_profile_sessions_test"); err != nil {
		t.Fatalf("bind fixture brain: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/terminal/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Count    int `json:"count"`
		Sessions []struct {
			ID           string `json:"id"`
			TaskID       string `json:"task_id"`
			AttemptID    string `json:"attempt_id"`
			SessionKey   string `json:"session_key"`
			Title        string `json:"title"`
			ProjectID    string `json:"project_id"`
			ProjectName  string `json:"project_name"`
			SourceRoomID string `json:"source_room_id"`
			RoomName     string `json:"room_name"`
			AgentName    string `json:"agent_name"`
			Harness      string `json:"harness"`
			ModelID      string `json:"model_id"`
			ModelLabel   string `json:"model_label"`
			BrainLabel   string `json:"brain_label"`
			Status       string `json:"status"`
			IsDedicated  bool   `json:"is_dedicated"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.Count != 2 || len(resp.Sessions) != 2 {
		t.Fatalf("expected exactly 2 active terminal sessions, got count=%d sessions=%+v", resp.Count, resp.Sessions)
	}

	byTask := map[string]int{}
	for i, s := range resp.Sessions {
		byTask[s.TaskID] = i
	}

	dedIdx, ok := byTask[dedicatedTask.ID]
	if !ok {
		t.Fatalf("expected dedicated task %s in sessions, got %+v", dedicatedTask.ID, resp.Sessions)
	}
	ded := resp.Sessions[dedIdx]
	if ded.Title != "Terminal · Website Utama" || !ded.IsDedicated || ded.ProjectName != "Website Utama" || ded.AttemptID != dedicatedAtt.ID || ded.Status != "running" {
		t.Fatalf("unexpected dedicated session metadata: %+v", ded)
	}

	runIdx, ok := byTask[runningTask.ID]
	if !ok {
		t.Fatalf("expected running task %s in sessions, got %+v", runningTask.ID, resp.Sessions)
	}
	run := resp.Sessions[runIdx]
	if run.Title != "Perbaiki halaman checkout" || run.IsDedicated || run.ProjectName != "Website Utama" || run.SourceRoomID != room.ID || run.RoomName != "Checkout Support" || run.AttemptID != runningAtt.ID || run.Status != "running" {
		t.Fatalf("unexpected running session metadata: %+v", run)
	}

	// Both sessions resolve the same serving brain's harness + model so the
	// switcher can tell same-project terminals apart at a glance.
	if ded.Harness != "Codex" || ded.ModelID != "gpt-6.2-sol" || ded.ModelLabel != "GPT 6.2 Sol" || ded.BrainLabel != "@cuan" {
		t.Fatalf("dedicated session brain metadata = harness:%q model:%q/%q brain:%q, want Codex gpt-6.2-sol/GPT 6.2 Sol @cuan", ded.Harness, ded.ModelID, ded.ModelLabel, ded.BrainLabel)
	}
	if run.Harness != "Codex" || run.ModelID != "gpt-6.2-sol" || run.ModelLabel != "GPT 6.2 Sol" || run.BrainLabel != "@cuan" {
		t.Fatalf("running session brain metadata = harness:%q model:%q/%q brain:%q, want Codex gpt-6.2-sol/GPT 6.2 Sol @cuan", run.Harness, run.ModelID, run.ModelLabel, run.BrainLabel)
	}
}
