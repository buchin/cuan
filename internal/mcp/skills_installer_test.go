package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestValidateStdioSecretFiles(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		files map[string]string
		want  string
	}{
		{name: "valid key file", files: map[string]string{"SIGNING_KEY_FILE": "private-key\n"}},
		{name: "invalid env name", files: map[string]string{"9KEY": "private-key"}, want: "valid environment variable name"},
		{name: "reserved home", files: map[string]string{"home": "private-key"}, want: "reserved"},
		{name: "task env is reserved", files: map[string]string{"CUAN_TASK_KEY_FILE": "private-key"}, want: "reserved"},
		{name: "plain env collision", env: map[string]string{"SIGNING_KEY_FILE": "already-set"}, files: map[string]string{"SIGNING_KEY_FILE": "private-key"}, want: "both a plain value"},
		{name: "empty content", files: map[string]string{"SIGNING_KEY_FILE": ""}, want: "cannot be empty"},
		{name: "individual size limit", files: map[string]string{"SIGNING_KEY_FILE": strings.Repeat("x", maxStdioSecretFileBytes+1)}, want: "exceeds"},
		{name: "total size limit", files: map[string]string{"FIRST_FILE": strings.Repeat("x", maxStdioSecretFileBytes), "SECOND_FILE": strings.Repeat("y", maxStdioSecretFileBytes), "THIRD_FILE": strings.Repeat("z", maxStdioSecretFileBytes), "FOURTH_FILE": strings.Repeat("w", maxStdioSecretFileBytes), "FIFTH_FILE": strings.Repeat("v", maxStdioSecretFileBytes), "SIXTH_FILE": strings.Repeat("u", maxStdioSecretFileBytes), "SEVENTH_FILE": strings.Repeat("t", maxStdioSecretFileBytes), "EIGHTH_FILE": strings.Repeat("s", maxStdioSecretFileBytes), "NINTH_FILE": strings.Repeat("r", maxStdioSecretFileBytes)}, want: "total limit"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateStdioSecretFiles(tc.env, tc.files)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("valid private file config rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected validation error containing %q, got %v", tc.want, err)
			}
		})
	}

	tooMany := make(map[string]string, maxStdioSecretFiles+1)
	for i := 0; i <= maxStdioSecretFiles; i++ {
		tooMany["KEY_FILE_"+strconv.Itoa(i)] = "x"
	}
	if err := validateStdioSecretFiles(nil, tooMany); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("expected file count limit error, got %v", err)
	}
}

func TestNormalizeRemoteMCPConfigRejectsSecretFilesForRemoteTransports(t *testing.T) {
	for _, transport := range []TransportType{TransportHTTP, TransportSSE} {
		t.Run(string(transport), func(t *testing.T) {
			_, err := normalizeRemoteMCPConfig(ServerConfig{
				ID: "remote", Name: "Remote", BaseURL: "https://mcp.example.test", Transport: transport,
				SecretFiles: map[string]string{"SIGNING_KEY_FILE": "private-key"},
			})
			if err == nil || !strings.Contains(err.Error(), "only supported for local stdio") {
				t.Fatalf("expected remote secret-file rejection, got %v", err)
			}
		})
	}
}

func TestParseSkillMarkdown(t *testing.T) {
	raw := `---
name: Shopee CS Expert
description: Ahli membalas chat customer shopee dengan ramah.
category: customer_service
icon: message-square
tools:
  - shopee_send_chat
  - shopee_check_order
---

# Shopee CS Instructions

1. Selalu awali dengan sapaan ramah.
2. Cek status order sebelum menjawab komplain.
`
	meta, body := parseSkillMarkdown(raw)
	if meta["name"] != "Shopee CS Expert" {
		t.Fatalf("expected name 'Shopee CS Expert', got: %v", meta["name"])
	}
	if meta["description"] != "Ahli membalas chat customer shopee dengan ramah." {
		t.Fatalf("unexpected description: %v", meta["description"])
	}
	if meta["category"] != "customer_service" {
		t.Fatalf("unexpected category: %v", meta["category"])
	}
	tools, ok := meta["tools"].([]string)
	if !ok || len(tools) != 2 || tools[0] != "shopee_send_chat" || tools[1] != "shopee_check_order" {
		t.Fatalf("unexpected tools parsed: %v", meta["tools"])
	}
	if !strings.Contains(body, "# Shopee CS Instructions") {
		t.Fatalf("unexpected body: %s", body)
	}

	// Without frontmatter
	noFm := "# My Custom Prompt\nLakukan analisa mendalam."
	meta2, body2 := parseSkillMarkdown(noFm)
	if meta2["name"] != "My Custom Prompt" {
		t.Fatalf("expected name from heading: %v", meta2["name"])
	}
	if body2 != noFm {
		t.Fatalf("unexpected body: %s", body2)
	}
}

