package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// The user flow is: save an API-key brain in AddBrainModal, then load the
// model picker in Brain settings. Both steps must work end to end for OpenCode.
func TestOpenCodeBYOKBrainConnectsAndServesModels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, _, token := setupCommandCodeTestServer(t)

	payload := map[string]any{
		"name":           "OpenCode",
		"handle":         "@opencode",
		"provider":       "opencode",
		"auth_type":      "byok",
		"custom_api_key": "fixture-router-key",
		"base_url":       "http://127.0.0.1:1/v1",
		"custom_model":   "deepseek-flash",
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/connect-cli", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("OpenCode BYOK connect failed: %d %s", w.Code, w.Body.String())
	}

	var created struct {
		Agent struct {
			ID      string `json:"id"`
			ModelID string `json:"model_id"`
			Auth    string `json:"auth_type"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Agent.ModelID != "deepseek-flash" {
		t.Fatalf("custom model not applied: %+v", created.Agent)
	}
	if created.Agent.Auth != "byok" {
		t.Fatalf("auth type not recorded: %+v", created.Agent)
	}

	// The brain must be an account bound to the agent it just created.
	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	account, err := agent.GetProviderAccount(owner.ID, "byok_opencode")
	if err != nil {
		t.Fatalf("API-key brain was not materialized as an account: %v", err)
	}
	if account.AgentID != created.Agent.ID || account.Label != "OpenCode" {
		t.Fatalf("brain binding or label lost: %+v", account)
	}

	// The drawer's model endpoint answers with models instead of 409.
	modelsReq := httptest.NewRequest(http.MethodGet, "/api/v1/provider-accounts/byok_opencode/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+token)
	modelsW := httptest.NewRecorder()
	srv.Router().ServeHTTP(modelsW, modelsReq)
	if modelsW.Code != http.StatusOK {
		t.Fatalf("model list unavailable: %d %s", modelsW.Code, modelsW.Body.String())
	}
	var models struct {
		Models []agent.ModelInfo `json:"models"`
	}
	if err := json.Unmarshal(modelsW.Body.Bytes(), &models); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range models.Models {
		if m.ID == "deepseek-flash" {
			found = true
		}
	}
	if !found {
		t.Fatalf("saved model missing from catalog: %s", modelsW.Body.String())
	}
}
