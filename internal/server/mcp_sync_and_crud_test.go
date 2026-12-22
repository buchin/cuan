package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/task"
)

func newStatefulFakeRemoteMCPServer(t *testing.T, toolsPtr *[]map[string]any, failCall *bool, beforeList ...func()) *httptest.Server {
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
					"serverInfo":      map[string]any{"name": "tebar-stateful", "version": "1.0.0"},
				},
			})
		case "tools/list":
			for _, hook := range beforeList {
				hook()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"tools": *toolsPtr},
			})
		case "tools/call":
			if failCall != nil && *failCall {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "remote tool rejected"}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": `{"ok":true,"tool":"` + req.Params.Name + `"}`}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		}
	}))
}

func TestRemoteMCPSyncRecordsRestoredScopeAfterCallerCancels(t *testing.T) {
	tools := []map[string]any{{"name": "check_access", "inputSchema": map[string]any{"type": "object"}}}
	started, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	remote := newStatefulFakeRemoteMCPServer(t, &tools, nil, func() {
		once.Do(func() {
			close(started)
			<-release
		})
	})
	defer remote.Close()
	defer unblock()

	s, _ := setupTestDeployServer(t)
	s.mcpRegistry = mcp.NewRegistry()
	s.remoteMCPRepo = db.NewMemoryRemoteMCPConnectorRepository()
	s.MCPRegistry().SetAllowPrivateRemoteMCP(true)
	conn := &db.RemoteMCPConnector{ID: "mcp_fixture", ProjectID: "project-a", Name: "Fixture", BaseURL: remote.URL, Transport: "http", Enabled: true}
	if err := s.remoteMCPRepo.UpsertRemoteMCPConnector(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		s.syncMCPRegistryState(ctx)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("discovery did not start")
	}
	cancel()
	conn.ProjectID = "project-b"
	if err := s.remoteMCPRepo.UpsertRemoteMCPConnector(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case <-finished:
	case <-time.After(6 * time.Second):
		t.Fatal("shared discovery did not finish")
	}
	synced := s.syncedRemoteMCP[conn.ID]
	if synced.ProjectID != "project-a" || synced.LastStatus != "connected" {
		t.Fatalf("expected the completed restoration to record its own scope and connection status, got %q %q", synced.ProjectID, synced.LastStatus)
	}

	s.syncMCPRegistryState(context.Background())
	if oldTools := s.MCPRegistry().ListRemoteMCPToolsForAgentInProject("agent_cuan", "project-a"); len(oldTools) != 0 {
		t.Fatal("old project still exposes tools after the saved scope changed")
	}
	if newTools := s.MCPRegistry().ListRemoteMCPToolsForAgentInProject("agent_cuan", "project-b"); len(newTools) != 1 {
		t.Fatalf("new project should expose the reloaded tool, got %d", len(newTools))
	}
}