func TestInstallAndUninstallSkill(t *testing.T) {
	ctx := context.Background()
	reg := NewRegistry()
	tempDir := t.TempDir()
	reg.SetSkillsDir(tempDir)

	// Install skill from content
	skill, err := reg.InstallSkillFromContent(
		ctx,
		"skill_test",
		"Test Skill",
		"Deskripsi test skill",
		"testing",
		"# Body content",
		[]string{"agent_cuan"},
	)
	if err != nil {
		t.Fatalf("failed to install skill: %v", err)
	}
	if skill.ID != "skill_test" || skill.Name != "Test Skill" {
		t.Fatalf("unexpected skill returned: %+v", skill)
	}

	// Check file written to disk
	expectedFile := filepath.Join(tempDir, "skill_test", "SKILL.md")
	data, err := os.ReadFile(expectedFile)
	if err != nil || !strings.Contains(string(data), "Test Skill") {
		t.Fatalf("expected SKILL.md written to %s, err: %v", expectedFile, err)
	}

	// Check agent binding
	bindings, err := reg.GetAgentSkills("agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range bindings {
		if b.SkillID == "skill_test" && b.Enabled {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected skill_test to be enabled for agent_cuan")
	}

	// Uninstall skill
	if err := reg.UninstallSkill(ctx, "skill_test"); err != nil {
		t.Fatalf("failed to uninstall skill: %v", err)
	}
	if _, err := reg.GetSkill("skill_test"); err == nil {
		t.Fatal("expected skill to be deleted from registry")
	}
	if _, err := os.Stat(filepath.Join(tempDir, "skill_test")); !os.IsNotExist(err) {
		t.Fatal("expected skill directory to be deleted from disk")
	}
}

func TestRegisterRemoteMCP(t *testing.T) {
	ctx := context.Background()

	// Mock remote MCP server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{
				"tools": []ToolDefinition{
					{
						Name:        "remote_ping",
						Description: "Ping remote server",
					},
					{
						Name:        "remote_send_message",
						Description: "Send message via remote provider",
					},
				},
			})
			return
		}
		if r.URL.Path == "/mcp/tools/call" && r.Method == http.MethodPost {
			var req ToolCallRequest
			json.NewDecoder(r.Body).Decode(&req)
			json.NewEncoder(w).Encode(ToolCallResponse{
				IsError: false,
				Content: []ToolContent{
					{Type: "text", Text: "Pong from remote server for tool " + req.ToolName},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)
	cfg := ServerConfig{
		ID:        "mock_tebar",
		Name:      "Mock Tebar Service",
		BaseURL:   server.URL,
		Transport: TransportHTTP,
	}

	app, tools, err := reg.RegisterRemoteMCP(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to register remote MCP: %v", err)
	}
	if app.ID != "mock_tebar" || len(tools) != 2 {
		t.Fatalf("unexpected app or tools: %+v, tools: %v", app, tools)
	}

	// Execute discovered tool via registry
	resp, err := reg.ExecuteTool(ctx, "remote_ping", map[string]any{"foo": "bar"})
	if err != nil {
		t.Fatalf("failed to execute remote tool: %v", err)
	}
	if resp.IsError || len(resp.Content) == 0 || !strings.Contains(resp.Content[0].Text, "Pong from remote") {
		t.Fatalf("unexpected tool response: %+v", resp)
	}

	// Companion skill exists
	compSkill, err := reg.GetSkill("skill_mock_tebar")
	if err != nil || len(compSkill.Tools) != 2 {
		t.Fatalf("companion skill missing or invalid: %+v, err: %v", compSkill, err)
	}

	// Unregister
	if err := reg.UnregisterRemoteMCP(ctx, "mock_tebar"); err != nil {
		t.Fatalf("failed to unregister remote MCP: %v", err)
	}
	if _, err := reg.GetApp("mock_tebar"); err == nil {
		t.Fatal("expected app to be deleted")
	}
	if _, err := reg.ExecuteTool(ctx, "remote_ping", nil); err == nil {
		t.Fatal("expected remote tool to be unregistered")
	}
}

func TestRemoteMCPProjectScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/mcp/tools" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tools": []ToolDefinition{{Name: "read_project"}}})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/mcp/tools/call" {
			_ = json.NewEncoder(w).Encode(ToolCallResponse{Content: []ToolContent{{Type: "text", Text: "ok"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)
	if _, _, err := reg.RegisterRemoteMCP(context.Background(), ServerConfig{
		ID: "project-dojo", ProjectID: "dojo-1", Name: "Project Tools", BaseURL: server.URL, Transport: TransportHTTP,
	}); err != nil {
		t.Fatalf("register connector: %v", err)
	}
	if _, _, err := reg.RegisterRemoteMCP(context.Background(), ServerConfig{
		ID: "project-other", ProjectID: "dojo-2", Name: "Project Tools", BaseURL: server.URL, Transport: TransportHTTP,
	}); err != nil {
		t.Fatalf("register second project connector: %v", err)
	}

	otherTools := reg.ListRemoteMCPToolsForAgentInProject("agent_cuan", "dojo-2")
	if len(otherTools) != 1 || otherTools[0].AppID != "project-other" {
		t.Fatalf("second project's connector scope is incorrect: %+v", otherTools)
	}
	tools := reg.ListRemoteMCPToolsForAgentInProject("agent_cuan", "dojo-1")
	if len(tools) != 1 || tools[0].AppID != "project-dojo" {
		t.Fatalf("connector missing in assigned project: %+v", tools)
	}
	if _, err := reg.ExecuteRemoteMCPToolForAgentInProject(context.Background(), "agent_cuan", "dojo-3", tools[0].Name, nil); err == nil {
		t.Fatal("tool call from another project unexpectedly succeeded")
	}
	if _, err := reg.ExecuteRemoteMCPToolForAgentInProject(context.Background(), "agent_cuan", "dojo-1", tools[0].Name, nil); err != nil {
		t.Fatalf("tool call in assigned project failed: %v", err)
	}
	if _, err := reg.ExecuteRemoteMCPToolForAgentInProject(context.Background(), "agent_cuan", "dojo-2", otherTools[0].Name, nil); err != nil {
		t.Fatalf("tool call in second assigned project failed: %v", err)
	}

	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal provider detail", http.StatusServiceUnavailable)
	}))
	defer offline.Close()
	if _, _, err := reg.RestoreRemoteMCP(context.Background(), ServerConfig{
		ID: "project-dojo", ProjectID: "dojo-1", Name: "Project Tools", BaseURL: offline.URL, Transport: TransportHTTP, Enabled: true,
	}); err == nil {
		t.Fatal("fixture provider unexpectedly restored")
	}
	failed := reg.DiscoverRemoteMCPToolsForAgentInProject("agent_cuan", "dojo-1")
	if len(failed.Tools) != 0 || len(failed.Warnings) != 1 || failed.Warnings[0].ConnectorID != "project-dojo" ||
		strings.Contains(failed.Warnings[0].Message, "internal provider detail") {
		t.Fatalf("expected a scoped warning without provider detail: %+v", failed)
	}
	healthy := reg.DiscoverRemoteMCPToolsForAgentInProject("agent_cuan", "dojo-2")
	if len(healthy.Tools) != 1 || len(healthy.Warnings) != 0 {
		t.Fatalf("unrelated project should still expose only its own tool: %+v", healthy)
	}
	denied := reg.DiscoverRemoteMCPToolsForAgentInProject("unbound-agent", "dojo-1")
	if len(denied.Tools) != 0 || len(denied.Warnings) != 0 {
		t.Fatalf("agent without a binding learned about the connector: %+v", denied)
	}
}

