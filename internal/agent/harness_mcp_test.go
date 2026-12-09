package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureHarnessMCPConfig_AllHarnesses(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{
		"CUAN_API_URL":  "http://127.0.0.1:8080",
		"CUAN_AGENT_ID": "agent_cc",
	}

	// 1. CommandCode writes mcp.json + settings.json allowlist
	if err := EnsureHarnessMCPConfig("commandcode", home, "cuan", []string{"mcp"}, env); err != nil {
		t.Fatalf("commandcode EnsureHarnessMCPConfig failed: %v", err)
	}
	ccRaw, err := os.ReadFile(filepath.Join(home, ".commandcode", "mcp.json"))
	if err != nil {
		t.Fatalf("missing commandcode mcp.json: %v", err)
	}
	if !strings.Contains(string(ccRaw), `"transport": "stdio"`) || !strings.Contains(string(ccRaw), `"CUAN_AGENT_ID": "agent_cc"`) {
		t.Fatalf("unexpected commandcode mcp.json: %s", ccRaw)
	}
	ccSetRaw, err := os.ReadFile(filepath.Join(home, ".commandcode", "settings.json"))
	if err != nil {
		t.Fatalf("missing commandcode settings.json: %v", err)
	}
	if !strings.Contains(string(ccSetRaw), `"mcp__cuan-inspect__*"`) {
		t.Fatalf("missing mcp allow rule in commandcode settings.json: %s", ccSetRaw)
	}

	// 2. OpenCode preserves provider while adding mcp.servers.cuan-inspect
	if err := EnsureOpenCodeCustomConfig(home, "k", "https://router.example/v1", "deepseek", 128000, "kiro"); err != nil {
		t.Fatalf("EnsureOpenCodeCustomConfig failed: %v", err)
	}
	if err := EnsureHarnessMCPConfig(HarnessOpenCode, home, "cuan", []string{"mcp"}, env); err != nil {
		t.Fatalf("opencode EnsureHarnessMCPConfig failed: %v", err)
	}
	ocRaw, err := os.ReadFile(OpenCodeConfigPath(home))
	if err != nil {
		t.Fatalf("missing opencode.json: %v", err)
	}
	var oc map[string]any
	if err := json.Unmarshal(ocRaw, &oc); err != nil {
		t.Fatalf("invalid opencode.json: %v", err)
	}
	if _, ok := oc["providers"]; !ok {
		t.Fatalf("opencode provider wiped by MCP write: %s", ocRaw)
	}
	mcpMap, _ := oc["mcp"].(map[string]any)
	servers, _ := mcpMap["servers"].(map[string]any)
	if _, ok := servers["cuan-inspect"]; !ok {
		t.Fatalf("missing opencode mcp.servers.cuan-inspect: %s", ocRaw)
	}

	// 3. Claude preserves existing .claude.json keys while adding mcpServers
	if err := EnsureClaudeCustomConfig(home, "sk-ant-test-12345678901234567890"); err != nil {
		t.Fatalf("EnsureClaudeCustomConfig failed: %v", err)
	}
	if err := EnsureHarnessMCPConfig(HarnessClaude, home, "cuan", []string{"mcp"}, env); err != nil {
		t.Fatalf("claude EnsureHarnessMCPConfig failed: %v", err)
	}
	claudeRaw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatalf("missing .claude.json: %v", err)
	}
	if !strings.Contains(string(claudeRaw), `"customApiKeyResponses"`) || !strings.Contains(string(claudeRaw), `"cuan-inspect"`) {
		t.Fatalf("unexpected .claude.json: %s", claudeRaw)
	}

	// 4. Codex updates config.toml cleanly without duplicating sections
	if err := EnsureCodexCustomConfig(home, "k", "https://api.openai.com/v1", "o3", 128000); err != nil {
		t.Fatalf("EnsureCodexCustomConfig failed: %v", err)
	}
	if err := EnsureHarnessMCPConfig(HarnessCodex, home, "cuan", []string{"mcp"}, env); err != nil {
		t.Fatalf("codex EnsureHarnessMCPConfig failed: %v", err)
	}
	if err := EnsureHarnessMCPConfig(HarnessCodex, home, "cuan", []string{"mcp", "--updated"}, env); err != nil {
		t.Fatalf("second codex EnsureHarnessMCPConfig failed: %v", err)
	}
	codexRaw, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil {
		t.Fatalf("missing .codex/config.toml: %v", err)
	}
	if strings.Count(string(codexRaw), "[mcp_servers.cuan-inspect]") != 1 {
		t.Fatalf("expected exactly one [mcp_servers.cuan-inspect] block, got:\n%s", codexRaw)
	}
	if !strings.Contains(string(codexRaw), `"--updated"`) || !strings.Contains(string(codexRaw), `base_url =`) {
		t.Fatalf("unexpected .codex/config.toml:\n%s", codexRaw)
	}

	// 5. Grok writes .grok/mcp.json
	if err := EnsureHarnessMCPConfig(HarnessGrok, home, "cuan", []string{"mcp"}, env); err != nil {
		t.Fatalf("grok EnsureHarnessMCPConfig failed: %v", err)
	}
	grokRaw, err := os.ReadFile(filepath.Join(home, ".grok", "mcp.json"))
	if err != nil {
		t.Fatalf("missing .grok/mcp.json: %v", err)
	}
	if !strings.Contains(string(grokRaw), `"cuan-inspect"`) {
		t.Fatalf("unexpected .grok/mcp.json: %s", grokRaw)
	}
}
