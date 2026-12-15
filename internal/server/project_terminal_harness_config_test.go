package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/config"
)

// A connected BYOK brain must be usable inside its own terminal. Production
// showed OpenCode starting with "Connect provider": the endpoint and key were
// only written on the task-agent path, never for the project terminal.
func TestPrepareBrainHarnessConfigWritesOpenCodeEndpoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{Environment: "testing", AppMode: "studio"}, nil)

	enc, err := agent.EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.AIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "https://router.example.com/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	brain := &agent.ProviderAccount{ID: "byok_opencode", Provider: agent.ProviderOpenCode, ModelID: "deepseek-flash"}
	env, ok := srv.prepareBrainHarnessConfig(brain, home, "deepseek-flash")
	if !ok {
		t.Fatal("OpenCode brain config was not prepared")
	}

	raw, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	if err != nil {
		t.Fatalf("opencode config not written into the brain profile: %v", err)
	}
	var cfg struct {
		Model    string `json:"model"`
		Provider map[string]struct {
			Settings struct {
				BaseURL string `json:"baseURL"`
				APIKey  string `json:"apiKey"`
			} `json:"settings"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	custom, ok := cfg.Provider[agent.OpenCodeCustomProviderID]
	if !ok {
		t.Fatalf("%s provider missing, CLI would ask to connect: %s", agent.OpenCodeCustomProviderID, raw)
	}
	if custom.Settings.BaseURL != "https://router.example.com/v1" || custom.Settings.APIKey != "fixture-router-key" {
		t.Fatalf("endpoint not applied: %+v", custom.Settings)
	}
	if want := agent.OpenCodeCustomProviderID + "/deepseek-flash"; cfg.Model != want {
		t.Fatalf("model = %q, want %q", cfg.Model, want)
	}

	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"OPENAI_BASE_URL=https://router.example.com/v1",
		// XDG_CONFIG_HOME is redirected into the profile, so point at the config.
		"OPENCODE_CONFIG=" + filepath.Join(home, ".config", "opencode", "opencode.json"),
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("environment missing %q:\n%s", want, joined)
		}
	}
	// The custom provider's key lives in the config's settings.apiKey (asserted
	// above), not in OPENCODE_API_KEY — that variable belongs to OpenCode's own
	// hosted provider. Verified against the installed CLI: a config-only key
	// reaches the endpoint with no OPENCODE_API_KEY set.
	if strings.Contains(joined, "OPENCODE_API_KEY=") {
		t.Errorf("a custom provider must not be given OPENCODE_API_KEY; its key belongs in the config:\n%s", joined)
	}
}

// Subscription brains (Google login) must keep managing their own credentials.
func TestPrepareBrainHarnessConfigSkipsSubscriptionBrains(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{Environment: "testing", AppMode: "studio"}, nil)
	brain := &agent.ProviderAccount{ID: "acct_agy", Provider: "agy"}
	if env, ok := srv.prepareBrainHarnessConfig(brain, t.TempDir(), "gemini"); ok || len(env) != 0 {
		t.Fatalf("subscription brain must not get a BYOK config: %v", env)
	}
}

// A brain without a stored key must not silently start with half a config.
func TestPrepareBrainHarnessConfigRequiresKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{Environment: "testing", AppMode: "studio"}, nil)
	if err := srv.AIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID: agent.ProviderOpenCode, Mode: "byok", BaseURL: "https://router.example.com/v1",
		DefaultModel: "deepseek-flash", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	brain := &agent.ProviderAccount{ID: "byok_opencode", Provider: agent.ProviderOpenCode}
	if _, ok := srv.prepareBrainHarnessConfig(brain, t.TempDir(), "deepseek-flash"); ok {
		t.Fatal("configured without a key")
	}
}
