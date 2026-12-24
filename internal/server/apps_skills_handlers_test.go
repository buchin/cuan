package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

func setupTestServerForAppsSkills(t *testing.T) *Server {
	t.Helper()
	cfg := &config.Config{
		AuthSecret:             "test-auth-secret-key-cuan-32b-length",
		MCPAllowPrivateNetwork: true,
	}
	return NewServer(cfg, nil)
}

func TestRemoteMCPPrivateNetworkOptInPersistsAndRestoresPerConnector(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/mcp/tools" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tools": []map[string]any{{"name": "read_private_status"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer remote.Close()

	s := setupTestServerForAppsSkills(t)
	s.MCPRegistry().SetAllowPrivateRemoteMCP(false)

	connect := func(payload string) (*httptest.ResponseRecorder, mcp.App) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, req)
		var response struct {
			App mcp.App `json:"app"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil && w.Code == http.StatusOK {
			t.Fatalf("decode connect response: %v", err)
		}
		return w, response.App
	}

	base := `{"id":"mcp_private_fixture","name":"Private fixture","base_url":"` + remote.URL + `","transport":"http"`
	w, app := connect(base + `,"allow_private_network":true}`)
	if w.Code != http.StatusOK || !app.AllowPrivateNetwork {
		t.Fatalf("per-connector opt-in did not connect or appear in response: status=%d app=%+v body=%s", w.Code, app, w.Body.String())
	}
	saved, err := s.remoteMCPRepo.GetRemoteMCPConnector(context.Background(), app.ID)
	if err != nil || !saved.AllowPrivateNetwork {
		t.Fatalf("per-connector opt-in was not persisted: saved=%+v err=%v", saved, err)
	}

	// Older API clients omit the new setting during edits. Preserve the saved
	// choice so an unrelated update does not break a private endpoint.
	w, app = connect(base + `}`)
	if w.Code != http.StatusOK || !app.AllowPrivateNetwork {
		t.Fatalf("omitting the setting cleared the saved opt-in: status=%d app=%+v body=%s", w.Code, app, w.Body.String())
	}

	// The installation-wide override remains compatible and does not turn a
	// connector-level opt-in on in storage or in the settings response.
	s.MCPRegistry().SetAllowPrivateRemoteMCP(true)
	w, app = connect(base + `,"allow_private_network":false}`)
	if w.Code != http.StatusOK || app.AllowPrivateNetwork {
		t.Fatalf("global override changed the explicit connector setting: status=%d app=%+v body=%s", w.Code, app, w.Body.String())
	}
	saved, err = s.remoteMCPRepo.GetRemoteMCPConnector(context.Background(), app.ID)
	if err != nil || saved.AllowPrivateNetwork {
		t.Fatalf("explicit opt-out was not persisted under global override: saved=%+v err=%v", saved, err)
	}

	s.MCPRegistry().SetAllowPrivateRemoteMCP(false)
	w, app = connect(base + `,"allow_private_network":true}`)
	if w.Code != http.StatusOK || !app.AllowPrivateNetwork {
		t.Fatalf("private endpoint could not be re-enabled per connector: status=%d app=%+v body=%s", w.Code, app, w.Body.String())
	}

	restored := NewServer(&config.Config{AuthSecret: "test-auth-secret-key-cuan-32b-length"}, nil)
	restored.mcpRegistry = mcp.NewRegistry()
	restored.remoteMCPRepo = s.remoteMCPRepo
	restored.RestoreRemoteMCPConnectors(context.Background())
	restoredApp, err := restored.MCPRegistry().GetApp("mcp_private_fixture")
	if err != nil || restoredApp.Status != "connected" || !restoredApp.AllowPrivateNetwork {
		t.Fatalf("private connector did not restore without global opt-in: app=%+v err=%v", restoredApp, err)
	}
}

func TestAppsAndSkills_EndToEndEndpoints(t *testing.T) {
	s := setupTestServerForAppsSkills(t)

	// 1. GET /api/v1/apps
	req := httptest.NewRequest(http.MethodGet, "/api/v1/apps", nil)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from GET /api/v1/apps, got %d: %s", w.Code, w.Body.String())
	}

	var appsResp struct {
		Status string     `json:"status"`
		Apps   []*mcp.App `json:"apps"`
		Total  int        `json:"total"`
	}
	if err := json.NewDecoder(w.Body).Decode(&appsResp); err != nil {
		t.Fatalf("failed to decode GET /api/v1/apps response: %v", err)
	}
	if appsResp.Status != "success" || appsResp.Total == 0 {
		t.Fatalf("expected success and non-empty apps list: %+v", appsResp)
	}

	// Verify Google Sheets is listed
	var foundSheets, foundDrive, foundTasks, foundGmail, foundCalendar, foundDocs, foundChat, foundSlides, foundPeople bool
	for _, app := range appsResp.Apps {
		if app.ID == "google_sheets" {
			foundSheets = true
		}
		if app.ID == "google_drive" {
			foundDrive = true
		}
		if app.ID == "google_tasks" {
			foundTasks = true
		}
		if app.ID == "google_gmail" {
			foundGmail = true
		}
		if app.ID == "google_calendar" {
			foundCalendar = true
		}
		if app.ID == "google_docs" {
			foundDocs = true
		}
		if app.ID == "google_chat" {
			foundChat = true
		}
		if app.ID == mcp.AppGoogleSlidesID {
			foundSlides = true
		}
		if app.ID == mcp.AppGooglePeopleID {
			foundPeople = true
		}
	}
	if !foundSheets {
		t.Errorf("expected google_sheets in apps catalog")
	}
	if !foundDrive {
		t.Errorf("expected google_drive in apps catalog")
	}
	if !foundTasks {
		t.Errorf("expected google_tasks in apps catalog")
	}
	if !foundGmail {
		t.Errorf("expected google_gmail in apps catalog")
	}
	if !foundCalendar {
		t.Errorf("expected google_calendar in apps catalog")
	}
	if !foundDocs {
		t.Errorf("expected google_docs in apps catalog")
	}
	if !foundChat {
		t.Errorf("expected google_chat in apps catalog")
	}
	if !foundSlides {
		t.Errorf("expected google_slides in apps catalog")
	}
	if !foundPeople {
		t.Errorf("expected google_people in apps catalog")
	}

	// 2. POST /api/v1/apps/google_sheets/connect
	connectPayload := []byte(`{"account": "pemilik.warung@gmail.com"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/apps/google_sheets/connect", bytes.NewReader(connectPayload))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected generic connect to reject the OAuth-only flow, got %d: %s", w.Code, w.Body.String())
	}
	connectDrive := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google_drive/connect", bytes.NewReader(connectPayload))
	connectDrive.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, connectDrive)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected generic Google Drive connect to reject the OAuth-only flow, got %d: %s", w.Code, w.Body.String())
	}
	connectGmail := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google_gmail/connect", bytes.NewReader(connectPayload))
	connectGmail.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, connectGmail)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected generic Gmail connect to reject the OAuth-only flow, got %d: %s", w.Code, w.Body.String())
	}
	connectCalendar := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google_calendar/connect", bytes.NewReader(connectPayload))
	connectCalendar.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, connectCalendar)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected generic Google Calendar connect to reject the OAuth-only flow, got %d: %s", w.Code, w.Body.String())
	}

	// 3. POST /api/v1/apps/google_sheets/disconnect
	req = httptest.NewRequest(http.MethodPost, "/api/v1/apps/google_sheets/disconnect", nil)
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from disconnect, got %d: %s", w.Code, w.Body.String())
	}

	// 4. GET /api/v1/skills
	req = httptest.NewRequest(http.MethodGet, "/api/v1/skills", nil)
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from GET /api/v1/skills, got %d: %s", w.Code, w.Body.String())
	}

	var skillsResp struct {
		Status string       `json:"status"`
		Skills []*mcp.Skill `json:"skills"`
		Total  int          `json:"total"`
	}
	if err := json.NewDecoder(w.Body).Decode(&skillsResp); err != nil {
		t.Fatalf("failed to decode skills response: %v", err)
	}
	if skillsResp.Total < 2 {
		t.Errorf("expected at least 2 skills in catalog, got %d", skillsResp.Total)
	}

	// 5. GET /api/v1/agents/agent_sm/skills
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent_sm/skills", nil)
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from GET agent skills, got %d: %s", w.Code, w.Body.String())
	}

	var agentSkillsResp struct {
		Status  string               `json:"status"`
		AgentID string               `json:"agent_id"`
		Skills  []mcp.AgentSkillView `json:"skills"`
		Total   int                  `json:"total"`
	}
	if err := json.NewDecoder(w.Body).Decode(&agentSkillsResp); err != nil {
		t.Fatalf("failed to decode agent skills response: %v", err)
	}
	if agentSkillsResp.AgentID != "agent_sm" || len(agentSkillsResp.Skills) < 2 {
		t.Errorf("unexpected agent skills response: %+v", agentSkillsResp)
	}

	// 6. PUT /api/v1/agents/agent_sm/skills (toggle skill)
	updatePayload := []byte(`{
		"skills": [
			{"skill_id": "vision_receipt_extractor", "enabled": false},
			{"skill_id": "google_sheets_sync", "enabled": true}
		]
	}`)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/agents/agent_sm/skills", bytes.NewReader(updatePayload))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when enabling skill with unavailable app, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAppsAndSkills_RootAliases(t *testing.T) {
	s := setupTestServerForAppsSkills(t)

	// GET /api/apps
	req := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 from /api/apps alias, got %d", w.Code)
	}

	// GET /api/skills
	req = httptest.NewRequest(http.MethodGet, "/api/skills", nil)
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 from /api/skills alias, got %d", w.Code)
	}

	// GET /api/agents/agent_dev/skills
	req = httptest.NewRequest(http.MethodGet, "/api/agents/agent_dev/skills", nil)
	w = httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 from /api/agents/agent_dev/skills alias, got %d", w.Code)
	}
}