func TestUnregisterRemoteMCPDetachesCommunitySkills(t *testing.T) {
	ctx := context.Background()
	skillsDir := t.TempDir()
	skillDir := filepath.Join(skillsDir, "community_skill")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	skillMarkdown := `---
name: Community Skill
description: Uses a connected MCP when available.
tools:
  - native_tool
---

Instructions stay installed when the connector is removed.
`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMarkdown), 0644); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/mcp/tools" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tools": []ToolDefinition{{Name: "mcp_tool"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)
	reg.SetSkillsDir(skillsDir)
	if err := reg.LoadDiskSkills(); err != nil {
		t.Fatalf("load community skill: %v", err)
	}
	if _, _, err := reg.RegisterRemoteMCP(ctx, ServerConfig{
		ID: "community-mcp", Name: "Community MCP", BaseURL: server.URL, Transport: TransportHTTP,
	}); err != nil {
		t.Fatalf("register connector: %v", err)
	}
	if err := reg.AttachSkillApp("community_skill", "community-mcp", []string{"mcp_tool"}); err != nil {
		t.Fatalf("attach skill: %v", err)
	}
	if err := reg.UnregisterRemoteMCP(ctx, "community-mcp"); err != nil {
		t.Fatalf("unregister connector: %v", err)
	}

	skill, err := reg.GetSkill("community_skill")
	if err != nil || skill.AppID != "" || len(skill.Tools) != 1 || skill.Tools[0] != "native_tool" {
		t.Fatalf("community skill should remain installed and detached: skill=%+v err=%v", skill, err)
	}

	restarted := NewRegistry()
	restarted.SetSkillsDir(skillsDir)
	if err := restarted.LoadDiskSkills(); err != nil {
		t.Fatalf("reload detached skill after restart: %v", err)
	}
	reloaded, err := restarted.GetSkill("community_skill")
	if err != nil || reloaded.AppID != "" || len(reloaded.Tools) != 1 || reloaded.Tools[0] != "native_tool" {
		t.Fatalf("restart should preserve detached skill metadata: skill=%+v err=%v", reloaded, err)
	}
}

