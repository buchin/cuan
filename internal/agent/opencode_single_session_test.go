package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func openCodeCLIConfig(t *testing.T, env []string) map[string]any {
	t.Helper()
	value := ""
	for _, entry := range env {
		if name, v, ok := strings.Cut(entry, "="); ok && name == "OPENCODE_CLI_CONFIG_CONTENT" {
			value = v
		}
	}
	if value == "" {
		t.Fatalf("missing OPENCODE_CLI_CONFIG_CONTENT in %v", env)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(value), &cfg); err != nil {
		t.Fatalf("override is not valid JSON %q: %v", value, err)
	}
	return cfg
}

// A Cuan pane is one conversation; OpenCode must start without its tab strip
// even when the user has no CLI config of their own.
func TestOpenCodeSingleSessionEnvTurnsTabsOff(t *testing.T) {
	cfg := openCodeCLIConfig(t, OpenCodeSingleSessionEnv([]string{"HOME=/tmp/home"}))

	tabs, ok := cfg["tabs"].(map[string]any)
	if !ok {
		t.Fatalf("tabs missing: %v", cfg)
	}
	if tabs["mode"] != "off" {
		t.Fatalf("tabs.mode = %v, want off", tabs["mode"])
	}
}

// The override is deep-merged over the user's cli.json, so their other
// preferences must survive and a legacy "enabled" must not contradict "mode".
func TestOpenCodeSingleSessionEnvPreservesUserConfig(t *testing.T) {
	env := []string{
		`OPENCODE_CLI_CONFIG_CONTENT={"theme":"system","keybinds":{"session.list":"ctrl+l"},"tabs":{"enabled":true,"mode":"on"}}`,
	}

	cfg := openCodeCLIConfig(t, OpenCodeSingleSessionEnv(env))
	if cfg["theme"] != "system" {
		t.Fatalf("theme dropped: %v", cfg)
	}
	if _, ok := cfg["keybinds"].(map[string]any); !ok {
		t.Fatalf("keybinds dropped: %v", cfg)
	}
	tabs := cfg["tabs"].(map[string]any)
	if tabs["mode"] != "off" {
		t.Fatalf("tabs.mode = %v, want off", tabs["mode"])
	}
	if _, exists := tabs["enabled"]; exists {
		t.Fatalf("legacy tabs.enabled left behind: %v", tabs)
	}
}

// A config this code cannot parse belongs to the user: copying it through
// untouched lets OpenCode report the real error instead of silently losing it.
func TestOpenCodeSingleSessionEnvLeavesUnparseableValueAlone(t *testing.T) {
	env := []string{`OPENCODE_CLI_CONFIG_CONTENT={not json`}

	got := OpenCodeSingleSessionEnv(env)
	if len(got) != 1 || got[0] != env[0] {
		t.Fatalf("unparseable config was rewritten: %v", got)
	}
}
