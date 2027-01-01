package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/server/inboxruntime"
	"github.com/buchin/cuan/internal/task"
)

func newFakeRemoteMCPServer(t *testing.T, called *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JSONRPC string `json:"jsonrpc"`
			ID      any    `json:"id"`
			Method  string `json:"method"`
			Params  struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo":      map[string]any{"name": "tebar-fake", "version": "1.0.0"},
				},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "tebar_list_accounts",
							"description": "List connected Tebar social accounts",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
					},
				},
			})
		case "tools/call":
			*called++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": `{"accounts":["@cuan"]}`}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		}
	}))
}

func runStdioMCPJSONRPC(fn func(io.Reader, io.Writer, io.Writer) int, method string, params any) (map[string]any, error) {
	reqBytes, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	in := bytes.NewBuffer(append(reqBytes, '\n'))
	var out, errBuf bytes.Buffer
	fn(in, &out, &errBuf)
	var resp map[string]any
	err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp)
	return resp, err
}

func TestRemoteMCPPermissionsPersistenceChatTaskAndTerminal(t *testing.T) {
	isolateTestHome(t)

	var called int
	remoteMCP := newFakeRemoteMCPServer(t, &called)
	defer remoteMCP.Close()

	remoteRepo := db.NewMemoryRemoteMCPConnectorRepository()
	permRepo := db.NewMemoryAgentSkillPermissionRepository()
	authSvc := auth.NewService(auth.NewMemoryStore())
	setupResp, err := authSvc.Setup(context.Background(), "owner@example.com", "TestPassw0rd!123")
	if err != nil {
		t.Fatalf("authSvc.Setup failed: %v", err)
	}
	ownerID := setupResp.Owner.ID
	ownerToken := setupResp.Token

	newTestSrv := func() *Server {
		s := NewServer(&config.Config{
			Environment: "testing",
			AppMode:     "studio",
			AuthSecret:  "test-secret-key-at-least-32-chars!!",
		}, nil, authSvc)
		s.remoteMCPRepo = remoteRepo
		s.agentSkillPermRepo = permRepo
		s.MCPRegistry().SetAllowPrivateRemoteMCP(true)
		return s
	}

	s := newTestSrv()
	ts := httptest.NewServer(s.Router())
	defer ts.Close()
	s.taskAgentURL = ts.URL

	// Connect Tebar via registry/API flow + persist
	cfg := mcp.ServerConfig{
		ID:                  "tebar-http",
		Name:                "Tebar",
		BaseURL:             remoteMCP.URL,
		Transport:           mcp.TransportHTTP,
		Enabled:             true,
		AllowPrivateNetwork: true,
	}
	app, _, err := s.MCPRegistry().RegisterRemoteMCP(context.Background(), cfg)
	if err != nil {
		t.Fatalf("RegisterRemoteMCP failed: %v", err)
	}
	if err := s.persistRemoteMCP(context.Background(), cfg, app); err != nil {
		t.Fatalf("persistRemoteMCP failed: %v", err)
	}

	// Disable skill_tebar-http for agent_cc via HTTP PUT /api/v1/agents/agent_cc/skills
	putBody := `{"skills":[{"skill_id":"skill_tebar-http","enabled":false}]}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/agents/agent_cc/skills", strings.NewReader(putBody))
	putReq.Header.Set("Authorization", "Bearer "+ownerToken)
	putReq.Header.Set("Content-Type", "application/json")
	putW := httptest.NewRecorder()
	s.Router().ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT agent skills failed: %d %s", putW.Code, putW.Body.String())
	}

	// Simulate server restart with new Server sharing DB repos
	s2 := newTestSrv()
	s2.MCPRegistry().SetAllowPrivateRemoteMCP(true)
	s2.RestoreRemoteMCPConnectors(context.Background())

	ts2 := httptest.NewServer(s2.Router())
	defer ts2.Close()
	s2.taskAgentURL = ts2.URL

	// Verify agent_cc stays disabled after restart while agent_cuan & agent_dev stay allowed
	if allowed, known := s2.MCPRegistry().IsRemoteMCPToolAllowedForAgent("agent_cc", "tebar_list_accounts"); !known || allowed {
		t.Fatalf("expected agent_cc disabled after restart, got allowed=%v known=%v", allowed, known)
	}
	if allowed, known := s2.MCPRegistry().IsRemoteMCPToolAllowedForAgent("agent_cuan", "tebar_list_accounts"); !known || !allowed {
		t.Fatalf("expected agent_cuan allowed after restart, got allowed=%v known=%v", allowed, known)
	}
	if allowed, known := s2.MCPRegistry().IsRemoteMCPToolAllowedForAgent("agent_dev", "tebar_list_accounts"); !known || !allowed {
		t.Fatalf("expected agent_dev allowed after restart, got allowed=%v known=%v", allowed, known)
	}

	// 1. Verify CHAT (RunInboxChatMCP) enforces per-agent permissions
	writeChatSess := func(agentID string) string {
		p := filepath.Join(t.TempDir(), "chat-sess.json")
		raw, _ := json.Marshal(diagnostics.InboxChatSession{
			OwnerID:    ownerID,
			AgentID:    agentID,
			RoomID:     "room_1",
			RequestID:  "req_1",
			APIURL:     ts2.URL,
			AuthToken:  ownerToken,
			ObservedAt: time.Now().UTC(),
		})
		_ = os.WriteFile(p, raw, 0600)
		return p
	}

	// Allowed agent in chat sees & invokes tebar_list_accounts
	cuanSessPath := writeChatSess("agent_cuan")
	chatListResp, err := runStdioMCPJSONRPC(func(in io.Reader, out io.Writer, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(cuanSessPath, in, out, errOut)
	}, "tools/list", map[string]any{})
	if err != nil {
		t.Fatalf("chat tools/list failed: %v", err)
	}
	if !strings.Contains(mustMarshalTestJSON(chatListResp), "tebar_list_accounts") {
		t.Fatalf("expected allowed chat agent to discover tebar_list_accounts: %v", chatListResp)
	}
	chatCallResp, err := runStdioMCPJSONRPC(func(in io.Reader, out io.Writer, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(cuanSessPath, in, out, errOut)
	}, "tools/call", map[string]any{"name": "tebar_list_accounts", "arguments": map[string]any{}})
	if err != nil || strings.Contains(mustMarshalTestJSON(chatCallResp), `"isError":true`) {
		t.Fatalf("expected allowed chat agent call to succeed: err=%v resp=%v", err, chatCallResp)
	}
	if called != 1 {
		t.Fatalf("expected 1 remote MCP call, got %d", called)
	}

	// Denied agent (agent_cc) in chat hides tebar_list_accounts and rejects call
	ccSessPath := writeChatSess("agent_cc")
	deniedChatList, err := runStdioMCPJSONRPC(func(in io.Reader, out io.Writer, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(ccSessPath, in, out, errOut)
	}, "tools/list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mustMarshalTestJSON(deniedChatList), "tebar_list_accounts") {
		t.Fatalf("denied chat agent must NOT see tebar_list_accounts: %v", deniedChatList)
	}
	deniedChatCall, err := runStdioMCPJSONRPC(func(in io.Reader, out io.Writer, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(ccSessPath, in, out, errOut)
	}, "tools/call", map[string]any{"name": "tebar_list_accounts", "arguments": map[string]any{}})
	if err != nil || !strings.Contains(mustMarshalTestJSON(deniedChatCall), "403") {
		t.Fatalf("expected 403 error when denied chat agent calls tebar_list_accounts, got err=%v resp=%v", err, deniedChatCall)
	}

	// Verify inboxRuntimeStream allows permitted remote tools and blocks unpermitted ones
	allowedMap := map[string]bool{"tebar_list_accounts": true}
	rtAllowed := &inboxRuntimeStream{AllowedTools: allowedMap}
	if !rtAllowed.AllowTool("cuan-inspect/tebar_list_accounts") || !rtAllowed.AllowTool("mcp__cuan-inspect__tebar_list_accounts") {
		t.Fatal("expected inboxRuntimeStream to allow permitted remote MCP tool")
	}
	if rtAllowed.AllowTool("cuan-inspect/unauthorized_tool") {
		t.Fatal("expected inboxRuntimeStream to fail closed on unpermitted tool")
	}

	// 2. Verify TASK SESSION capability endpoints + RunMCP enforce grant AgentID permissions
	testTask := func(agentID string) (string, func()) {
		tObj, tErr := s2.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
			Title:         "MCP task for " + agentID,
			AssignedAgent: agentID,
		})
		if tErr != nil {
			t.Fatal(tErr)
		}
		att, aErr := s2.taskSvc.CreateAttempt(context.Background(), tObj.ID, "runner", task.CreateAttemptRequest{
			RunnerID:  "runner-01",
			AgentName: agentID,
		})
		if aErr != nil {
			t.Fatal(aErr)
		}
		doing := task.TaskStatusDoing
		_, _ = s2.taskSvc.UpdateTask(context.Background(), tObj.ID, "owner", task.UpdateTaskRequest{Status: &doing})
		_, _ = s2.taskSvc.UpdateAttemptStatus(context.Background(), att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
		envList, _, _, cleanup, iErr := s2.issueTaskAgent(context.WithValue(context.Background(), taskAgentWorkspaceKey{}, t.TempDir()), tObj.ID, att.ID, agentID)
		if iErr != nil {
			t.Fatal(iErr)
		}
		for _, kv := range envList {
			if strings.HasPrefix(kv, "CUAN_TASK_CAPABILITY_FILE=") {
				return strings.TrimPrefix(kv, "CUAN_TASK_CAPABILITY_FILE="), cleanup
			}
		}
		t.Fatal("missing CUAN_TASK_CAPABILITY_FILE in task agent env")
		return "", cleanup
	}

	// Task for agent_dev (allowed)
	devCapFile, devCleanup := testTask("agent_dev")
	defer devCleanup()
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", devCapFile)
	taskListResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/list", map[string]any{})
	if err != nil || !strings.Contains(mustMarshalTestJSON(taskListResp), "tebar_list_accounts") {
		t.Fatalf("expected task session for agent_dev to discover tebar_list_accounts: err=%v resp=%v", err, taskListResp)
	}
	taskCallResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{"name": "tebar_list_accounts", "arguments": map[string]any{}})
	if err != nil || strings.Contains(mustMarshalTestJSON(taskCallResp), `"isError":true`) {
		t.Fatalf("expected task session for agent_dev to execute tebar_list_accounts: err=%v resp=%v", err, taskCallResp)
	}
	if called != 2 {
		t.Fatalf("expected 2 total remote MCP calls, got %d", called)
	}

	// Task for agent_cc (denied)
	ccCapFile, ccCleanup := testTask("agent_cc")
	defer ccCleanup()
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", ccCapFile)
	ccTaskList, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/list", map[string]any{})
	if err != nil || strings.Contains(mustMarshalTestJSON(ccTaskList), "tebar_list_accounts") {
		t.Fatalf("denied task session for agent_cc must NOT see tebar_list_accounts: err=%v resp=%v", err, ccTaskList)
	}
	ccTaskCall, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{"name": "tebar_list_accounts", "arguments": map[string]any{}})
	if err != nil || !strings.Contains(mustMarshalTestJSON(ccTaskCall), "403") {
		t.Fatalf("denied task session for agent_cc must reject tebar_list_accounts with 403: err=%v resp=%v", err, ccTaskCall)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	// 3. Verify TERMINAL (projectTerminalMCPEnv) sets URL, auth, agent identity, and writes MCP config
	termHome := t.TempDir()
	ccBrain := &agent.ProviderAccount{ID: "acct_cc", Provider: "commandcode"}
	termEnv := s2.projectTerminalMCPEnv(context.Background(), ownerID, termHome, ccBrain, "")
	joinedTermEnv := strings.Join(termEnv, "\n")
	for _, want := range []string{"CUAN_API_URL=" + ts2.URL, "CUAN_AGENT_ID=agent_cc", "CUAN_AUTH_TOKEN="} {
		if !strings.Contains(joinedTermEnv, want) {
			t.Fatalf("terminal env missing %q:\n%s", want, joinedTermEnv)
		}
	}
	ccMCPBytes, err := os.ReadFile(filepath.Join(termHome, ".commandcode", "mcp.json"))
	if err != nil || !strings.Contains(string(ccMCPBytes), "agent_cc") {
		t.Fatalf("expected commandcode terminal mcp.json with CUAN_AGENT_ID=agent_cc: err=%v raw=%s", err, ccMCPBytes)
	}
}

func mustMarshalTestJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestTebarGenericToolNames_EndToEndChatExposureContextAndExecution(t *testing.T) {
	var calledTools []string
	remoteMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JSONRPC string `json:"jsonrpc"`
			ID      any    `json:"id"`
			Method  string `json:"method"`
			Params  struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo":      map[string]any{"name": "tebar", "version": "1.0.0"},
				},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "list_accounts", "description": "List connected social accounts", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
						{"name": "create_post", "description": "Publish a post to connected accounts", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}},
						{"name": "list_conversations", "description": "List social inbox conversations", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
					},
				},
			})
		case "tools/call":
			calledTools = append(calledTools, req.Params.Name)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": `{"executed":"` + req.Params.Name + `"}`}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		}
	}))
	defer remoteMCP.Close()

	remoteRepo := db.NewMemoryRemoteMCPConnectorRepository()
	permRepo := db.NewMemoryAgentSkillPermissionRepository()
	authSvc := auth.NewService(auth.NewMemoryStore())
	setupResp, err := authSvc.Setup(context.Background(), "owner@example.com", "TestPassw0rd!123")
	if err != nil {
		t.Fatalf("authSvc.Setup failed: %v", err)
	}
	ownerID := setupResp.Owner.ID
	ownerToken := setupResp.Token

	s := NewServer(&config.Config{
		Environment: "testing",
		AppMode:     "studio",
		AuthSecret:  "test-secret-key-at-least-32-chars!!",
	}, nil, authSvc)
	s.remoteMCPRepo = remoteRepo
	s.agentSkillPermRepo = permRepo
	s.MCPRegistry().SetAllowPrivateRemoteMCP(true)

	ts := httptest.NewServer(s.Router())
	defer ts.Close()
	s.cfg.RunnerServerURL = ts.URL

	cfg := mcp.ServerConfig{
		ID:                  "tebar-http",
		Name:                "Tebar",
		BaseURL:             remoteMCP.URL,
		Transport:           mcp.TransportHTTP,
		Enabled:             true,
		AllowPrivateNetwork: true,
	}
	app, _, err := s.MCPRegistry().RegisterRemoteMCP(context.Background(), cfg)
	if err != nil {
		t.Fatalf("RegisterRemoteMCP failed: %v", err)
	}
	if err := s.persistRemoteMCP(context.Background(), cfg, app); err != nil {
		t.Fatalf("persistRemoteMCP failed: %v", err)
	}

	// Disable skill_tebar-http for agent_cc while keeping agent_cuan enabled.
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/agents/agent_cc/skills", strings.NewReader(`{"skills":[{"skill_id":"skill_tebar-http","enabled":false}]}`))
	putReq.Header.Set("Authorization", "Bearer "+ownerToken)
	putReq.Header.Set("Content-Type", "application/json")
	putW := httptest.NewRecorder()
	s.Router().ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT skills failed: %d %s", putW.Code, putW.Body.String())
	}

	// 1. Prompt context surfaces exact cuan-inspect tool names for agent_cuan and hides them for disabled agent_cc.
	ctxCuan := s.inboxRemoteMCPContext(context.Background(), db.InboxRequest{RoomID: "room-tebar", OwnerID: ownerID, AgentID: "agent_cuan"})
	for _, want := range []string{"tebar-http", "skill_tebar-http", "enabled_for_current_agent", "cuan-inspect tools:", "tebar__create_post (create_post)", "tebar__list_accounts (list_accounts)", "tebar__list_conversations (list_conversations)"} {
		if !strings.Contains(ctxCuan, want) {
			t.Fatalf("expected inboxRemoteMCPContext(agent_cuan) to contain %q, got:\n%s", want, ctxCuan)
		}
	}
	ctxCC := s.inboxRemoteMCPContext(context.Background(), db.InboxRequest{RoomID: "room-tebar", OwnerID: ownerID, AgentID: "agent_cc"})
	if !strings.Contains(ctxCC, "disabled_for_current_agent") || strings.Contains(ctxCC, "cuan-inspect tools:") {
		t.Fatalf("expected disabled_for_current_agent without exposed tools for agent_cc, got:\n%s", ctxCC)
	}

	// 2. prepareInboxChatSession attaches RemoteConnectors for agent_cuan, and RunInboxChatMCP exposes + executes tebar__* tools.
	chatCtx := context.WithValue(context.Background(), tasteMemberKey{}, ownerID)
	chatCtx = context.WithValue(chatCtx, inboxRequestTraceKey{}, inboxRequestTrace{
		RoomID:    "room-tebar",
		RequestID: "req-tebar",
		AgentID:   "agent_cuan",
	})
	sessPath, sessCleanup, err := s.prepareInboxChatSession(chatCtx, t.TempDir(), "")
	if err != nil || sessPath == "" {
		t.Fatalf("prepareInboxChatSession failed: path=%q err=%v", sessPath, err)
	}
	defer sessCleanup()

	initResp, err := runStdioMCPJSONRPC(func(in io.Reader, out, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(sessPath, in, out, errOut)
	}, "initialize", map[string]any{})
	if err != nil || !strings.Contains(mustMarshalTestJSON(initResp), "tebar__create_post") {
		t.Fatalf("expected initialize instructions to include tebar__create_post, got: err=%v resp=%v", err, initResp)
	}

	listResp, err := runStdioMCPJSONRPC(func(in io.Reader, out, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(sessPath, in, out, errOut)
	}, "tools/list", map[string]any{})
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	listJSON := mustMarshalTestJSON(listResp)
	for _, want := range []string{"tebar__create_post", "tebar__list_accounts", "tebar__list_conversations", "list_inbox_conversations", "[Tebar (tebar-http)"} {
		if !strings.Contains(listJSON, want) {
			t.Fatalf("expected %q in chat tools/list, got: %s", want, listJSON)
		}
	}

	// Execute via exposed connector-prefixed name and backward-compatible raw name.
	callQualified, err := runStdioMCPJSONRPC(func(in io.Reader, out, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(sessPath, in, out, errOut)
	}, "tools/call", map[string]any{"name": "tebar__create_post", "arguments": map[string]any{"text": "Hello Tebar"}})
	if err != nil || !strings.Contains(mustMarshalTestJSON(callQualified), `\"executed\":\"create_post\"`) {
		t.Fatalf("expected tebar__create_post to invoke remote create_post, got: err=%v resp=%v", err, callQualified)
	}

	callRaw, err := runStdioMCPJSONRPC(func(in io.Reader, out, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(sessPath, in, out, errOut)
	}, "tools/call", map[string]any{"name": "list_accounts", "arguments": map[string]any{}})
	if err != nil || !strings.Contains(mustMarshalTestJSON(callRaw), `\"executed\":\"list_accounts\"`) {
		t.Fatalf("expected raw list_accounts to invoke remote list_accounts, got: err=%v resp=%v", err, callRaw)
	}
	if len(calledTools) != 2 || calledTools[0] != "create_post" || calledTools[1] != "list_accounts" {
		t.Fatalf("unexpected remote MCP tool invocations: %+v", calledTools)
	}

	// 3. Disabled agent_cc is denied both tebar__create_post and create_post with 403.
	ccChatCtx := context.WithValue(context.Background(), tasteMemberKey{}, ownerID)
	ccChatCtx = context.WithValue(ccChatCtx, inboxRequestTraceKey{}, inboxRequestTrace{
		RoomID:    "room-tebar",
		RequestID: "req-tebar-cc",
		AgentID:   "agent_cc",
	})
	ccSessPath, ccCleanup, err := s.prepareInboxChatSession(ccChatCtx, t.TempDir(), "")
	if err != nil || ccSessPath == "" {
		t.Fatalf("prepareInboxChatSession(agent_cc) failed: %v", err)
	}
	defer ccCleanup()

	ccListResp, err := runStdioMCPJSONRPC(func(in io.Reader, out, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(ccSessPath, in, out, errOut)
	}, "tools/list", map[string]any{})
	if err != nil || strings.Contains(mustMarshalTestJSON(ccListResp), "tebar__create_post") {
		t.Fatalf("disabled agent_cc must not see tebar__create_post: err=%v resp=%v", err, ccListResp)
	}
	ccCallResp, err := runStdioMCPJSONRPC(func(in io.Reader, out, errOut io.Writer) int {
		return diagnostics.RunInboxChatMCP(ccSessPath, in, out, errOut)
	}, "tools/call", map[string]any{"name": "tebar__create_post", "arguments": map[string]any{}})
	if err != nil || !strings.Contains(mustMarshalTestJSON(ccCallResp), "403") {
		t.Fatalf("disabled agent_cc must receive 403 on tebar__create_post: err=%v resp=%v", err, ccCallResp)
	}

	// 4. Runtime stream allowlist and inspection classification handle namespaced remote tools.
	allowedMap := map[string]bool{}
	for _, rt := range s.MCPRegistry().ListRemoteMCPToolsForAgent("agent_cuan") {
		allowedMap[rt.Name] = true
		if rt.RemoteName != "" {
			allowedMap[rt.RemoteName] = true
		}
	}
	rtStream := &inboxRuntimeStream{AllowedTools: allowedMap}
	if !rtStream.AllowTool("cuan-inspect/tebar__create_post") || !rtStream.AllowTool("mcp__cuan-inspect__tebar__list_accounts") || !rtStream.AllowTool("cuan-inspect/create_post") {
		t.Fatal("expected inboxRuntimeStream to allow namespaced and raw permitted remote tools")
	}
	if !inboxruntime.IsInspectionTool("cuan-inspect/tebar__list_accounts") || !inboxruntime.IsInspectionTool("mcp__cuan-inspect__tebar__list_conversations") {
		t.Fatal("expected read-only prefixed remote tools to classify as inspection tools")
	}
	if inboxruntime.IsInspectionTool("cuan-inspect/tebar__create_post") {
		t.Fatal("expected mutating prefixed remote tool tebar__create_post not to classify as inspection tool")
	}
	if !inboxruntime.IsInspectionTool("cuan-inspect/read_inbox_attachment") {
		t.Fatal("expected scoped Inbox attachment reading to classify as inspection")
	}
}