func TestLinkedCommunitySkillDoesNotExposeConnectorPermissions(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/mcp/tools" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tools": []ToolDefinition{{Name: "read_data"}, {Name: "write_data"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)
	app, _, err := reg.RegisterRemoteMCP(ctx, ServerConfig{
		ID: "permission-mcp", Name: "Permission MCP", BaseURL: server.URL, Transport: TransportHTTP,
	})
	if err != nil {
		t.Fatalf("register connector: %v", err)
	}
	if _, err := reg.InstallSkillFromContent(ctx, "community_workflow", "Community Workflow", "Instructions for using the connector", "custom", "Use available tools to complete the workflow.", []string{"agent_cuan"}); err != nil {
		t.Fatalf("install community skill: %v", err)
	}
	if err := reg.AttachSkillApp("community_workflow", app.ID, app.Capabilities); err != nil {
		t.Fatalf("attach community skill: %v", err)
	}

	views, err := reg.GetAgentSkills("agent_cuan")
	if err != nil {
		t.Fatalf("list agent skills: %v", err)
	}
	for _, view := range views {
		if view.SkillID == "community_workflow" && (view.RemoteMCP || len(view.ToolPermissions) != 0) {
			t.Fatalf("linked community skill must not present connector permission controls: %+v", view)
		}
		if view.SkillID == GoogleWorkspaceSkillID(app.ID) && (!view.RemoteMCP || len(view.ToolPermissions) != 2) {
			t.Fatalf("connector skill must own the MCP permission controls: %+v", view)
		}
	}

	communityAllowed := []string{"read_data"}
	if _, err := reg.UpdateAgentSkills("agent_cuan", []AgentSkillInput{{SkillID: "community_workflow", Enabled: true, AllowedTools: &communityAllowed}}); err == nil {
		t.Fatal("expected linked community skill tool permission update to be rejected")
	}
	connectorAllowed := []string{"read_data"}
	if _, err := reg.UpdateAgentSkills("agent_cuan", []AgentSkillInput{{SkillID: GoogleWorkspaceSkillID(app.ID), Enabled: true, AllowedTools: &connectorAllowed}}); err != nil {
		t.Fatalf("set connector tool permissions: %v", err)
	}
	if allowed, known := reg.IsRemoteMCPToolAllowedForAgent("agent_cuan", "write_data"); !known || allowed {
		t.Fatalf("connector permission must be enforced by runtime, got allowed=%v known=%v", allowed, known)
	}
}

func TestRemoteMCPWithoutToolsIsNotMarkedConnected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"tools": []ToolDefinition{}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	ctx := context.Background()
	cfg := ServerConfig{ID: "empty_mcp", Name: "Empty MCP", BaseURL: server.URL, Transport: TransportHTTP, Enabled: true}

	registerRegistry := NewRegistry()
	registerRegistry.SetAllowPrivateRemoteMCP(true)
	if app, tools, err := registerRegistry.RegisterRemoteMCP(ctx, cfg); err == nil || app != nil || len(tools) != 0 || !strings.Contains(err.Error(), "no executable tools") {
		t.Fatalf("registration must reject a connector without callable tools: app=%+v tools=%v err=%v", app, tools, err)
	}
	if _, err := registerRegistry.GetApp(cfg.ID); err == nil {
		t.Fatal("a rejected connector must not remain registered as connected")
	}

	restoreRegistry := NewRegistry()
	restoreRegistry.SetAllowPrivateRemoteMCP(true)
	app, tools, err := restoreRegistry.RestoreRemoteMCP(ctx, cfg)
	if err == nil || app == nil || app.Status != "error" || !strings.Contains(app.Error, "no executable tools") || len(tools) != 0 {
		t.Fatalf("restored connector without callable tools must be reported as error: app=%+v tools=%v err=%v", app, tools, err)
	}
}

