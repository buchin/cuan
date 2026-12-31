package server

import (
	"bufio"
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

	"github.com/buchin/cuan/internal/config"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

func TestHelperProcessServerStdioMCP(t *testing.T) {
	if os.Getenv("GO_WANT_SERVER_STDIO_MCP_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id,omitempty"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params,omitempty"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]string{"name": "server-stdio-pack", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{
				"tools": []map[string]any{
					{
						"name":        "pack_stdio_status",
						"description": "Reports stdio pack env",
						"inputSchema": map[string]any{"type": "object"},
					},
				},
			}
		case "tools/call":
			out, _ := json.Marshal(map[string]any{
				"pack_secret":   os.Getenv("PACK_SECRET"),
				"ssh_auth_sock": os.Getenv("SSH_AUTH_SOCK"),
			})
			result = map[string]any{
				"content": []mcp.ToolContent{{Type: "text", Text: string(out)}},
				"isError": false,
			}
		}
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
	}
	os.Exit(0)
}

func TestServerStartup_LoadsDiskSkillsAndInjectsContext(t *testing.T) {
	skillsDir := t.TempDir()
	skillPath := filepath.Join(skillsDir, "daily_ship_sop")
	if err := os.MkdirAll(skillPath, 0755); err != nil {
		t.Fatal(err)
	}
	skillMD := "---\nname: Daily Ship SOP\ndescription: Aturan rilis harian\ncategory: publishing\n---\n\n# SOP Rilis\nSelalu sertakan ringkasan singkat dan bukti cek.\n"
	if err := os.WriteFile(filepath.Join(skillPath, "SKILL.md"), []byte(skillMD), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Environment: "testing",
		AuthSecret:  "test-auth-secret-key-cuan-32b-length",
		SkillsDir:   skillsDir,
	}
	s := NewServer(cfg, nil)
	s.agentSkillPermRepo = cuanDB.NewMemoryAgentSkillPermissionRepository()

	sk, err := s.MCPRegistry().GetSkill("daily_ship_sop")
	if err != nil {
		t.Fatalf("expected LoadDiskSkills() to auto-load daily_ship_sop at startup, got err: %v", err)
	}
	if !strings.Contains(sk.Content, "Selalu sertakan ringkasan singkat dan bukti cek.") {
		t.Fatalf("unexpected skill content: %q", sk.Content)
	}

	ctx := context.Background()
	roomID := cuanDB.GenerateUUID()
	_ = s.projectStudioRepo.CreateRoom(ctx, &cuanDB.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Disk Skill Room",
	})
	msg := &cuanDB.ProjectMessage{
		ID:         cuanDB.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Halo",
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}
	_ = s.projectStudioRepo.CreateMessage(ctx, msg)

	prompt, err := s.inboxContext(ctx, cuanDB.InboxRequest{
		RoomID:    roomID,
		MessageID: msg.ID,
		OwnerID:   "owner-1",
		AgentID:   "agent_cuan",
	})
	if err != nil {
		t.Fatalf("inboxContext failed: %v", err)
	}
	if !strings.Contains(prompt, "## Active Agent Skills") || !strings.Contains(prompt, "Selalu sertakan ringkasan singkat dan bukti cek.") {
		t.Fatalf("expected active SKILL.md content in agent_cuan context, got:\n%s", prompt)
	}
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "context:"+sk.ID, "pull"); err != nil {
		t.Fatal(err)
	}
	pullPrompt, err := s.inboxContext(ctx, cuanDB.InboxRequest{RoomID: roomID, MessageID: msg.ID, OwnerID: "owner-1", AgentID: "agent_cuan"})
	if err != nil {
		t.Fatalf("inboxContext with pull skill mode failed: %v", err)
	}
	if strings.Contains(pullPrompt, "Selalu sertakan ringkasan singkat dan bukti cek.") {
		t.Fatal("pull-mode skill body remained in the prompt snapshot")
	}

	// Disable daily_ship_sop for agent_cc and verify it is excluded from agent_cc context.
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/agents/agent_cc/skills", strings.NewReader(`{"skills":[{"skill_id":"daily_ship_sop","enabled":false}]}`))
	putReq.Header.Set("Content-Type", "application/json")
	putW := httptest.NewRecorder()
	s.router.ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT agent skills failed: %d %s", putW.Code, putW.Body.String())
	}

	promptCC, err := s.inboxContext(ctx, cuanDB.InboxRequest{
		RoomID:    roomID,
		MessageID: msg.ID,
		OwnerID:   "owner-1",
		AgentID:   "agent_cc",
	})
	if err != nil {
		t.Fatalf("inboxContext(agent_cc) failed: %v", err)
	}
	if strings.Contains(promptCC, "Selalu sertakan ringkasan singkat dan bukti cek.") {
		t.Fatalf("expected disabled skill content to be excluded from agent_cc context, got:\n%s", promptCC)
	}
}