func TestCrossProcessMCPSync_ChatSettingsTaskAndTerminal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tools := []map[string]any{
		{
			"name":        "tebar_list_accounts",
			"title":       "List social accounts",
			"description": "List Tebar accounts",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"outputSchema": map[string]any{"type": "object", "properties": map[string]any{
				"accounts": map[string]any{"type": "array"},
			}},
			"annotations": map[string]any{"readOnlyHint": true},
		},
	}
	var failCall bool
	remoteMCP := newStatefulFakeRemoteMCPServer(t, &tools, &failCall)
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

	newSrv := func(role string) *Server {
		s := NewServer(&config.Config{
			Environment:        "testing",
			AppMode:            "studio",
			AuthSecret:         "test-secret-key-at-least-32-chars!!",
			InboxExecutionRole: role,
		}, nil, authSvc)
		s.remoteMCPRepo = remoteRepo
		s.agentSkillPermRepo = permRepo
		s.MCPRegistry().SetAllowPrivateRemoteMCP(true)
		return s
	}

	// Simulate split-process deployment: HTTP server (--external-chat-worker) and Chat worker (--chat-worker)
	httpSrv := newSrv("external")
	chatWorker := newSrv("worker")
	ts := httptest.NewServer(httpSrv.Router())
	defer ts.Close()
	httpSrv.taskAgentURL = ts.URL

	// 1. Connect MCP via CHAT worker (`applyInboxSkill` connect_mcp)
	q := db.InboxRequest{RoomID: "room-sync", OwnerID: ownerID, AgentID: "agent_cuan", MessageID: "msg-sync-1"}
	connectMsg := "Hubungkan Tebar.\n```cuan-skill\n{\"action\":\"connect_mcp\",\"name\":\"Tebar\",\"description\":\"Tebar Social MCP\",\"url\":\"" + remoteMCP.URL + "\",\"transport\":\"http\"}\n```"
	connectReply := chatWorker.applyInboxSkill(context.Background(), q, connectMsg)
	if !strings.Contains(connectReply, "Konektor MCP Terhubung") {
		t.Fatalf("expected chat connect_mcp success, got: %s", connectReply)
	}

	// HTTP server must immediately see it in /api/v1/apps & /api/v1/mcp/remote-tools (for Chat/Terminal)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/remote-tools?agent_id=agent_cuan", nil)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	w := httptest.NewRecorder()
	httpSrv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "tebar_list_accounts") {
		t.Fatalf("expected HTTP server to sync chat-added MCP tools, got %d: %s", w.Code, w.Body.String())
	}
	var discovery mcp.RemoteMCPToolDiscovery
	if err := json.Unmarshal(w.Body.Bytes(), &discovery); err != nil {
		t.Fatal(err)
	}
	if len(discovery.Tools) != 1 || discovery.Tools[0].Title != "List social accounts" ||
		discovery.Tools[0].OutputSchema["type"] != "object" || discovery.Tools[0].Annotations["readOnlyHint"] != true {
		t.Fatalf("connector metadata did not survive project discovery: %+v", discovery.Tools)
	}

	// 2. Edit MCP via CHAT (`edit_mcp`) when remote server adds a second tool, preserving description
	tools = append(tools, map[string]any{
		"name":        "tebar_create_post",
		"description": "Create Tebar post",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	})
	editMsg := "Update Tebar.\n```cuan-skill\n{\"action\":\"edit_mcp\",\"app_id\":\"mcp_tebar\",\"name\":\"Tebar Prod\"}\n```"
	editReply := chatWorker.applyInboxSkill(context.Background(), q, editMsg)
	if !strings.Contains(editReply, "Konektor MCP Diperbarui") || !strings.Contains(editReply, "2 tools") {
		t.Fatalf("expected chat edit_mcp to update tools without duplicate, got: %s", editReply)
	}

	// HTTP server sees updated name, preserved description, and both tools
	appsReq := httptest.NewRequest(http.MethodGet, "/api/v1/apps", nil)
	appsReq.Header.Set("Authorization", "Bearer "+ownerToken)
	appsW := httptest.NewRecorder()
	httpSrv.Router().ServeHTTP(appsW, appsReq)
	if appsW.Code != http.StatusOK || !strings.Contains(appsW.Body.String(), "Tebar Prod") || !strings.Contains(appsW.Body.String(), "Tebar Social MCP") || !strings.Contains(appsW.Body.String(), "tebar_create_post") {
		t.Fatalf("expected HTTP server to reflect edited MCP and preserved description: %d %s", appsW.Code, appsW.Body.String())
	}

	// 3. Edit MCP API key via chat secret_input (`target: "mcp_connect"` with params.id) must NOT duplicate
	msgID := db.GenerateUUID()
	_, statusCode, secErr := httpSrv.processInboxSecretTarget(context.Background(), "room-sync", msgID, &InboxSecretInput{
		Label:  "API Key",
		Target: "mcp_connect",
		Params: map[string]string{"id": "mcp_tebar"},
	}, "tb_secret_updated")
	if secErr != nil || statusCode != http.StatusOK {
		t.Fatalf("expected secret_input mcp_connect edit to succeed: code=%d err=%v", statusCode, secErr)
	}
	connectors, _ := remoteRepo.ListRemoteMCPConnectors(context.Background())
	if len(connectors) != 1 || connectors[0].ID != "mcp_tebar" {
		t.Fatalf("expected single connector mcp_tebar after secret update, got %+v", connectors)
	}

	// 4. Disable skill_mcp_tebar for agent_cc via Settings API -> chatWorker sees permission change
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/agents/agent_cc/skills", strings.NewReader(`{"skills":[{"skill_id":"skill_mcp_tebar","enabled":false}]}`))
	putReq.Header.Set("Authorization", "Bearer "+ownerToken)
	putReq.Header.Set("Content-Type", "application/json")
	putW := httptest.NewRecorder()
	httpSrv.Router().ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT skills failed: %d %s", putW.Code, putW.Body.String())
	}

	chatWorker.syncMCPRegistryState(context.Background())
	if allowed, known := chatWorker.MCPRegistry().IsRemoteMCPToolAllowedForAgent("agent_cc", "tebar_list_accounts"); !known || allowed {
		t.Fatalf("expected chatWorker to enforce disabled permission for agent_cc, got allowed=%v known=%v", allowed, known)
	}

	// 5. Verify inboxRemoteMCPContext surfaces connected MCPs & permission state
	ctxStr := chatWorker.inboxRemoteMCPContext(context.Background(), q)
	if !strings.Contains(ctxStr, "mcp_tebar") || !strings.Contains(ctxStr, "enabled_for_current_agent") {
		t.Fatalf("expected inboxRemoteMCPContext to list mcp_tebar for agent_cuan, got:\n%s", ctxStr)
	}
	ctxCC := chatWorker.inboxRemoteMCPContext(context.Background(), db.InboxRequest{RoomID: "room-sync", OwnerID: ownerID, AgentID: "agent_cc"})
	if !strings.Contains(ctxCC, "disabled_for_current_agent") {
		t.Fatalf("expected inboxRemoteMCPContext to mark disabled_for_current_agent for agent_cc, got:\n%s", ctxCC)
	}

	// 6. Bound task session forwards remote MCP IsError=true properly
	tObj, err := httpSrv.taskSvc.CreateTask(context.Background(), "owner", task.CreateTaskRequest{
		Title:         "Task MCP Error Forward",
		AssignedAgent: "agent_dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := httpSrv.taskSvc.CreateAttempt(context.Background(), tObj.ID, "runner", task.CreateAttemptRequest{
		RunnerID:  "runner-01",
		AgentName: "agent_dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	_, _ = httpSrv.taskSvc.UpdateTask(context.Background(), tObj.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	_, _ = httpSrv.taskSvc.UpdateAttemptStatus(context.Background(), att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	envList, _, _, cleanup, err := httpSrv.issueTaskAgent(context.WithValue(context.Background(), taskAgentWorkspaceKey{}, t.TempDir()), tObj.ID, att.ID, "agent_dev")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	capFile := ""
	for _, kv := range envList {
		if strings.HasPrefix(kv, "CUAN_TASK_CAPABILITY_FILE=") {
			capFile = strings.TrimPrefix(kv, "CUAN_TASK_CAPABILITY_FILE=")
		}
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", capFile)
	listed, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/list", nil)
	if err != nil {
		t.Fatal(err)
	}
	listJSON, err := json.Marshal(listed)
	if err != nil || !strings.Contains(string(listJSON), "List social accounts") ||
		!strings.Contains(string(listJSON), `"outputSchema":{"properties":{"accounts":{"type":"array"}},"type":"object"}`) ||
		!strings.Contains(string(listJSON), `"readOnlyHint":true`) {
		t.Fatalf("bound worker tools/list lost connector metadata: %v", err)
	}
	failCall = true
	errResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{"name": "tebar_list_accounts", "arguments": map[string]any{}})
	if err != nil {
		t.Fatalf("task tools/call failed: %v", err)
	}
	rawErrResp, _ := json.Marshal(errResp)
	if !strings.Contains(string(rawErrResp), `"isError":true`) || !strings.Contains(string(rawErrResp), "remote tool rejected") {
		t.Fatalf("expected task session to forward isError:true and tool message, got: %s", rawErrResp)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	// 7. Disconnect & Reconnect & Remove via CHAT syncs to HTTP server & DB
	disReply := chatWorker.applyInboxSkill(context.Background(), q, "Putus.\n```cuan-skill\n{\"action\":\"disconnect_mcp\",\"app_id\":\"mcp_tebar\"}\n```")
	if !strings.Contains(disReply, "Diputuskan") {
		t.Fatalf("expected disconnect_mcp success, got: %s", disReply)
	}
	httpSrv.syncMCPRegistryState(context.Background())
	if app, err := httpSrv.MCPRegistry().GetApp("mcp_tebar"); err != nil || app.Status != "disconnected" {
		t.Fatalf("expected httpSrv to sync disconnected state, got app=%+v err=%v", app, err)
	}

	reconnReply := chatWorker.applyInboxSkill(context.Background(), q, "Sambung lagi.\n```cuan-skill\n{\"action\":\"reconnect_mcp\",\"app_id\":\"mcp_tebar\"}\n```")
	if !strings.Contains(reconnReply, "Diperbarui") {
		t.Fatalf("expected reconnect_mcp success, got: %s", reconnReply)
	}
	httpSrv.syncMCPRegistryState(context.Background())
	if app, err := httpSrv.MCPRegistry().GetApp("mcp_tebar"); err != nil || app.Status != "connected" {
		t.Fatalf("expected httpSrv to sync connected state, got app=%+v err=%v", app, err)
	}

	remReply := chatWorker.applyInboxSkill(context.Background(), q, "Hapus.\n```cuan-skill\n{\"action\":\"remove_mcp\",\"app_id\":\"mcp_tebar\"}\n```")
	if !strings.Contains(remReply, "Dihapus") {
		t.Fatalf("expected remove_mcp success, got: %s", remReply)
	}
	httpSrv.syncMCPRegistryState(context.Background())
	if _, err := httpSrv.MCPRegistry().GetApp("mcp_tebar"); err == nil {
		t.Fatal("expected httpSrv to unregister deleted connector mcp_tebar")
	}
	remaining, _ := remoteRepo.ListRemoteMCPConnectors(context.Background())
	if len(remaining) != 0 {
		t.Fatalf("expected 0 remaining connectors in DB, got %+v", remaining)
	}
}

func TestCommandCodeUsageLimitQuotaDetection(t *testing.T) {
	raw := "Error: You've reached your 5-hour usage limit. Resets in 1h 42m (1:20 PM).\nKeep going with /extra (pay-as-you-go at API cost, zero markup) or /upgrade.\n"
	if !isInboxQuotaDiagnostic(raw) {
		t.Fatalf("expected isInboxQuotaDiagnostic to detect CommandCode 5-hour usage limit")
	}
	msg := safeInboxProviderFailure(nil, raw)
	if !isInboxQuotaFailure(msg) || !strings.Contains(msg, "Resets in 1h 42m") {
		t.Fatalf("expected Provider quota is limited (Resets in 1h 42m), got: %q", msg)
	}
}

// The same provider may word its plan limit without the word "usage"; that
// refusal used to fall through to "The provider could not reply", so the pool
// kept the exhausted account as healthy and every retry hit the same wall.
func TestPlanLimitWordingIsAQuotaRefusal(t *testing.T) {
	raw := "Error: You've reached your plan limit. Resets in 3h 12m."
	if !isInboxQuotaDiagnostic(raw) {
		t.Fatalf("plan-limit refusal must be recognized as quota")
	}
	msg := safeInboxProviderFailure(nil, raw)
	if !isInboxQuotaFailure(msg) {
		t.Fatalf("plan-limit refusal must produce a quota failure, got: %q", msg)
	}
	if !strings.Contains(msg, "Resets in 3h 12m") {
		t.Fatalf("quota failure must keep the reset window, got: %q", msg)
	}
}

func TestRecoverCoordinatorReply_RejectsDelegationClaimWithoutAction(t *testing.T) {
	hallucinated := "Ane udah lempar ini ke tim operasi di project dojo buat cek ordernya."
	out, failure := recoverCoordinatorReply(hallucinated, false)
	if out != "" || failure == "" {
		t.Fatalf("expected recoverCoordinatorReply to reject delegation claim without cuan-delegate action, got out=%q failure=%q", out, failure)
	}
}

func TestTerminalMCPEnvIssuedWithSevenDayTTL(t *testing.T) {
	authSvc := auth.NewService(auth.NewMemoryStore())
	setupResp, err := authSvc.Setup(context.Background(), "owner@example.com", "TestPassw0rd!123")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(&config.Config{Environment: "testing", AppMode: "studio"}, nil, authSvc)
	home := t.TempDir()
	env := s.projectTerminalMCPEnv(context.Background(), setupResp.Owner.ID, home, nil, "agent_cuan")
	var token string
	for _, item := range env {
		if strings.HasPrefix(item, "CUAN_AUTH_TOKEN=") {
			token = strings.TrimPrefix(item, "CUAN_AUTH_TOKEN=")
		}
	}
	if token == "" {
		t.Fatal("expected CUAN_AUTH_TOKEN in terminal env")
	}
	owner, err := authSvc.ValidateToken(context.Background(), token)
	if err != nil || owner == nil || owner.ID != setupResp.Owner.ID {
		t.Fatalf("expected issued terminal token to validate: err=%v owner=%+v", err, owner)
	}
	// Ensure stdio MCP config file was also written with CUAN_AUTH_TOKEN
	cfgBytes, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "mcp_config.json"))
	if err != nil || !strings.Contains(string(cfgBytes), token) || !strings.Contains(string(cfgBytes), "agent_cuan") {
		t.Fatalf("expected agy mcp_config.json to carry terminal MCP env: %s", cfgBytes)
	}
}