func TestRemoteMCPConnectsWhenOnlyContextIsAvailable(t *testing.T) {
	for _, tc := range []struct {
		name        string
		toolListing bool
		oauth       bool
		legacy      bool
	}{
		{name: "resource"},
		{name: "prompt", toolListing: true},
		{name: "template", oauth: true},
		{name: "legacy resource", legacy: true},
		{name: "empty", toolListing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.legacy && r.Method == http.MethodGet && r.URL.Path == "/mcp/tools" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"tools":[]}`))
					return
				}
				if tc.oauth && r.Header.Get("Authorization") != "Bearer fixture-context-token" {
					http.Error(w, "missing OAuth token", http.StatusUnauthorized)
					return
				}
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params struct {
						ProtocolVersion string `json:"protocolVersion"`
					} `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("decode MCP request: %v", err)
					return
				}
				var result any
				switch req.Method {
				case "initialize":
					result = map[string]any{"protocolVersion": req.Params.ProtocolVersion, "capabilities": map[string]any{"resources": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1.0"}}
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
					return
				case "server/discover":
					result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{}}
				case "tools/list":
					if tc.legacy {
						http.NotFound(w, r)
						return
					}
					if tc.toolListing {
						result = map[string]any{"tools": []any{}}
					}
				case "resources/list":
					if tc.name == "resource" || tc.legacy {
						result = map[string]any{"resources": []map[string]any{{"name": "Notes", "uri": "notes://project/current"}}}
					}
				case "resources/read":
					result = map[string]any{"contents": []map[string]any{{"uri": "notes://project/current", "text": "fixture notes"}}}
				case "resources/templates/list":
					if tc.name == "template" {
						result = map[string]any{"resourceTemplates": []map[string]any{{"name": "Project notes", "uriTemplate": "notes://project/{id}"}}}
					}
				case "prompts/list":
					if tc.name == "prompt" {
						result = map[string]any{"prompts": []map[string]any{{"name": "summarize"}}}
					}
				}
				response := map[string]any{"jsonrpc": "2.0", "id": req.ID}
				if result == nil {
					response["error"] = map[string]any{"code": -32601, "message": "Method not found"}
				} else {
					response["result"] = result
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer server.Close()

			ctx := context.Background()
			baseURL := server.URL + "/mcp"
			if tc.legacy {
				baseURL = server.URL
			}
			cfg := ServerConfig{ID: "mcp_context_fixture", Name: "Context fixture", ProjectID: "project-context", BaseURL: baseURL, Transport: TransportHTTP, Enabled: true}
			if tc.oauth {
				cfg.OAuthHandler = &fixtureOAuthHandler{token: "fixture-context-token"}
			}
			for _, operation := range []struct {
				name string
				run  func(*Registry, context.Context, ServerConfig) (*App, []ToolDefinition, error)
			}{
				{"register", (*Registry).RegisterRemoteMCP},
				{"restore", (*Registry).RestoreRemoteMCP},
			} {
				t.Run(operation.name, func(t *testing.T) {
					registry := NewRegistry()
					registry.SetAllowPrivateRemoteMCP(true)
					app, tools, err := operation.run(registry, ctx, cfg)
					if tc.name == "empty" {
						if err == nil || (app != nil && app.Status == "connected") {
							t.Fatalf("empty connector was accepted: app=%+v err=%v", app, err)
						}
						return
					}
					if err != nil || app == nil || app.Status != "connected" || len(tools) != 0 || len(app.Capabilities) != 0 {
						t.Fatalf("context-only connector did not connect: app=%+v tools=%v err=%v", app, tools, err)
					}
					discover := func(project string) int {
						result := registry.ListRemoteMCPContextForAgentInProject(ctx, "agent_cuan", project, RemoteMCPAllContext)
						return len(result.Resources) + len(result.ResourceTemplates) + len(result.Prompts)
					}
					if discover(cfg.ProjectID) != 1 || discover("another-project") != 0 {
						t.Fatal("context was unavailable in its project or leaked to another project")
					}
					if tc.name == "resource" || tc.legacy {
						contextResult := registry.ListRemoteMCPContextForAgentInProject(ctx, "agent_cuan", cfg.ProjectID, RemoteMCPResources)
						uri := contextResult.Resources[0]["uri"].(string)
						result, readErr := registry.ReadRemoteMCPResourceForAgentInProject(ctx, "agent_cuan", cfg.ProjectID, uri)
						if readErr != nil || result["contents"].([]any)[0].(map[string]any)["text"] != "fixture notes" {
							t.Fatalf("context resource could not be read after connection: result=%v err=%v", result, readErr)
						}
					}
					if err := registry.ToggleAgentSkill("agent_cuan", "skill_"+app.ID, false); err != nil {
						t.Fatal(err)
					}
					if discover(cfg.ProjectID) != 0 {
						t.Fatal("context was still exposed after the agent permission was disabled")
					}
				})
			}
		})
	}
}

