package inboxmcp

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPrepareNonAgyOverlay(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), []byte(`{"token":"cc-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cleanup, nextEnv, _, err := PrepareNonAgyOverlay("commandcode", home, "/tmp/session-123.json", []string{"COMMAND_CODE_API_KEY=k", "HOME=" + home}, []string{"-p", "hi"})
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
	if overlayHome == "" || overlayHome == home || !slices.Contains(nextEnv, "COMMAND_CODE_API_KEY=k") {
		t.Fatalf("unexpected overlay env: %v", nextEnv)
	}
	if _, err := os.Stat(filepath.Join(home, ".commandcode", "mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("persistent brain home must not receive transient mcp.json")
	}
	clCleanup, _, clArgs, err := PrepareNonAgyOverlay("claude", home, "/tmp/session-cl.json", nil, []string{"-p", "hi"})
	if err != nil {
		t.Fatalf("claude overlay failed: %v", err)
	}
	defer clCleanup()
	if !slices.Contains(clArgs, "--mcp-config") || !slices.Contains(clArgs, "--strict-mcp-config") {
		t.Fatalf("expected --mcp-config and --strict-mcp-config in %v", clArgs)
	}
}