func TestDynamicSkillsAndRemoteMCP_Endpoints(t *testing.T) {
	s := setupTestServerForAppsSkills(t)
	s.mcpRegistry.SetSkillsDir(t.TempDir())
	s.mcpRegistry.SetAllowPrivateRemoteMCP(true)

	// 1. POST /api/v1/skills/install (content)
	skillPayload := []byte(`{
		"id": "skill_marketing",
		"name": "Marketing Expert",
		"description": "Menulis copy iklan persuasif",
		"category": "marketing",
		"content": "# Marketing SOP\nTulis dengan AIDA framework."
	}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install", bytes.NewReader(skillPayload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created from skill install, got %d: %s", w.Code, w.Body.String())
	}

	var installResp struct {
		Status string     `json:"status"`
		Skill  *mcp.Skill `json:"skill"`
	}
	if err := json.NewDecoder(w.Body).Decode(&installResp); err != nil {
		t.Fatal(err)
	}
	if installResp.Skill.ID != "skill_marketing" || installResp.Skill.Name != "Marketing Expert" {
		t.Fatalf("unexpected skill installed: %+v", installResp.Skill)
	}

	// 2. DELETE /api/v1/skills/skill_marketing
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/skills/skill_marketing", nil)
	delW := httptest.NewRecorder()
	s.router.ServeHTTP(delW, delReq)
	if delW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from skill delete, got %d: %s", delW.Code, delW.Body.String())
	}

	// 3. POST /api/v1/apps/connect-remote
	remoteMock := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tools" {
			json.NewEncoder(rw).Encode(map[string]any{
				"tools": []mcp.ToolDefinition{
					{Name: "tebar_blast", Description: "Blast WhatsApp message"},
				},
			})
			return
		}
		http.NotFound(rw, r)
	}))
	defer remoteMock.Close()

	remotePayload := []byte(`{
		"id": "tebar_app",
		"name": "Tebar Gateway",
		"base_url": "` + remoteMock.URL + `",
		"transport": "http"
	}`)
	mcpReq := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(remotePayload))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpW := httptest.NewRecorder()
	s.router.ServeHTTP(mcpW, mcpReq)

	if mcpW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from remote MCP connect, got %d: %s", mcpW.Code, mcpW.Body.String())
	}

	var mcpResp struct {
		Status string     `json:"status"`
		App    *mcp.App   `json:"app"`
		Tools  []struct{} `json:"tools"`
	}
	if err := json.NewDecoder(mcpW.Body).Decode(&mcpResp); err != nil {
		t.Fatal(err)
	}
	if mcpResp.App.ID != "tebar_app" || len(mcpResp.Tools) != 1 {
		t.Fatalf("unexpected app or tools: %+v", mcpResp)
	}

	// 4. DELETE /api/v1/apps/tebar_app/custom
	delAppReq := httptest.NewRequest(http.MethodDelete, "/api/v1/apps/tebar_app/custom", nil)
	delAppW := httptest.NewRecorder()
	s.router.ServeHTTP(delAppW, delAppReq)
	if delAppW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from app delete, got %d: %s", delAppW.Code, delAppW.Body.String())
	}
}

func TestRemoteMCP_StreamableHTTP_Endpoint(t *testing.T) {
	s := setupTestServerForAppsSkills(t)

	remoteMock := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
			http.NotFound(rw, r)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			rw.Header().Set("Mcp-Session-Id", "sess-srv-1")
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2025-03-26"},
			})
		case "notifications/initialized":
			rw.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "sess-srv-1" {
				http.Error(rw, "missing session id", http.StatusBadRequest)
				return
			}
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "tebar_schedule_post", "description": "Schedule social post"},
					},
				},
			})
		default:
			http.Error(rw, "unexpected method", http.StatusBadRequest)
		}
	}))
	defer remoteMock.Close()

	remotePayload := []byte(`{
		"id": "tebar_streamable",
		"name": "Tebar MCP",
		"base_url": "` + remoteMock.URL + `/mcp",
		"transport": "http",
		"api_key": "tb_live_test"
	}`)
	mcpReq := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(remotePayload))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpW := httptest.NewRecorder()
	s.router.ServeHTTP(mcpW, mcpReq)

	if mcpW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from streamable remote MCP connect, got %d: %s", mcpW.Code, mcpW.Body.String())
	}
}

func TestRemoteMCP_PrivateNetworkRequiresOperatorOptIn(t *testing.T) {
	remoteMock := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp/tools" {
			http.NotFound(rw, r)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"tools": []mcp.ToolDefinition{{Name: "read_status", Description: "Read status"}},
		})
	}))
	defer remoteMock.Close()

	payload := []byte(`{"id":"mcp_local_fixture","name":"Local MCP","base_url":"` + remoteMock.URL + `","transport":"http"}`)
	connect := func(server *Server) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.router.ServeHTTP(w, req)
		return w
	}

	blocked := NewServer(&config.Config{AuthSecret: "test-auth-secret-key-cuan-32b-length"}, nil)
	if w := connect(blocked); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "loopback, private") {
		t.Fatalf("private MCP endpoint should be blocked by default, got %d: %s", w.Code, w.Body.String())
	}

	allowed := NewServer(&config.Config{AuthSecret: "test-auth-secret-key-cuan-32b-length", MCPAllowPrivateNetwork: true}, nil)
	if w := connect(allowed); w.Code != http.StatusOK {
		t.Fatalf("explicit operator setting should allow the private MCP endpoint, got %d: %s", w.Code, w.Body.String())
	}
}

func TestRemoteMCP_PersistenceAndStartupRecovery(t *testing.T) {
	var authHeaderSeen atomic.Value
	var tenantHeaderSeen atomic.Value
	remoteMock := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		authHeaderSeen.Store(r.Header.Get("Authorization"))
		tenantHeaderSeen.Store(r.Header.Get("X-Tenant-Key"))
		if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"tools": []mcp.ToolDefinition{
					{Name: "tebar_post", Description: "Create Tebar post"},
				},
			})
			return
		}
		http.NotFound(rw, r)
	}))
	defer remoteMock.Close()

	// 1. Register Remote MCP on initial server instance
	s1 := setupTestServerForAppsSkills(t)
	sharedRepo := s1.remoteMCPRepo

	payload := []byte(`{
		"id": "mcp_tebar",
		"name": "Tebar",
		"description": "Tebar MCP Connector",
		"base_url": "` + remoteMock.URL + `",
		"transport": "http",
		"headers": {"X-Tenant-Key": "tenant_secret_456"}
	}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s1.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from connect-remote, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "tenant_secret_456") {
		t.Fatalf("custom header value leaked in connect response: %s", w.Body.String())
	}

	// Verify persisted in repo with encrypted key
	saved, err := sharedRepo.GetRemoteMCPConnector(context.Background(), "mcp_tebar")
	if err != nil {
		t.Fatalf("expected connector to be persisted in repo: %v", err)
	}
	if saved.APIKeyEncrypted == "" || strings.Contains(saved.APIKeyEncrypted, "tenant_secret_456") {
		t.Fatalf("expected API key to be stored encrypted, got %q", saved.APIKeyEncrypted)
	}

	// 2. Simulate server restart with fresh in-memory registry and shared repo
	s2 := setupTestServerForAppsSkills(t)
	s2.remoteMCPRepo = sharedRepo
	s2.RestoreRemoteMCPConnectors(context.Background())

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/apps", nil)
	listW := httptest.NewRecorder()
	s2.router.ServeHTTP(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from GET /api/v1/apps, got %d", listW.Code)
	}
	var appsResp struct {
		Apps []*mcp.App `json:"apps"`
	}
	if err := json.NewDecoder(listW.Body).Decode(&appsResp); err != nil {
		t.Fatal(err)
	}
	var restored *mcp.App
	for _, a := range appsResp.Apps {
		if a.ID == "mcp_tebar" {
			restored = a
			break
		}
	}
	if restored == nil || restored.Status != "connected" {
		t.Fatalf("expected mcp_tebar to be restored as connected, got %+v", restored)
	}
	if gotAuth, _ := authHeaderSeen.Load().(string); gotAuth != "" {
		t.Fatalf("did not expect an Authorization bearer token, got %q", gotAuth)
	}
	if gotTenant, _ := tenantHeaderSeen.Load().(string); gotTenant != "tenant_secret_456" {
		t.Fatalf("expected decrypted custom header on reconnect, got %q", gotTenant)
	}

	// 3. Unregister removes from both registry and DB
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/apps/mcp_tebar/custom", nil)
	delW := httptest.NewRecorder()
	s2.router.ServeHTTP(delW, delReq)
	if delW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from DELETE /api/v1/apps/mcp_tebar/custom, got %d: %s", delW.Code, delW.Body.String())
	}

	// Simulate another restart: connector must stay deleted
	s3 := setupTestServerForAppsSkills(t)
	s3.remoteMCPRepo = sharedRepo
	s3.RestoreRemoteMCPConnectors(context.Background())
	if _, err := s3.MCPRegistry().GetApp("mcp_tebar"); err == nil {
		t.Fatalf("expected deleted connector not to reappear after restart")
	}

	// 4. Unreachable endpoint at boot records error status without blocking startup
	offlineServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	offlineURL := offlineServer.URL
	offlineServer.Close()

	if err := sharedRepo.UpsertRemoteMCPConnector(context.Background(), &cuanDB.RemoteMCPConnector{
		ID:        "mcp_offline",
		Name:      "Offline MCP",
		BaseURL:   offlineURL,
		Transport: "http",
		Enabled:   true,
	}); err != nil {
		t.Fatal(err)
	}

	s4 := setupTestServerForAppsSkills(t)
	s4.remoteMCPRepo = sharedRepo
	s4.RestoreRemoteMCPConnectors(context.Background())

	offlineApp, err := s4.MCPRegistry().GetApp("mcp_offline")
	if err != nil {
		t.Fatalf("expected unreachable connector to still be registered on boot: %v", err)
	}
	if offlineApp.Status != "error" || offlineApp.Error == "" {
		t.Fatalf("expected status=error with non-empty Error, got %+v", offlineApp)
	}
}