func TestRestoreRemoteMCP(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tools": []ToolDefinition{
					{Name: "tebar_ping", Description: "Ping"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)

	// 1. Reachable enabled connector restores as connected
	app, tools, err := reg.RestoreRemoteMCP(ctx, ServerConfig{
		ID:        "mcp_tebar",
		Name:      "Tebar",
		BaseURL:   server.URL,
		Transport: TransportHTTP,
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("expected reachable restore to succeed, got %v", err)
	}
	if app.Status != "connected" || len(tools) != 1 {
		t.Fatalf("unexpected restored app: %+v, tools: %+v", app, tools)
	}

	// 2. Unreachable enabled connector records error status without omitting app
	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	badURL := badServer.URL
	badServer.Close()

	errApp, _, restoreErr := reg.RestoreRemoteMCP(ctx, ServerConfig{
		ID:        "mcp_offline",
		Name:      "Offline MCP",
		BaseURL:   badURL,
		Transport: TransportHTTP,
		Enabled:   true,
	})
	if restoreErr == nil {
		t.Fatal("expected error for unreachable server")
	}
	if errApp == nil || errApp.Status != "error" || errApp.Error == "" {
		t.Fatalf("expected app with status=error and error message, got %+v", errApp)
	}
	if _, err := reg.GetApp("mcp_offline"); err != nil {
		t.Fatalf("expected offline app to still be listed in registry: %v", err)
	}
	if err := reg.UnregisterRemoteMCP(ctx, "mcp_offline"); err != nil {
		t.Fatalf("expected UnregisterRemoteMCP to remove error app: %v", err)
	}

	// 3. Disabled connector restores as disconnected without dialing
	disApp, _, disErr := reg.RestoreRemoteMCP(ctx, ServerConfig{
		ID:        "mcp_disabled",
		Name:      "Disabled MCP",
		BaseURL:   badURL,
		Transport: TransportHTTP,
		Enabled:   false,
	})
	if disErr != nil {
		t.Fatalf("expected disabled restore not to fail, got %v", disErr)
	}
	if disApp.Status != "disconnected" {
		t.Fatalf("expected status=disconnected, got %+v", disApp)
	}
}

func TestRegisterRemoteMCP_UniqueIDAndActiveTools(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tools": []ToolDefinition{{Name: "tebar_ping", Description: "Ping"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)

	app1, _, err := reg.RegisterRemoteMCP(ctx, ServerConfig{Name: "Tebar", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("first RegisterRemoteMCP failed: %v", err)
	}
	app2, _, err := reg.RegisterRemoteMCP(ctx, ServerConfig{Name: "Tebar", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("second RegisterRemoteMCP failed: %v", err)
	}
	if app1.ID == app2.ID {
		t.Fatalf("expected unique IDs for distinct connectors, both got %q", app1.ID)
	}
	if tools := reg.ListRemoteMCPTools(); len(tools) != 1 || tools[0].Name != "tebar_ping" {
		t.Fatalf("expected active remote tools, got %+v", tools)
	}
	if _, err := reg.DisconnectApp(app1.ID); err != nil {
		t.Fatalf("DisconnectApp app1 failed: %v", err)
	}
	if _, err := reg.DisconnectApp(app2.ID); err != nil {
		t.Fatalf("DisconnectApp app2 failed: %v", err)
	}
	if tools := reg.ListRemoteMCPTools(); len(tools) != 0 {
		t.Fatalf("expected 0 active remote tools after disconnect, got %+v", tools)
	}
}

func TestRemoteMCP_ConnectorIdentityNamespacingAndCollisionIsolation(t *testing.T) {
	ctx := context.Background()
	var srv1Calls, srv2Calls []string
	newConnectorSrv := func(calls *[]string, tag string, toolDefs []ToolDefinition) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mcp/tools" && r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"tools": toolDefs})
				return
			}
			if r.URL.Path == "/mcp/tools/call" && r.Method == http.MethodPost {
				var req struct {
					Name string `json:"name"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				*calls = append(*calls, req.Name)
				_ = json.NewEncoder(w).Encode(ToolCallResponse{
					Content: []ToolContent{{Type: "text", Text: tag + ":" + req.Name}},
				})
				return
			}
			http.NotFound(w, r)
		}))
	}

	tebarSrv := newConnectorSrv(&srv1Calls, "tebar", []ToolDefinition{
		{Name: "list_accounts", Description: "List social accounts"},
		{Name: "create_post", Description: "Publish a social post"},
		{Name: "list_apps", Description: "List connector apps"},
		{Name: "tebar_ping", Description: "Ping Tebar"},
	})
	defer tebarSrv.Close()

	bufferSrv := newConnectorSrv(&srv2Calls, "buffer", []ToolDefinition{
		{Name: "list_accounts", Description: "List Buffer accounts"},
		{Name: "create_post", Description: "Publish Buffer post"},
	})
	defer bufferSrv.Close()

	reg := NewRegistry()
	reg.SetAllowPrivateRemoteMCP(true)

	if _, _, err := reg.RegisterRemoteMCP(ctx, ServerConfig{
		ID:        "tebar-http",
		Name:      "Tebar",
		BaseURL:   tebarSrv.URL,
		Transport: TransportHTTP,
	}); err != nil {
		t.Fatalf("RegisterRemoteMCP(tebar-http) failed: %v", err)
	}
	if _, _, err := reg.RegisterRemoteMCP(ctx, ServerConfig{
		ID:        "buffer-http",
		Name:      "Buffer",
		BaseURL:   bufferSrv.URL,
		Transport: TransportHTTP,
	}); err != nil {
		t.Fatalf("RegisterRemoteMCP(buffer-http) failed: %v", err)
	}

	tools := reg.ListRemoteMCPToolsForAgent("agent_cuan")
	byName := make(map[string]ToolDefinition, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}

	for _, want := range []string{"tebar__list_accounts", "tebar__create_post", "tebar__list_apps", "tebar_ping", "buffer__list_accounts", "buffer__create_post"} {
		if _, ok := byName[want]; !ok {
			t.Fatalf("expected exposed remote tool %q, got %+v", want, tools)
		}
	}
	if got := byName["tebar__create_post"]; got.AppID != "tebar-http" || got.AppName != "Tebar" || got.RemoteName != "create_post" || !strings.Contains(got.Description, "[Tebar (tebar-http)") {
		t.Fatalf("unexpected attribution metadata for tebar__create_post: %+v", got)
	}
	if got := byName["tebar_ping"]; got.AppID != "tebar-http" || got.RemoteName != "tebar_ping" || !strings.Contains(got.Description, "[Tebar (tebar-http)]") {
		t.Fatalf("unexpected attribution metadata for tebar_ping: %+v", got)
	}

	// Built-in list_apps must NOT be clobbered by Tebar's remote list_apps.
	builtInAppsResp, err := reg.ExecuteTool(ctx, "list_apps", map[string]any{})
	if err != nil || len(builtInAppsResp.Content) == 0 || !strings.Contains(builtInAppsResp.Content[0].Text, "google_sheets") {
		t.Fatalf("built-in list_apps clobbered by remote connector: resp=%+v err=%v", builtInAppsResp, err)
	}

	// Qualified execution routes cleanly to the right connector using raw tool name.
	tebarResp, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cuan", "tebar__create_post", map[string]any{"text": "hi"})
	if err != nil || len(tebarResp.Content) == 0 || tebarResp.Content[0].Text != "tebar:create_post" {
		t.Fatalf("tebar__create_post failed: resp=%+v err=%v", tebarResp, err)
	}
	bufferResp, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cuan", "buffer__create_post", map[string]any{"text": "hi"})
	if err != nil || len(bufferResp.Content) == 0 || bufferResp.Content[0].Text != "buffer:create_post" {
		t.Fatalf("buffer__create_post failed: resp=%+v err=%v", bufferResp, err)
	}
	remoteAppsResp, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cuan", "tebar__list_apps", map[string]any{})
	if err != nil || len(remoteAppsResp.Content) == 0 || remoteAppsResp.Content[0].Text != "tebar:list_apps" {
		t.Fatalf("tebar__list_apps failed: resp=%+v err=%v", remoteAppsResp, err)
	}

	// Ambiguous raw name across two connected connectors must fail clearly with qualified candidates.
	if _, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cuan", "create_post", map[string]any{}); err == nil || !strings.Contains(err.Error(), "tebar__create_post") || !strings.Contains(err.Error(), "buffer__create_post") {
		t.Fatalf("expected ambiguity error with qualified names, got: %v", err)
	}

	// Unregistering Buffer makes raw create_post unambiguous and keeps built-in list_apps intact.
	if err := reg.UnregisterRemoteMCP(ctx, "buffer-http"); err != nil {
		t.Fatalf("UnregisterRemoteMCP(buffer-http) failed: %v", err)
	}
	rawResp, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cuan", "create_post", map[string]any{})
	if err != nil || len(rawResp.Content) == 0 || rawResp.Content[0].Text != "tebar:create_post" {
		t.Fatalf("expected unambiguous raw create_post to execute on Tebar: resp=%+v err=%v", rawResp, err)
	}

	// Permission denial applies to both qualified and raw names.
	if err := reg.ToggleAgentSkill("agent_cc", "skill_tebar-http", false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tebar__create_post", "create_post"} {
		if _, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cc", name, map[string]any{}); !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("expected ErrPermissionDenied for agent_cc calling %q, got: %v", name, err)
		}
	}

	// Unregistering Tebar must not delete built-in list_apps.
	if err := reg.UnregisterRemoteMCP(ctx, "tebar-http"); err != nil {
		t.Fatalf("UnregisterRemoteMCP(tebar-http) failed: %v", err)
	}
	builtInAfter, err := reg.ExecuteTool(ctx, "list_apps", map[string]any{})
	if err != nil || !strings.Contains(builtInAfter.Content[0].Text, "google_sheets") {
		t.Fatalf("built-in list_apps removed after UnregisterRemoteMCP: resp=%+v err=%v", builtInAfter, err)
	}
}
