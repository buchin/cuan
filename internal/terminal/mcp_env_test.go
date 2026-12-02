package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveProjectTerminalExecutable_PreservesMCPEnv(t *testing.T) {
	binDir := t.TempDir()
	for _, binName := range []string{"agy", "commandcode", "opencode"} {
		p := filepath.Join(binDir, binName)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	cases := []struct {
		harness string
		cfgRel  string
	}{
		{"agy", filepath.Join(".gemini", "antigravity-cli", "mcp_config.json")},
		{"commandcode", filepath.Join(".commandcode", "mcp.json")},
		{"opencode", filepath.Join(".config", "opencode", "opencode.json")},
	}

	for _, tc := range cases {
		t.Run(tc.harness, func(t *testing.T) {
			home := t.TempDir()
			workDir := t.TempDir()
			env := []string{
				"HOME=" + home,
				"CUAN_AGENT_HARNESS=" + tc.harness,
				"CUAN_API_URL=http://127.0.0.1:18080",
				"CUAN_AUTH_TOKEN=tok-secret-123",
				"CUAN_AGENT_ID=agent_cuan",
			}
			_, _, _ = ResolveProjectTerminalExecutable(workDir, "", env)
			raw, err := os.ReadFile(filepath.Join(home, tc.cfgRel))
			if err != nil {
				t.Fatalf("expected MCP config at %s: %v", tc.cfgRel, err)
			}
			s := string(raw)
			for _, want := range []string{"http://127.0.0.1:18080", "tok-secret-123", "agent_cuan"} {
				if !strings.Contains(s, want) {
					t.Fatalf("expected %s to preserve %q, got:\n%s", tc.cfgRel, want, s)
				}
			}
		})
	}
}