func TestCuanPoolRetainsAutoRoutesWithUnmeasuredCatalogModels(t *testing.T) {
	s, _, _, agyParent, agyBackup, _, _ := setupFailoverFixture(t)
	owner := agyParent.OwnerID

	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, _ string) agent.AccountModelUsage {
		// Reproduces FetchRunnableAccountModelUsage returning catalog entries with Remaining=-1
		return agent.AccountModelUsage{
			Available: true,
			Models:    []agent.ModelUsage{{Model: "gemini-4-hydrogen-medium", Remaining: -1}},
		}
	}

	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true}
	routes := s.providerRoutes(context.Background(), owner, facade, "", false)
	seenAccounts := map[string]bool{}
	for _, r := range routes {
		if r.accountID != "" {
			seenAccounts[r.accountID] = true
		}
	}
	if !seenAccounts[agyParent.ID] || !seenAccounts[agyBackup.ID] {
		t.Fatalf("expected both unmeasured Auto agy accounts in @cuan routes, got: %+v", routes)
	}
}

func TestInboxFailoverRetriesSingleRemainingBackupRouteOnProviderFailure(t *testing.T) {
	s, _, _, primary, backup, _, _ := setupFailoverFixture(t)
	owner := primary.OwnerID
	cc, err := agent.EnsureCommandCodeAccount(owner, "CommandCode", "reflection/beam:free")
	if err != nil {
		t.Fatal(err)
	}
	ccHome, err := agent.ProviderAccountHome(owner, cc.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldFetch := fetchInboxModelUsage
	defer func() { fetchInboxModelUsage = oldFetch }()
	fetchInboxModelUsage = func(_ context.Context, _ string, id string) agent.AccountModelUsage {
		switch id {
		case cc.ID:
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "reflection/beam:free", Remaining: 90}}}
		case backup.ID:
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-4-hydrogen-medium", Remaining: 0}}}
		default:
			return agent.AccountModelUsage{Available: true, Models: []agent.ModelUsage{{Model: "gemini-4-hydrogen-medium", Remaining: -1}}}
		}
	}
	bin := t.TempDir()
	ccScript := "#!/bin/sh\necho 'Error: Beam 1.0 (Free) is no longer available' >&2\nexit 1\n"
	// printf must take the JSON as an argument (%s), not as its format string:
	// as a format, the \" escapes collapse and the CLI emits invalid JSON, so
	// the runtime rejects the backup's answer before failover can succeed.
	agyScript := "#!/bin/sh\nprintf '%s\\n' '{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"{\\\"reply\\\":\\\"Backup answered cleanly\\\",\\\"topic_title\\\":\\\"\\\",\\\"action\\\":null}\"}}'\n"
	if err := os.WriteFile(filepath.Join(bin, "commandcode"), []byte(ccScript), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(agyScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	facade := &db.Agent{ID: db.AgentIDCuan, Name: "@cuan", Provider: "agy", Harness: "agy", Enabled: true}
	out, failure := s.executeInboxWithFailover(context.Background(), owner, facade, "Halo", ccHome, t.TempDir(), false, nil)
	if out != "Backup answered cleanly" || failure != "" {
		t.Fatalf("expected failover from commandcode to single remaining backup route, got out=%q failure=%q", out, failure)
	}
}

func TestEvaluateIdleRunnerQueuesSkipsTasksWithQueuedAttempt(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:     "default",
		Title:         "Queued task with existing attempt",
		Instructions:  "Verify idle scanner does not overwrite launch",
		AssignedAgent: db.AgentIDCuan,
		Status:        task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{
		InitializeQueuedTask: true,
		RunnerID:             "cuan-runner",
		AgentName:            db.AgentIDCuan,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.evaluateIdleRunnerQueues(ctx)
	if launch, lErr := s.taskSvc.LatestLaunch(ctx, created.ID); lErr == nil && launch != nil {
		t.Fatalf("expected no spurious TaskLaunch while attempt %s is queued, got: %+v", att.ID, launch)
	}
}