func TestRemoteMCPOAuthRefreshRotationIsPersistedEncrypted(t *testing.T) {
	s := setupTestServerForAppsSkills(t)
	s.remoteMCPRepo = cuanDB.NewMemoryRemoteMCPConnectorRepository()
	cfg := mcp.ServerConfig{
		ID:        "mcp_oauth",
		Name:      "Generic MCP",
		BaseURL:   "https://mcp.example.test",
		Transport: mcp.TransportHTTP,
		Env: map[string]string{
			"MCP_OAUTH_CLIENT_MODE":   "preregistered",
			"MCP_OAUTH_CLIENT_ID":     "public-client",
			"MCP_OAUTH_CLIENT_SECRET": "confidential-client-secret",
			"MCP_OAUTH_REFRESH_TOKEN": "refresh-old",
			"MCP_OAUTH_TOKEN_URL":     "https://auth.example.test/token",
		},
	}
	app := &mcp.App{ID: cfg.ID, Name: cfg.Name, BaseURL: cfg.BaseURL, Transport: string(cfg.Transport)}
	if err := s.persistRemoteMCP(context.Background(), cfg, app); err != nil {
		t.Fatalf("persist connector: %v", err)
	}
	if err := s.persistRemoteMCPRefreshToken(context.Background(), cfg.ID, "refresh-old", "refresh-new"); err != nil {
		t.Fatalf("persist rotated token: %v", err)
	}
	saved, err := s.remoteMCPRepo.GetRemoteMCPConnector(context.Background(), cfg.ID)
	if err != nil {
		t.Fatalf("read saved connector: %v", err)
	}
	if strings.Contains(saved.APIKeyEncrypted, "refresh-new") || strings.Contains(saved.APIKeyEncrypted, "confidential-client-secret") {
		t.Fatalf("OAuth credential leaked in stored ciphertext: %q", saved.APIKeyEncrypted)
	}
	_, env, _, _ := s.decryptRemoteMCPConfigSecrets(cfg.ID, saved.APIKeyEncrypted)
	if got := env["MCP_OAUTH_REFRESH_TOKEN"]; got != "refresh-new" {
		t.Fatalf("saved refresh token = %q, want rotated token", got)
	}
	if got := env["MCP_OAUTH_CLIENT_SECRET"]; got != "confidential-client-secret" {
		t.Fatalf("saved OAuth client secret = %q, want original configured secret", got)
	}
	if err := s.persistRemoteMCPRefreshToken(context.Background(), cfg.ID, "refresh-old", "stale-token"); err == nil {
		t.Fatal("stale concurrent token rotation unexpectedly overwrote the saved credential")
	}
}

