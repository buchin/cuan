package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// An API-key brain (e.g. OpenCode pointed at a custom router) must be able to
// list the models its endpoint accepts. Before the fix every non-agy account
// returned "Model discovery is not available for this provider yet", which is
// the exact failure the Brain settings drawer showed.
func TestProviderAccountModelsDiscoversBYOKEndpointModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "deepseek-flash"},
				{"id": "deepseek-v4-pro"},
				{"id": "deepseek-v4-flash"},
			},
		})
	}))
	defer srv.Close()

	store := DefaultAIProviderStore()
	enc, err := EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(AIProviderConfig{
		ID:              ProviderOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         srv.URL + "/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	account, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != "byok_opencode" || account.Label != "OpenCode" || !account.CredentialsPresent {
		t.Fatalf("byok account not materialized correctly: %+v", account)
	}

	models, err := ProviderAccountModels(context.Background(), "owner", account.ID)
	if err != nil {
		t.Fatalf("model discovery failed for a connected API-key brain: %v", err)
	}
	ids := map[string]bool{}
	for _, m := range models {
		ids[m.ID] = true
		if m.Provider != ProviderOpenCode {
			t.Fatalf("model provider mismatch: %+v", m)
		}
	}
	for _, want := range []string{"deepseek-flash", "deepseek-v4-pro", "deepseek-v4-flash"} {
		if !ids[want] {
			t.Fatalf("endpoint model %q missing from %v", want, ids)
		}
	}
	if gotAuth != "Bearer fixture-router-key" {
		t.Fatalf("model discovery did not authenticate with the stored key: %q", gotAuth)
	}

	// Cross-owner access must still be rejected.
	if _, err := ProviderAccountModels(context.Background(), "other", account.ID); err == nil {
		t.Fatal("cross-owner API-key catalog exposed")
	}
}

// An unreachable endpoint must not block the picker: the built-in OpenCode
// catalog keeps the saved selection editable.
func TestProviderAccountModelsFallsBackToCatalogWhenEndpointFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := DefaultAIProviderStore()
	enc, err := EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(AIProviderConfig{
		ID:              ProviderOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "http://127.0.0.1:1/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}
	account, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	models, err := ProviderAccountModels(context.Background(), "owner", account.ID)
	if err != nil {
		t.Fatalf("catalog fallback unavailable: %v", err)
	}
	if len(models) == 0 || models[0].ID == "" {
		t.Fatalf("expected built-in OpenCode catalog, got %+v", models)
	}
}

// The saved model must win over the provider default and survive a restart,
// because saveProviderAccount mirrors it into the provider config and the
// synthetic account previously read that mirrored value back.
func TestBYOKAccountKeepsSavedModelAfterRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := DefaultAIProviderStore()
	enc, err := EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(AIProviderConfig{
		ID: ProviderOpenCode, Mode: "byok", EncryptedAPIKey: enc,
		DefaultModel: "deepseek-flash", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	updated, err := UpdateProviderAccountSettings("owner", "byok_opencode", "OpenCode Prod", "deepseek-v4-pro")
	if err != nil {
		t.Fatal(err)
	}
	if updated.ModelID != "deepseek-v4-pro" {
		t.Fatalf("saved model not applied: %+v", updated)
	}

	// Simulate a restart: drop in-memory state and the persisted account record,
	// keeping only the provider store that the restart would keep.
	if err := os.Remove(filepath.Join(accountRoot(), "byok_opencode", "account.json")); err != nil {
		t.Fatal(err)
	}
	reloaded, err := GetProviderAccount("owner", "byok_opencode")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ModelID != "deepseek-v4-pro" {
		t.Fatalf("model override lost across restart: %+v", reloaded)
	}
}

// The generic catalog cannot name a router id, so the endpoint's own
// declaration must decide. Without it an image turn skips this brain entirely
// and reports a capacity wait while the brain is verified and idle.
func TestAccountModelReadsImagesUsesEndpointCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "openrouter/free", "architecture": map[string]any{"modality": "text+image->text", "input_modalities": []string{"text", "image"}}},
				{"id": "textonly/router", "architecture": map[string]any{"modality": "text->text", "input_modalities": []string{"text"}}},
			},
		})
	}))
	defer endpoint.Close()
	enc, err := EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := DefaultAIProviderStore().SaveConfig(AIProviderConfig{
		ID: ProviderOpenCode, Mode: "byok", EncryptedAPIKey: enc,
		BaseURL: endpoint.URL + "/v1", DefaultModel: "openrouter/free", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	account, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "openrouter/free")
	if err != nil {
		t.Fatal(err)
	}
	if !AccountModelReadsImages(context.Background(), "owner", account.ID, "opencode", "openrouter/free") {
		t.Fatal("endpoint-declared image input must be honoured")
	}
	if AccountModelReadsImages(context.Background(), "owner", account.ID, "opencode", "textonly/router") {
		t.Fatal("a text-only endpoint model must not be assumed to read images")
	}
	if AccountModelReadsImages(context.Background(), "", account.ID, "opencode", "openrouter/free") {
		t.Fatal("without an owner the account catalog must not be consulted")
	}
}

func TestParseEndpointModelListShapes(t *testing.T) {
	openai := []byte(`{"data":[{"id":"deepseek-flash","context_length":128000}]}`)
	anthropic := []byte(`{"data":[{"id":"claude-x","display_name":"Claude X"}]}`)
	bare := []byte(`[{"id":"a"},{"id":"a"},{"id":"b"}]`)

	for _, tc := range []struct {
		name string
		body []byte
		want []string
	}{
		{"openai", openai, []string{"deepseek-flash"}},
		{"anthropic", anthropic, []string{"claude-x"}},
		{"bare-deduped", bare, []string{"a", "b"}},
	} {
		got := parseEndpointModelList(tc.body, ProviderOpenCode)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: %+v", tc.name, got)
		}
		for i, id := range tc.want {
			if got[i].ID != id {
				t.Fatalf("%s: want %q got %q", tc.name, id, got[i].ID)
			}
		}
	}
}

func TestOpenCodeCustomConfigPointsAtEndpoint(t *testing.T) {
	home := t.TempDir()
	if err := EnsureOpenCodeCustomConfig(home, "secret-key", "https://router.example.com/v1/", "deepseek-flash", 128000, "kiro"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Model    string `json:"model"`
		Provider map[string]struct {
			Package  string   `json:"package"`
			Env      []string `json:"env"`
			Settings struct {
				BaseURL string `json:"baseURL"`
				APIKey  string `json:"apiKey"`
			} `json:"settings"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	kiro, ok := cfg.Provider["kiro"]
	if !ok {
		t.Fatalf("kiro provider missing: %s", raw)
	}
	if kiro.Settings.BaseURL != "https://router.example.com/v1" || kiro.Settings.APIKey != "secret-key" {
		t.Fatalf("endpoint not applied: %+v", kiro.Settings)
	}
	if cfg.Model != "kiro/deepseek-flash" {
		t.Fatalf("default model not applied: %q", cfg.Model)
	}
	// The config file encoding is what the installed CLI reads; the decoded
	// "npm" shape fails provider resolution there ("Unsupported package").
	if kiro.Package != "@opencode/ai/providers/openai-compatible" {
		t.Fatalf("config must name the CLI's openai-compatible package, got %q", kiro.Package)
	}
	if len(kiro.Env) != 1 || kiro.Env[0] != "OPENAI_API_KEY" {
		t.Fatalf("key must also be discoverable from the environment, got %v", kiro.Env)
	}
}
