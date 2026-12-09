package agent

import (
	"encoding/json"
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
	if err := EnsureOpenCodeCustomConfig(home, "fixture-key", "https://router.example.com/v1", "deepseek-flash", 128000, "kiro"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(OpenCodeConfigPath(home))
	if err != nil {
		t.Fatalf("config not written at the advertised path: %v", err)
	}
	cfg := string(raw)
	for _, want := range []string{
		`"model": "kiro/deepseek-flash"`,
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

// One profile can hold more than one BYOK OpenCode brain. When every brain wrote
// the same provider id, the second brain overwrote the first and both resolved to
// whichever endpoint was written last.
func TestEnsureOpenCodeCustomConfigKeepsOneProviderPerBrain(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeCustomConfig(home, "key-a", "https://a.example.com/v1", "deepseek-flash", 128000, "@pin5"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeCustomConfig(home, "key-b", "https://b.example.com/v1", "deepseek-v4-pro", 128000, "Kiro Router"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(OpenCodeConfigPath(home))
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	var obj struct {
		Providers map[string]struct {
			Settings struct {
				BaseURL string `json:"baseURL"`
			} `json:"settings"`
		} `json:"providers"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("config is not valid JSON: %v (%s)", err, raw)
	}
	if _, ok := obj.Providers["pin5"]; !ok {
		t.Fatalf("first brain's provider was dropped: %s", raw)
	}
	if got := obj.Providers["pin5"].Settings.BaseURL; got != "https://a.example.com/v1" {
		t.Fatalf("first brain endpoint = %q, want https://a.example.com/v1", got)
	}
	if _, ok := obj.Providers["kiro-router"]; !ok {
		t.Fatalf("second brain's provider id was not normalized from its label: %s", raw)
	}
	if obj.Model != "kiro-router/deepseek-v4-pro" {
		t.Fatalf("model must reference the brain's own provider, got %q", obj.Model)
	}
}

// A brain label that spells a provider the CLI ships itself must never become
// the custom provider id verbatim: the CLI merges such an entry into its
// built-in catalog and keeps routing to the built-in endpoint, so the brain's
// own model is reported unavailable upstream.
func TestOpenCodeCustomProviderIDForNeverUsesBuiltInID(t *testing.T) {
	for label, want := range map[string]string{
		"OpenCode":    "cuan-opencode",
		"opencode":    "cuan-opencode",
		"OpenRouter":  "cuan-openrouter",
		"OpenAI":      "cuan-openai",
		"@pin5":       "pin5",
		"Kiro Router": "kiro-router",
		"":            OpenCodeCustomProviderID,
	} {
		if got := OpenCodeCustomProviderIDFor(label); got != want {
			t.Fatalf("OpenCodeCustomProviderIDFor(%q) = %q, want %q", label, got, want)
		}
	}
}

// Provider catalogs such as OpenRouter's use model ids that contain a slash
// ("openrouter/free", "meta-llama/llama-3.1-8b-instruct:free"). The model
// reference splits at the first slash, so the brain's own provider id must
// lead and the whole catalog id must survive as the model key. Combining a
// slash model with the default "OpenCode" label used to produce
// "opencode/openrouter/free", which the CLI resolved against its built-in
// provider and rejected upstream as unavailable.
func TestEnsureOpenCodeCustomConfigSlashModelUnderBuiltInLabel(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeCustomConfig(home, "sk-or-fixture", "https://openrouter.ai/api/v1", "openrouter/free", 128000, "OpenCode"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(OpenCodeConfigPath(home))
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	var obj struct {
		Providers map[string]struct {
			Package  string            `json:"package"`
			Settings map[string]string `json:"settings"`
			Models   map[string]any    `json:"models"`
		} `json:"providers"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("config is not valid JSON: %v (%s)", err, raw)
	}
	if obj.Model != "cuan-opencode/openrouter/free" {
		t.Fatalf("model must lead with the brain's own provider id, got %q (%s)", obj.Model, raw)
	}
	if _, ok := obj.Providers["opencode"]; ok {
		t.Fatalf("custom entry must not be registered under the built-in opencode id: %s", raw)
	}
	custom, ok := obj.Providers["cuan-opencode"]
	if !ok {
		t.Fatalf("custom provider missing: %s", raw)
	}
	if custom.Package != "@opencode/ai/providers/openai-compatible" {
		t.Fatalf("package = %q, want the CLI's openai-compatible package", custom.Package)
	}
	if custom.Settings["baseURL"] != "https://openrouter.ai/api/v1" || custom.Settings["apiKey"] != "sk-or-fixture" {
		t.Fatalf("endpoint/key not applied: %+v", custom.Settings)
	}
	if _, ok := custom.Models["openrouter/free"]; !ok {
		t.Fatalf("slash model id must survive intact as the model key: %s", raw)
	}
	if strings.Contains(string(raw), `"options"`) || strings.Contains(string(raw), `"npm"`) {
		t.Fatalf("config-file shape must not use the decoded npm/options keys: %s", raw)
	}
}

// Profiles written by the old writer already hold a decoded-shape entry under
// the built-in id. Rewriting the brain must drop that stale entry instead of
// leaving the CLI to merge it into its built-in catalog.
func TestEnsureOpenCodeCustomConfigDropsStaleBuiltInEntry(t *testing.T) {
	home := t.TempDir()
	cfgPath := OpenCodeConfigPath(home)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		t.Fatal(err)
	}
	stale := `{"providers":{"opencode":{"npm":"@ai-sdk/openai-compatible","name":"opencode","options":{"baseURL":"https://openrouter.ai/api/v1","apiKey":"old"},"models":{"openrouter/free":{"name":"openrouter/free"}}}},"model":"opencode/openrouter/free"}`
	if err := os.WriteFile(cfgPath, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeCustomConfig(home, "sk-or-fixture", "https://openrouter.ai/api/v1", "openrouter/free", 128000, "OpenCode"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var obj struct {
		Providers map[string]json.RawMessage `json:"providers"`
		Model     string                     `json:"model"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("config is not valid JSON: %v (%s)", err, raw)
	}
	if _, ok := obj.Providers["opencode"]; ok {
		t.Fatalf("stale built-in entry survived the rewrite: %s", raw)
	}
	if obj.Model != "cuan-opencode/openrouter/free" {
		t.Fatalf("model = %q, want cuan-opencode/openrouter/free", obj.Model)
	}
}

func TestEnsureOpenCodeCustomConfigUsesBuiltInProviderForHostedFreeModel(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeCustomConfig(home, "fixture-key", "https://router.example.com/v1", "subq-savant-1.4-free", 128000, "kiro"); err != nil {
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
