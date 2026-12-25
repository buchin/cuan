package httptestsuite

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// AddBrainModal discovers models with POST /api/ai/providers/models using the
// API key + base URL the user typed. OpenCode must use that endpoint instead of
// silently falling back to OpenRouter's catalog.
func TestFetchAIProviderModelsUsesOpenCodeEndpoint(t *testing.T) {
	srv, _, dir, _ := setupAIProviderTestServer(t)
	defer os.RemoveAll(dir)

	var gotPath, gotAuth string
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "deepseek-flash"},
				{"id": "deepseek-v4-pro"},
			},
		})
	}))
	defer endpoint.Close()

	body := `{"provider":"opencode","id":"opencode","api_key":"fixture-router-key","base_url":"` + endpoint.URL + `/v1","refresh":true}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/providers/models", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("model discovery request failed: %d %s", w.Code, w.Body.String())
	}

	var resp struct {
		Models []agent.ModelInfo `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, m := range resp.Models {
		ids[m.ID] = true
	}
	if !ids["deepseek-flash"] || !ids["deepseek-v4-pro"] {
		t.Fatalf("endpoint models not returned: %s", w.Body.String())
	}
	if gotAuth != "Bearer fixture-router-key" {
		t.Fatalf("discovery did not authenticate the user key: %q", gotAuth)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("expected the user's endpoint, got %q", gotPath)
	}
}

// Without a custom endpoint OpenCode must not borrow OpenRouter's key/list.
func TestFetchAIProviderModelsOpenCodeDoesNotBorrowOpenRouter(t *testing.T) {
	srv, _, dir, _ := setupAIProviderTestServer(t)
	defer os.RemoveAll(dir)

	enc, err := agent.EncryptCredential("openrouter-fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.AIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID: "openrouter", Mode: "byok", EncryptedAPIKey: enc, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/providers/models", strings.NewReader(`{"provider":"opencode"}`))
	req.Header.Set("Content-Type", "application/json")
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected error: %d", w.Code)
	}
	var resp struct {
		Models []agent.ModelInfo `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, m := range resp.Models {
		if strings.HasPrefix(m.ID, "anthropic/") || strings.HasPrefix(m.ID, "openai/gpt") {
			t.Fatalf("OpenCode borrowed OpenRouter models: %+v", m)
		}
	}
}
