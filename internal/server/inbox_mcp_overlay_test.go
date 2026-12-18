package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPrepareInboxNonAgyMCPOverlay(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"token":"cc-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}

	cleanup, nextEnv, _, err := prepareInboxNonAgyMCPOverlay("commandcode", home, "/tmp/session-123.json", []string{"COMMAND_CODE_API_KEY=k", "HOME=" + home}, []string{"-p", "hi"})
	if err != nil {
		t.Fatalf("commandcode overlay failed: %v", err)
	}
	defer cleanup()

	var overlayHome string
	for _, e := range nextEnv {
		if strings.HasPrefix(e, "HOME=") {
			overlayHome = strings.TrimPrefix(e, "HOME=")
		}
	}
	if overlayHome == "" || overlayHome == home {
		t.Fatalf("expected isolated overlay HOME, got %q", overlayHome)
	}
	if !slices.Contains(nextEnv, "COMMAND_CODE_API_KEY=k") {
		t.Fatalf("expected COMMAND_CODE_API_KEY preserved in %v", nextEnv)
	}
	authRaw, err := os.ReadFile(filepath.Join(overlayHome, ".commandcode", "auth.json"))
	if err != nil || !strings.Contains(string(authRaw), "cc-secret") {
		t.Fatalf("expected auth.json copied into overlay: err=%v raw=%s", err, authRaw)
	}
	mcpRaw, err := os.ReadFile(filepath.Join(overlayHome, ".commandcode", "mcp.json"))
	if err != nil || !strings.Contains(string(mcpRaw), "/tmp/session-123.json") || !strings.Contains(string(mcpRaw), "cuan-owner-inbox") {
		t.Fatalf("expected chat mcp.json in overlay: err=%v raw=%s", err, mcpRaw)
	}
	// Persistent brain home must remain untouched
	if _, err := os.Stat(filepath.Join(home, ".commandcode", "mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("persistent brain home must not receive transient --inbox-chat mcp.json")
	}

	// OpenCode overlay keeps provider config and injects chat session via OPENCODE_CONFIG
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.json"), []byte(`{"model":"kiro/deepseek"}`), 0600); err != nil {
		t.Fatal(err)
	}
	ocCleanup, ocEnv, _, err := prepareInboxNonAgyMCPOverlay("opencode", home, "/tmp/session-oc.json", []string{"HOME=" + home}, []string{"run", "hi"})
	if err != nil {
		t.Fatalf("opencode overlay failed: %v", err)
	}
	defer ocCleanup()
	var ocCfg string
	for _, e := range ocEnv {
		if strings.HasPrefix(e, "OPENCODE_CONFIG=") {
			ocCfg = strings.TrimPrefix(e, "OPENCODE_CONFIG=")
		}
	}
	if ocCfg == "" {
		t.Fatal("expected OPENCODE_CONFIG in overlay env")
	}
	ocRaw, err := os.ReadFile(ocCfg)
	if err != nil || !strings.Contains(string(ocRaw), "kiro/deepseek") || !strings.Contains(string(ocRaw), "/tmp/session-oc.json") || !strings.Contains(string(ocRaw), "cuan-owner-inbox") {
		t.Fatalf("unexpected opencode overlay config: err=%v raw=%s", err, ocRaw)
	}

	// Claude overlay passes --mcp-config and --strict-mcp-config
	clCleanup, _, clArgs, err := prepareInboxNonAgyMCPOverlay("claude", home, "/tmp/session-cl.json", nil, []string{"-p", "hi"})
	if err != nil {
		t.Fatalf("claude overlay failed: %v", err)
	}
	defer clCleanup()
	if !slices.Contains(clArgs, "--mcp-config") || !slices.Contains(clArgs, "--strict-mcp-config") {
		t.Fatalf("expected --mcp-config and --strict-mcp-config in %v", clArgs)
	}
	for i, arg := range clArgs {
		if arg == "--mcp-config" && i+1 < len(clArgs) {
			clRaw, readErr := os.ReadFile(clArgs[i+1])
			if readErr != nil || !strings.Contains(string(clRaw), "cuan-owner-inbox") {
				t.Fatalf("expected isolated Owner Inbox MCP name in Claude config: err=%v raw=%s", readErr, clRaw)
			}
		}
	}
}