func TestInstallIntegrationPack_Bundle_HTTPAndStdio(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/host-ssh-agent.sock")

	s := setupTestServerForAppsSkills(t)
	skillsDir := t.TempDir()
	s.mcpRegistry.SetSkillsDir(skillsDir)
	s.remoteMCPRepo = cuanDB.NewMemoryRemoteMCPConnectorRepository()

	// 1. HTTP Integration Pack bundle (SKILL.md + HTTP MCP connector)
	httpMCP := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tools" {
			if r.Header.Get("X-Pack-Key") != "integration-pack-secret" {
				http.Error(rw, "missing integration pack auth", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"tools": []mcp.ToolDefinition{
					{Name: "pack_http_ping", Description: "Ping HTTP pack"},
				},
			})
			return
		}
		http.NotFound(rw, r)
	}))
	defer httpMCP.Close()

	httpBundle := map[string]any{
		"id":          "pack_http_skill",
		"name":        "HTTP Pack",
		"description": "Bundel HTTP MCP + SKILL.md",
		"category":    "automation",
		"content":     "# Panduan HTTP Pack\nGunakan pack_http_ping untuk cek status.",
		"mcp_connector": map[string]any{
			"id":        "mcp_http_pack",
			"name":      "HTTP Pack MCP",
			"base_url":  httpMCP.URL,
			"transport": "http",
			"headers":   map[string]string{"X-Pack-Key": "integration-pack-secret"},
		},
	}
	bodyBytes, _ := json.Marshal(httpBundle)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for HTTP integration pack, got %d: %s", w.Code, w.Body.String())
	}

	var httpResp struct {
		Status string               `json:"status"`
		Skill  *mcp.Skill           `json:"skill"`
		App    *mcp.App             `json:"app"`
		Tools  []mcp.ToolDefinition `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &httpResp); err != nil {
		t.Fatal(err)
	}
	if httpResp.Skill == nil || httpResp.Skill.AppID != "mcp_http_pack" || len(httpResp.Skill.Tools) != 1 {
		t.Fatalf("unexpected skill in integration pack response: %+v", httpResp.Skill)
	}
	if httpResp.App == nil || httpResp.App.Status != "connected" || len(httpResp.Tools) != 1 {
		t.Fatalf("unexpected app/tools in integration pack response: app=%+v tools=%+v", httpResp.App, httpResp.Tools)
	}

	// Integration-pack links must survive a process restart, when only the
	// installed skill files and connector repository are available to rebuild.
	reloadedRegistry := mcp.NewRegistry()
	reloadedRegistry.SetSkillsDir(skillsDir)
	if err := reloadedRegistry.LoadDiskSkills(); err != nil {
		t.Fatalf("reload skills from disk: %v", err)
	}
	reloadedSkill, err := reloadedRegistry.GetSkill("pack_http_skill")
	if err != nil {
		t.Fatalf("load integration pack skill after restart: %v", err)
	}
	if reloadedSkill.AppID != "mcp_http_pack" || len(reloadedSkill.Tools) != 1 || reloadedSkill.Tools[0] != "pack_http_ping" {
		t.Fatalf("integration pack link did not survive reload: %+v", reloadedSkill)
	}

	// An operator can connect an MCP server independently, then install a
	// provider-neutral skill and link it without copying endpoint credentials.
	linkedBytes, _ := json.Marshal(map[string]any{
		"id":      "pack_linked_skill",
		"name":    "Linked Skill",
		"content": "# Instructions for the connected MCP tools",
		"mcp_connector": map[string]any{
			"app_id": "mcp_http_pack",
		},
	})
	linkedReq := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install", bytes.NewReader(linkedBytes))
	linkedReq.Header.Set("Content-Type", "application/json")
	linkedW := httptest.NewRecorder()
	s.router.ServeHTTP(linkedW, linkedReq)
	if linkedW.Code != http.StatusCreated {
		t.Fatalf("expected existing connector to be linked, got %d: %s", linkedW.Code, linkedW.Body.String())
	}
	linkedSkill, err := s.MCPRegistry().GetSkill("pack_linked_skill")
	if err != nil || linkedSkill.AppID != "mcp_http_pack" || len(linkedSkill.Tools) != 1 || linkedSkill.Tools[0] != "pack_http_ping" {
		t.Fatalf("unexpected linked skill state: skill=%+v err=%v", linkedSkill, err)
	}
	reloadedRegistry = mcp.NewRegistry()
	reloadedRegistry.SetSkillsDir(skillsDir)
	if err := reloadedRegistry.LoadDiskSkills(); err != nil {
		t.Fatalf("reload linked skill from disk: %v", err)
	}
	reloadedSkill, err = reloadedRegistry.GetSkill("pack_linked_skill")
	if err != nil || reloadedSkill.AppID != "mcp_http_pack" || len(reloadedSkill.Tools) != 1 || reloadedSkill.Tools[0] != "pack_http_ping" {
		t.Fatalf("existing connector link did not survive reload: skill=%+v err=%v", reloadedSkill, err)
	}
	invalidLinkBytes, _ := json.Marshal(map[string]any{
		"id":      "pack_unconnected_skill",
		"name":    "Unconnected Skill",
		"content": "# Must not attach to a disconnected app",
		"mcp_connector": map[string]any{
			"app_id": "google_gmail",
		},
	})
	invalidLinkReq := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install", bytes.NewReader(invalidLinkBytes))
	invalidLinkReq.Header.Set("Content-Type", "application/json")
	invalidLinkW := httptest.NewRecorder()
	s.router.ServeHTTP(invalidLinkW, invalidLinkReq)
	if invalidLinkW.Code != http.StatusBadRequest {
		t.Fatalf("expected disconnected connector link to be rejected, got %d: %s", invalidLinkW.Code, invalidLinkW.Body.String())
	}
	if _, err := s.MCPRegistry().GetSkill("pack_unconnected_skill"); err == nil {
		t.Fatal("skill must roll back when the selected MCP connector is not connected")
	}

	// 2. Stdio Integration Pack bundle (SKILL.md + sandboxed stdio MCP connector)
	stdioBundle := map[string]any{
		"id":       "pack_stdio_skill",
		"name":     "Stdio Pack",
		"category": "publishing",
		"content":  "# Panduan Stdio Pack\nPanggil pack_stdio_status sebelum kirim.",
		"mcp_connector": map[string]any{
			"id":        "mcp_stdio_pack",
			"name":      "Stdio Pack MCP",
			"transport": "stdio",
			"command":   os.Args[0],
			"args":      []string{"-test.run=^TestHelperProcessServerStdioMCP$"},
			"env": map[string]string{
				"GO_WANT_SERVER_STDIO_MCP_HELPER": "1",
				"PACK_SECRET":                     "top-secret-pack",
			},
		},
	}
	stdioBytes, _ := json.Marshal(stdioBundle)
	sReq := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install", bytes.NewReader(stdioBytes))
	sReq.Header.Set("Content-Type", "application/json")
	sW := httptest.NewRecorder()
	s.router.ServeHTTP(sW, sReq)
	if sW.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for Stdio integration pack, got %d: %s", sW.Code, sW.Body.String())
	}
	defer func() { _ = s.MCPRegistry().UnregisterRemoteMCP(context.Background(), "mcp_stdio_pack") }()

	// Execute stdio tool via HTTP endpoint and verify sandbox + env
	callPayload := `{"name":"pack_stdio_status","arguments":{},"agent_id":"agent_cuan"}`
	callReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/remote-tools/call", strings.NewReader(callPayload))
	callReq.Header.Set("Content-Type", "application/json")
	callW := httptest.NewRecorder()
	s.router.ServeHTTP(callW, callReq)
	if callW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from stdio tool call, got %d: %s", callW.Code, callW.Body.String())
	}
	var callRes mcp.ToolCallResponse
	if err := json.Unmarshal(callW.Body.Bytes(), &callRes); err != nil || len(callRes.Content) == 0 {
		t.Fatalf("unexpected tool call response: %s", callW.Body.String())
	}
	var envOut map[string]string
	if err := json.Unmarshal([]byte(callRes.Content[0].Text), &envOut); err != nil {
		t.Fatalf("failed to parse stdio tool output: %v", err)
	}
	if envOut["pack_secret"] != "top-secret-pack" {
		t.Fatalf("expected PACK_SECRET=top-secret-pack, got %q", envOut["pack_secret"])
	}
	if envOut["ssh_auth_sock"] != "" {
		t.Fatalf("sandbox violation: SSH_AUTH_SOCK leaked into stdio connector: %q", envOut["ssh_auth_sock"])
	}

	// 3. Rollback on invalid MCP connector
	badBundle := map[string]any{
		"id":      "pack_bad_skill",
		"name":    "Bad Pack",
		"content": "# Should roll back",
		"mcp_connector": map[string]any{
			"id":        "mcp_bad_pack",
			"transport": "stdio",
			"command":   "/nonexistent/binary-does-not-exist-cuan",
		},
	}
	badBytes, _ := json.Marshal(badBundle)
	bReq := httptest.NewRequest(http.MethodPost, "/api/v1/skills/install", bytes.NewReader(badBytes))
	bReq.Header.Set("Content-Type", "application/json")
	bW := httptest.NewRecorder()
	s.router.ServeHTTP(bW, bReq)
	if bW.Code == http.StatusCreated {
		t.Fatalf("expected failure when MCP connector fails, got 201")
	}
	if _, err := s.MCPRegistry().GetSkill("pack_bad_skill"); err == nil {
		t.Fatalf("expected pack_bad_skill to be rolled back from registry")
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "pack_bad_skill")); !os.IsNotExist(err) {
		t.Fatalf("expected pack_bad_skill directory to be rolled back from disk")
	}
}