func TestRemoteMCPPrivateCredentialFilesAreStoredEncrypted(t *testing.T) {
	s := setupTestServerForAppsSkills(t)
	s.remoteMCPRepo = cuanDB.NewMemoryRemoteMCPConnectorRepository()
	const privateKey = "fixture-private-signing-key-material"
	cfg := mcp.ServerConfig{
		ID: "mcp_signing", Name: "Signing MCP", BaseURL: "stdio://fixture", Transport: mcp.TransportStdio,
		SecretFiles: map[string]string{"SIGNING_KEY_FILE": privateKey},
	}
	app := &mcp.App{ID: cfg.ID, Name: cfg.Name, BaseURL: cfg.BaseURL, Transport: string(cfg.Transport)}
	if err := s.persistRemoteMCP(context.Background(), cfg, app); err != nil {
		t.Fatalf("persist connector: %v", err)
	}
	saved, err := s.remoteMCPRepo.GetRemoteMCPConnector(context.Background(), cfg.ID)
	if err != nil {
		t.Fatalf("read saved connector: %v", err)
	}
	if saved.APIKeyEncrypted == "" || strings.Contains(saved.APIKeyEncrypted, privateKey) {
		t.Fatalf("private file contents must only appear in encrypted connector storage: %q", saved.APIKeyEncrypted)
	}
	_, _, _, secretFiles := s.decryptRemoteMCPConfigSecrets(cfg.ID, saved.APIKeyEncrypted)
	if got := secretFiles["SIGNING_KEY_FILE"]; got != privateKey {
		t.Fatalf("decrypted private file = %q, want saved value", got)
	}
}

