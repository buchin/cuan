package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A BYOK OpenCode brain must start on the user's own endpoint and model. The
// launcher previously emitted OPENCODE_* variables that OpenCode does not read,
// so a brain configured for deepseek-flash answered as OpenCode's free default
// model instead. The contract is: point the CLI at the profile config.
func TestHarnessCustomEnvOpenCodePointsAtProfileConfig(t *testing.T) {
	home := t.TempDir()
	env := HarnessCustomEnv(HarnessOpenCode, "fixture-key", "https://router.example.com/v1", "deepseek-flash", home, 128000)

	wantPath := "OPENCODE_CONFIG=" + OpenCodeConfigPath(home)
	gotPath := false
	for _, e := range env {
		if e == wantPath {
			gotPath = true
		}
		if strings.HasPrefix(e, "OPENCODE_MODEL=") || strings.HasPrefix(e, "OPENCODE_BASE_URL=") || strings.HasPrefix(e, "OPENCODE_API_KEY=") {
			t.Fatalf("OpenCode does not read %s; a brain would silently use its default provider", e)
		}
	}
	if !gotPath {
		t.Fatalf("missing %s in %v", wantPath, env)
	}
	for _, want := range []string{"OPENAI_API_KEY=fixture-key", "OPENAI_BASE_URL=https://router.example.com/v1"} {
		found := false
		for _, e := range env {
			if e == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s in %v", want, env)
		}
	}
}

// The config the CLI is pointed at must actually select the user's provider and
// a provider-qualified model, otherwise OpenCode ignores the custom endpoint.
func TestEnsureOpenCodeCustomConfigSelectsUserProvider(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeCustomConfig(home, "fixture-key", "https://router.example.com/v1", "deepseek-flash", 128000); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(OpenCodeConfigPath(home))
	if err != nil {
		t.Fatalf("config not written at the advertised path: %v", err)
	}
	cfg := string(raw)
	for _, want := range []string{
		`"model": "cuan/deepseek-flash"`,
		`"baseURL": "https://router.example.com/v1"`,
		`"apiKey": "fixture-key"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("config does not select the user's endpoint/model: missing %s in %s", want, cfg)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "opencode.json")); err != nil {
		t.Fatalf("OpenCodeConfigPath disagrees with the written file: %v", err)
	}
}

func TestEnsureOpenCodeCustomConfigUsesBuiltInProviderForHostedFreeModel(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeCustomConfig(home, "fixture-key", "https://router.example.com/v1", "subq-savant-1.4-free", 128000); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(OpenCodeConfigPath(home))
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	cfg := string(raw)
	if !strings.Contains(cfg, `"model": "opencode/subq-savant-1.4-free"`) {
		t.Fatalf("hosted free model must route via opencode/ provider, got: %s", cfg)
	}
	if strings.Contains(cfg, `"cuan/subq-savant-1.4-free"`) {
		t.Fatalf("hosted free model must not route via custom cuan/ endpoint, got: %s", cfg)
	}
}