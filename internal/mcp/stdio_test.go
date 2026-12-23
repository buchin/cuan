package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHelperProcessStdioMCP acts as an external MCP server over stdin/stdout when
// invoked by TransportStdio tests with GO_WANT_STDIO_MCP_HELPER=1.
func TestHelperProcessStdioMCP(t *testing.T) {
	if os.Getenv("GO_WANT_STDIO_MCP_HELPER") != "1" {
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
		// Notifications have no ID and expect no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		var result any
		switch req.Method {
		case "server/discover":
			if os.Getenv("GO_MCP_MODERN") == "1" {
				result = map[string]any{"supportedVersions": []string{mcpCurrentProtocolVersion}, "capabilities": map[string]any{}}
			}
		case "initialize":
			if os.Getenv("GO_MCP_MODERN") == "1" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"error": map[string]any{"code": -32601, "message": "initialize is not available in stateless mode"},
				})
				continue
			}
			result = map[string]any{
				"protocolVersion": mcpLegacyProtocolVersion,
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]string{"name": "stdio-test-mcp", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{
				"tools": []map[string]any{
					{
						"name":        "stdio_env_audit",
						"description": "Returns subprocess environment and working directory",
						"inputSchema": map[string]any{"type": "object"},
					},
					{
						"name":        "stdio_echo",
						"description": "Echoes message argument",
						"inputSchema": map[string]any{"type": "object"},
					},
				},
			}
		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &params)
			if params.Name == "stdio_env_audit" {
				wd, _ := os.Getwd()
				secretPath := os.Getenv("MCP_SIGNING_KEY_FILE")
				secretContents, _ := os.ReadFile(secretPath)
				secretInfo, _ := os.Stat(secretPath)
				secretMode := ""
				if secretInfo != nil {
					secretMode = secretInfo.Mode().String()
				}
				audit, _ := json.Marshal(map[string]any{
					"env":                 os.Environ(),
					"cwd":                 wd,
					"secret_file_matches": string(secretContents) == "fixture-private-signing-key\n",
					"secret_file_mode":    secretMode,
					"secret_file_path":    secretPath,
				})
				result = map[string]any{
					"content": []ToolContent{{Type: "text", Text: string(audit)}},
					"isError": false,
				}
			} else {
				msg, _ := params.Arguments["message"].(string)
				result = map[string]any{
					"content": []ToolContent{{Type: "text", Text: "echo:" + msg}},
					"isError": false,
				}
			}
		}

		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
		if os.Getenv("GO_STDIO_MCP_EXIT_AFTER_CALL") == "1" && req.Method == "tools/call" {
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestClient_TransportStdio_2026StatelessLifecycle(t *testing.T) {
	t.Setenv("GO_MCP_MODERN", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := NewClient(ServerConfig{
		ID: "mcp_stdio_modern_test", Name: "Modern stdio test", Transport: TransportStdio,
		Command: os.Args[0], Args: []string{"-test.run=^TestHelperProcessStdioMCP$"},
		Env: map[string]string{"GO_WANT_STDIO_MCP_HELPER": "1", "GO_MCP_MODERN": "1"}, Timeout: 5 * time.Second,
	})
	defer client.Close()
	tools, err := client.DiscoverTools(ctx)
	if err != nil {
		t.Fatalf("DiscoverTools over modern stdio failed: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if got := client.currentProtocolVersion(); got != mcpCurrentProtocolVersion {
		t.Fatalf("negotiated protocol version = %q", got)
	}
	response, err := client.ExecuteTool(ctx, "stdio_echo", map[string]any{"message": "hello"})
	if err != nil || response.IsError || len(response.Content) != 1 || response.Content[0].Text != "echo:hello" {
		t.Fatalf("unexpected tool call result: response=%+v err=%v", response, err)
	}
}

func TestClient_TransportStdio_SandboxedAndJSONRPC(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/host-ssh-agent.sock")
	t.Setenv("SSH_AGENT_PID", "99999")
	t.Setenv("HOST_SECRET_TOKEN", "host-secret-value")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", `{"token":"secret"}`)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client := NewClient(ServerConfig{
		ID:        "mcp_stdio_test",
		Name:      "Stdio Test",
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestHelperProcessStdioMCP$"},
		Env: map[string]string{
			"GO_WANT_STDIO_MCP_HELPER": "1",
			"EXPLICIT_TOOL_KEY":        "allowed-explicit-val",
			// Even if explicitly configured, SSH agent & CUAN_TASK_* must be stripped
			"SSH_AUTH_SOCK":        "/tmp/injected-ssh.sock",
			"CUAN_TASK_EXECUTABLE": "/tmp/fake-cuan",
		},
		Timeout: 5 * time.Second,
	})
	defer client.Close()

	tools, err := client.DiscoverTools(ctx)
	if err != nil {
		t.Fatalf("DiscoverTools over TransportStdio failed: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "stdio_env_audit" {
		t.Fatalf("unexpected stdio tools: %+v", tools)
	}

	resp, err := client.ExecuteTool(ctx, "stdio_env_audit", nil)
	if err != nil {
		t.Fatalf("ExecuteTool stdio_env_audit failed: %v", err)
	}
	if resp.IsError || len(resp.Content) == 0 {
		t.Fatalf("unexpected tool response: %+v", resp)
	}

	var audit struct {
		Env []string `json:"env"`
		Cwd string   `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(resp.Content[0].Text), &audit); err != nil {
		t.Fatalf("failed to decode env audit: %v", err)
	}

	envMap := make(map[string]string)
	for _, entry := range audit.Env {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			envMap[k] = v
		}
	}

	for _, forbidden := range []string{"SSH_AUTH_SOCK", "SSH_AGENT_PID", "HOST_SECRET_TOKEN", "CUAN_TASK_CAPABILITY_JSON", "CUAN_TASK_EXECUTABLE"} {
		if val, exists := envMap[forbidden]; exists {
			t.Fatalf("sandbox violation: subprocess inherited %s=%q", forbidden, val)
		}
	}
	if envMap["EXPLICIT_TOOL_KEY"] != "allowed-explicit-val" {
		t.Fatalf("expected EXPLICIT_TOOL_KEY in subprocess env, got %q", envMap["EXPLICIT_TOOL_KEY"])
	}
	if hostHome := os.Getenv("HOME"); hostHome != "" && envMap["HOME"] == hostHome {
		t.Fatalf("sandbox violation: subprocess inherited host HOME %q", hostHome)
	}
	if envMap["HOME"] == "" || audit.Cwd != envMap["HOME"] {
		t.Fatalf("expected isolated HOME and cwd to match, got HOME=%q cwd=%q", envMap["HOME"], audit.Cwd)
	}

	echoResp, err := client.ExecuteTool(ctx, "stdio_echo", map[string]any{"message": "hello-stdio"})
	if err != nil {
		t.Fatalf("ExecuteTool stdio_echo failed: %v", err)
	}
	if len(echoResp.Content) == 0 || echoResp.Content[0].Text != "echo:hello-stdio" {
		t.Fatalf("unexpected echo response: %+v", echoResp)
	}
}

func TestClient_TransportStdio_MaterializesPrivateCredentialFileAndRemovesIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := NewClient(ServerConfig{
		ID: "mcp_stdio_secret_file_test", Name: "Stdio secret file test", Transport: TransportStdio,
		Command: os.Args[0], Args: []string{"-test.run=^TestHelperProcessStdioMCP$"},
		Env:         map[string]string{"GO_WANT_STDIO_MCP_HELPER": "1"},
		SecretFiles: map[string]string{"MCP_SIGNING_KEY_FILE": "fixture-private-signing-key\n"},
	})
	response, err := client.ExecuteTool(ctx, "stdio_env_audit", nil)
	if err != nil || response.IsError || len(response.Content) == 0 {
		t.Fatalf("private credential file call failed: response=%+v err=%v", response, err)
	}
	var audit struct {
		Env               []string `json:"env"`
		SecretFileMatches bool     `json:"secret_file_matches"`
		SecretFileMode    string   `json:"secret_file_mode"`
		SecretFilePath    string   `json:"secret_file_path"`
	}
	if err := json.Unmarshal([]byte(response.Content[0].Text), &audit); err != nil {
		t.Fatalf("decode stdio audit: %v", err)
	}
	if !audit.SecretFileMatches || audit.SecretFileMode != "-rw-------" {
		t.Fatalf("private credential file contents or permissions are wrong: matches=%v mode=%q", audit.SecretFileMatches, audit.SecretFileMode)
	}
	if audit.SecretFilePath == "" || !strings.HasPrefix(audit.SecretFilePath, filepath.Join(os.TempDir(), "cuan-mcp-stdio-")) {
		t.Fatalf("private credential file escaped its isolated process home: %q", audit.SecretFilePath)
	}
	for _, entry := range audit.Env {
		if strings.Contains(entry, "fixture-private-signing-key") {
			t.Fatal("private file contents were copied into the child environment")
		}
	}
	client.Close()
	if _, err := os.Stat(audit.SecretFilePath); !os.IsNotExist(err) {
		t.Fatalf("private credential file should be removed when the MCP process closes, stat err=%v", err)
	}
}

func TestClient_TransportStdio_RemovesCredentialFileWhenChildExits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := NewClient(ServerConfig{
		ID: "mcp_stdio_secret_file_exit_test", Name: "Stdio secret file exit test", Transport: TransportStdio,
		Command: os.Args[0], Args: []string{"-test.run=^TestHelperProcessStdioMCP$"},
		Env:         map[string]string{"GO_WANT_STDIO_MCP_HELPER": "1", "GO_STDIO_MCP_EXIT_AFTER_CALL": "1"},
		SecretFiles: map[string]string{"MCP_SIGNING_KEY_FILE": "fixture-private-signing-key\n"},
	})
	defer client.Close()
	response, err := client.ExecuteTool(ctx, "stdio_env_audit", nil)
	if err != nil || response.IsError || len(response.Content) == 0 {
		t.Fatalf("private credential file call failed: response=%+v err=%v", response, err)
	}
	var audit struct {
		SecretFileMatches bool   `json:"secret_file_matches"`
		SecretFilePath    string `json:"secret_file_path"`
	}
	if err := json.Unmarshal([]byte(response.Content[0].Text), &audit); err != nil {
		t.Fatalf("decode stdio audit: %v", err)
	}
	if !audit.SecretFileMatches || audit.SecretFilePath == "" {
		t.Fatalf("child did not receive the private file: %+v", audit)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(audit.SecretFilePath); os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("private credential file remained after its MCP process exited: %q", audit.SecretFilePath)
}

func TestRegistry_RegisterStdioMCP_And_ActiveDiskSkills(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()
	skillDir := filepath.Join(tempDir, "disk_skill_alpha")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	skillMD := "---\nname: Disk Skill Alpha\ndescription: Loaded from disk\ncategory: ops\n---\n\n# Alpha SOP\nAlways verify before publishing.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMD), 0644); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	reg.SetSkillsDir(tempDir)
	if err := reg.LoadDiskSkills(); err != nil {
		t.Fatalf("LoadDiskSkills failed: %v", err)
	}

	active := reg.ActiveSkillsForAgent("agent_cuan")
	foundDisk := false
	for _, sk := range active {
		if sk.ID == "disk_skill_alpha" && strings.Contains(sk.Content, "Always verify before publishing.") {
			foundDisk = true
		}
	}
	if !foundDisk {
		t.Fatalf("expected disk_skill_alpha in ActiveSkillsForAgent(agent_cuan), got %+v", active)
	}

	if err := reg.ToggleAgentSkill("agent_cc", "disk_skill_alpha", false); err != nil {
		t.Fatalf("ToggleAgentSkill failed: %v", err)
	}
	for _, sk := range reg.ActiveSkillsForAgent("agent_cc") {
		if sk.ID == "disk_skill_alpha" {
			t.Fatalf("expected disk_skill_alpha to be excluded for agent_cc after disable")
		}
	}

	app, tools, err := reg.RegisterRemoteMCP(ctx, ServerConfig{
		ID:        "mcp_stdio_reg",
		Name:      "Stdio Registry Connector",
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestHelperProcessStdioMCP$"},
		Env:       map[string]string{"GO_WANT_STDIO_MCP_HELPER": "1"},
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("RegisterRemoteMCP(stdio) failed: %v", err)
	}
	defer func() { _ = reg.UnregisterRemoteMCP(ctx, app.ID) }()

	if app.Transport != "stdio" || len(tools) != 2 {
		t.Fatalf("unexpected stdio app/tools: app=%+v tools=%+v", app, tools)
	}
	callResp, err := reg.ExecuteRemoteMCPToolForAgent(ctx, "agent_cuan", "stdio_echo", map[string]any{"message": "via-registry"})
	if err != nil || len(callResp.Content) == 0 || callResp.Content[0].Text != "echo:via-registry" {
		t.Fatalf("ExecuteRemoteMCPToolForAgent(stdio) failed: resp=%+v err=%v", callResp, err)
	}
}