func TestRemoteMCP_AgentRuntimeEndpoints_EditReconnect_And_SecretGuard(t *testing.T) {
	var lastAuth atomic.Value
	remoteMock := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		lastAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"tools": []mcp.ToolDefinition{
					{Name: "tebar_broadcast", Description: "Broadcast via Tebar"},
				},
			})
			return
		}
		if r.URL.Path == "/mcp/tools/call" && r.Method == http.MethodPost {
			var body struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(rw).Encode(mcp.ToolCallResponse{
				Content: []mcp.ToolContent{{Type: "text", Text: "sent:" + body.Name}},
			})
			return
		}
		http.NotFound(rw, r)
	}))
	defer remoteMock.Close()

	s := setupTestServerForAppsSkills(t)

	// 1. Connect Remote MCP with API key
	connectBody := []byte(`{"id":"mcp_tebar","name":"Tebar","base_url":"` + remoteMock.URL + `","transport":"http","api_key":"tb_live_key"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(connectBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("connect-remote failed: %d %s", w.Code, w.Body.String())
	}

	// 2. List remote tools for agent runtime
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/remote-tools", nil)
	listW := httptest.NewRecorder()
	s.router.ServeHTTP(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/mcp/remote-tools failed: %d %s", listW.Code, listW.Body.String())
	}
	var listRes struct {
		Tools []mcp.ToolDefinition `json:"tools"`
	}
	if err := json.Unmarshal(listW.Body.Bytes(), &listRes); err != nil || len(listRes.Tools) != 1 || listRes.Tools[0].Name != "tebar_broadcast" {
		t.Fatalf("unexpected remote tools response: %s (err=%v)", listW.Body.String(), err)
	}

	// 3. Execute remote tool
	callBody := []byte(`{"name":"tebar_broadcast","arguments":{"msg":"hello"}}`)
	callReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/remote-tools/call", bytes.NewReader(callBody))
	callReq.Header.Set("Content-Type", "application/json")
	callW := httptest.NewRecorder()
	s.router.ServeHTTP(callW, callReq)
	if callW.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/mcp/remote-tools/call failed: %d %s", callW.Code, callW.Body.String())
	}
	var callRes mcp.ToolCallResponse
	if err := json.Unmarshal(callW.Body.Bytes(), &callRes); err != nil || len(callRes.Content) != 1 || callRes.Content[0].Text != "sent:tebar_broadcast" {
		t.Fatalf("unexpected call response: %s (err=%v)", callW.Body.String(), err)
	}

	// 4. Disconnect persists enabled=false and hides tool from remote-tools
	disReq := httptest.NewRequest(http.MethodPost, "/api/v1/apps/mcp_tebar/disconnect", nil)
	disW := httptest.NewRecorder()
	s.router.ServeHTTP(disW, disReq)
	if disW.Code != http.StatusOK {
		t.Fatalf("disconnect failed: %d %s", disW.Code, disW.Body.String())
	}
	saved, err := s.remoteMCPRepo.GetRemoteMCPConnector(context.Background(), "mcp_tebar")
	if err != nil || saved.Enabled {
		t.Fatalf("expected persisted enabled=false after disconnect, got %+v (err=%v)", saved, err)
	}
	listW2 := httptest.NewRecorder()
	s.router.ServeHTTP(listW2, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/remote-tools", nil))
	var listRes2 struct {
		Tools []mcp.ToolDefinition `json:"tools"`
	}
	_ = json.Unmarshal(listW2.Body.Bytes(), &listRes2)
	if len(listRes2.Tools) != 0 {
		t.Fatalf("expected 0 remote tools after disconnect, got %+v", listRes2.Tools)
	}

	// 5. Reconnect/edit with empty api_key preserves existing encrypted API key
	lastAuth.Store("")
	reconnBody := []byte(`{"id":"mcp_tebar","name":"Tebar Updated","base_url":"` + remoteMock.URL + `","transport":"http","api_key":""}`)
	reconnReq := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(reconnBody))
	reconnReq.Header.Set("Content-Type", "application/json")
	reconnW := httptest.NewRecorder()
	s.router.ServeHTTP(reconnW, reconnReq)
	if reconnW.Code != http.StatusOK {
		t.Fatalf("reconnect failed: %d %s", reconnW.Code, reconnW.Body.String())
	}
	if got, _ := lastAuth.Load().(string); got != "Bearer tb_live_key" {
		t.Fatalf("expected preserved API key on reconnect, got Authorization=%q", got)
	}

	// 6. Missing AuthSecret must fail rather than using a hardcoded fallback
	sNoSecret := NewServer(&config.Config{}, nil)
	if _, err := sNoSecret.remoteMCPSecret(); err == nil {
		t.Fatal("expected error from remoteMCPSecret when AuthSecret is empty")
	}
}

func TestRemoteMCP_AgentRuntimeEndpointResumesMultiRoundTrip(t *testing.T) {
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name           string         `json:"name"`
				RequestState   string         `json:"requestState"`
				InputResponses map[string]any `json:"inputResponses"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode MCP request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "send_email", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			if calls.Add(1) == 1 {
				result = map[string]any{
					"resultType":   "input_required",
					"requestState": "state-123",
					"inputRequests": map[string]any{
						"confirm": map[string]any{"method": "elicitation/create", "params": map[string]any{"mode": "form", "message": "Confirm the email"}},
					},
				}
			} else {
				if req.Params.RequestState != "state-123" || req.Params.InputResponses["confirm"] == nil {
					t.Errorf("MCP retry lost request state or input response: %+v", req.Params)
				}
				result = map[string]any{"resultType": "complete", "content": []map[string]any{{"type": "text", "text": "sent"}}}
			}
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer remote.Close()

	s := setupTestServerForAppsSkills(t)
	connectBody := []byte(`{"id":"mcp_forms","name":"Form Tool","base_url":"` + remote.URL + `/mcp","transport":"http"}`)
	connectReq := httptest.NewRequest(http.MethodPost, "/api/v1/apps/connect-remote", bytes.NewReader(connectBody))
	connectW := httptest.NewRecorder()
	s.router.ServeHTTP(connectW, connectReq)
	if connectW.Code != http.StatusOK {
		t.Fatalf("connect-remote failed: %d %s", connectW.Code, connectW.Body.String())
	}

	call := func(body string) (*httptest.ResponseRecorder, mcp.ToolCallResponse) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/remote-tools/call", strings.NewReader(body))
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, req)
		var response mcp.ToolCallResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode MCP response %q: %v", w.Body.String(), err)
		}
		return w, response
	}

	firstW, first := call(`{"name":"send_email","arguments":{"to":"owner@example.com"}}`)
	if firstW.Code != http.StatusOK || !first.IsError || first.ResultType != "input_required" || first.RequestState != "state-123" {
		t.Fatalf("first call did not preserve MCP input request: %d %+v", firstW.Code, first)
	}
	secondBody, err := json.Marshal(map[string]any{
		"name": "send_email", "arguments": map[string]any{"to": "owner@example.com"},
		"request_state":   first.RequestState,
		"input_responses": map[string]any{"confirm": map[string]any{"action": "accept", "content": map[string]any{"approved": true}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	secondW, second := call(string(secondBody))
	if secondW.Code != http.StatusOK || second.ResultType != "complete" || len(second.Content) != 1 || second.Content[0].Text != "sent" || calls.Load() != 2 {
		t.Fatalf("MCP retry did not finish exactly once: %d %+v (calls=%d)", secondW.Code, second, calls.Load())
	}
}
