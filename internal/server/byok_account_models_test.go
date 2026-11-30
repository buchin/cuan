package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// The Brain settings drawer loads the model picker from
// GET /api/v1/provider-accounts/{id}/models. An API-key brain (OpenCode) must
// answer with models instead of 409 "Model discovery is not available...".
func TestProviderAccountModelsEndpointServesBYOKBrainCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, token := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}

	enc, err := agent.EncryptCredential("fixture-router-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.DefaultAIProviderStore().SaveConfig(agent.AIProviderConfig{
		ID:              agent.ProviderOpenCode,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "http://127.0.0.1:1/v1",
		DefaultModel:    "deepseek-flash",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.EnsureBYOKProviderAccount(owner.ID, agent.ProviderOpenCode, "OpenCode", "deepseek-flash"); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest("GET", "/api/v1/provider-accounts/byok_opencode/models", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)

	if w.Code != 200 {
		t.Fatalf("model list rejected for a connected API-key brain: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Models []agent.ModelInfo `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Models) == 0 {
		t.Fatalf("empty model list: %s", w.Body.String())
	}
	for _, m := range body.Models {
		if m.ID == "" {
			t.Fatalf("model without id: %+v", m)
		}
	}

	// The brain must also be listed as an account so the drawer can select it.
	listReq := httptest.NewRequest("GET", "/api/v1/provider-accounts", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listResp := httptest.NewRecorder()
	s.Router().ServeHTTP(listResp, listReq)
	if listResp.Code != 200 {
		t.Fatalf("account list failed: %d %s", listResp.Code, listResp.Body.String())
	}
	var listed struct {
		Accounts []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(listResp.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range listed.Accounts {
		if a.ID == "byok_opencode" && a.Label == "OpenCode" {
			found = true
		}
	}
	if !found {
		t.Fatalf("byok_opencode brain missing from account list: %s", listResp.Body.String())
	}
}
