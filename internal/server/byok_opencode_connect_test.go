package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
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

// Adding a second OpenCode gateway under the Add form's default name/handle
// ("OpenCode"/"@opencode") must create a second brain, not replace the first.
// Production lost its OpenRouter brain this way: the account id, the agent
// persona and the connection were all reused and overwritten with the new
// gateway's credential. Both brains must survive with their own account,
// agent and credential, and an identical resubmission must reconcile to the
// same brain instead of minting a third.
func TestOpenCodeBYOKSecondGatewayDoesNotReplaceFirstBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, _, token := setupCommandCodeTestServer(t)

	connect := func(payload map[string]any) (int, map[string]any) {
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/connect-cli", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		var decoded map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &decoded)
		if decoded == nil {
			decoded = map[string]any{"raw": w.Body.String()}
		}
		return w.Code, decoded
	}
	agentOf := func(resp map[string]any) map[string]any {
		agent, _ := resp["agent"].(map[string]any)
		return agent
	}

	code, firstResp := connect(map[string]any{
		"name": "OpenCode", "handle": "@opencode", "provider": "opencode",
		"auth_type": "byok", "custom_api_key": "fixture-openrouter-key",
		"base_url": "https://openrouter.ai/api/v1", "custom_model": "openrouter/free",
	})
	if code != http.StatusCreated {
		t.Fatalf("first gateway connect failed: %d %v", code, firstResp)
	}
	if got := agentOf(firstResp)["id"]; got != "agent_opencode" {
		t.Fatalf("first gateway agent = %v, want agent_opencode", got)
	}

	code, secondResp := connect(map[string]any{
		"name": "OpenCode", "handle": "@opencode", "provider": "opencode",
		"auth_type": "byok", "custom_api_key": "fixture-dahono-key",
		"base_url": "https://gateway.dahono.com/v1", "custom_model": "dahono/qwen4:unfiltered",
	})
	if code != http.StatusCreated {
		t.Fatalf("second gateway connect failed: %d %v", code, secondResp)
	}
	if got := agentOf(secondResp)["id"]; got != "agent_opencode_dahono" {
		t.Fatalf("second gateway must get its own persona, got agent %v", got)
	}

	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	first, err := agent.GetProviderAccount(owner.ID, "byok_opencode")
	if err != nil {
		t.Fatal(err)
	}
	fk, fb, fm, _ := first.BYOKCredential()
	if fk != "fixture-openrouter-key" || fb != "https://openrouter.ai/api/v1" || fm != "openrouter/free" || first.AgentID != "agent_opencode" {
		t.Fatalf("first brain was overwritten by the second gateway: key=%q base=%q model=%q agent=%q", fk, fb, fm, first.AgentID)
	}
	second, err := agent.GetProviderAccount(owner.ID, "byok_opencode_dahono")
	if err != nil {
		t.Fatal(err)
	}
	sk, sb, sm, _ := second.BYOKCredential()
	if sk != "fixture-dahono-key" || sb != "https://gateway.dahono.com/v1" || sm != "dahono/qwen4:unfiltered" || second.AgentID != "agent_opencode_dahono" {
		t.Fatalf("second brain not stored as its own account: key=%q base=%q model=%q agent=%q", sk, sb, sm, second.AgentID)
	}

	// Identical resubmission reconciles to the same brain, not a third one.
	code, retryResp := connect(map[string]any{
		"name": "OpenCode", "handle": "@opencode", "provider": "opencode",
		"auth_type": "byok", "custom_api_key": "fixture-dahono-key",
		"base_url": "https://gateway.dahono.com/v1", "custom_model": "dahono/qwen4:unfiltered",
	})
	if code != http.StatusOK {
		t.Fatalf("identical resubmission must reconcile, got %d %v", code, retryResp)
	}
	if got := agentOf(retryResp)["id"]; got != "agent_opencode_dahono" {
		t.Fatalf("resubmission must return the same agent, got %v", got)
	}
	accounts, err := agent.ListProviderAccounts(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	opencodeBrains := 0
	for _, a := range accounts {
		if a.Provider == agent.ProviderOpenCode {
			opencodeBrains++
		}
	}
	if opencodeBrains != 2 {
		t.Fatalf("expected exactly 2 OpenCode brains after resubmission, got %d", opencodeBrains)
	}
}

// sqlFallbackAgentRepo mimics the SQL store's GetAgentByID contract: an
// unknown id resolves onto @cuan instead of returning not-found. The memory
// repository used by the other connect tests returns ErrAgentNotFound, which
// hid a production-only failure: against the SQL store every new persona
// looked already taken, so connect always answered 409 "Agent name is
// already in use" and no BYOK brain could be added at all. Connect must mint
// unique personas automatically (no hand-picked unique name/handle) by
// checking exact rows, not the alias-resolving runtime read.
type sqlFallbackAgentRepo struct {
	db.AgentRepository
}

func (r sqlFallbackAgentRepo) GetAgentByID(ctx context.Context, id string) (*db.Agent, error) {
	if ag, err := r.AgentRepository.GetAgentByRowID(ctx, id); err == nil {
		return ag, nil
	}
	return &db.Agent{ID: db.AgentIDCuan, Name: db.DefaultAgentHandle, Harness: "agy", Provider: "agy", Enabled: true, Status: db.AgentStatusActive}, nil
}

func TestOpenCodeBYOKConnectMintsUniquePersonasAgainstSQLFallbackRepo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, repo, token := setupCommandCodeTestServer(t)
	srv.SetAgentRepository(sqlFallbackAgentRepo{AgentRepository: repo})

	connect := func(payload map[string]any) (int, map[string]any) {
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/connect-cli", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		var decoded map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &decoded)
		if decoded == nil {
			decoded = map[string]any{"raw": w.Body.String()}
		}
		return w.Code, decoded
	}
	agentOf := func(resp map[string]any) map[string]any {
		agent, _ := resp["agent"].(map[string]any)
		return agent
	}

	// The Add form defaults name/handle to the provider's own; the server
	// must derive unique identities itself, not demand a unique name.
	code, firstResp := connect(map[string]any{
		"name": "OpenCode", "handle": "@opencode", "provider": "opencode",
		"auth_type": "byok", "custom_api_key": "fixture-openrouter-key",
		"base_url": "https://openrouter.ai/api/v1", "custom_model": "openrouter/free",
	})
	if code != http.StatusCreated {
		t.Fatalf("first gateway connect against SQL-fallback repo failed: %d %v", code, firstResp)
	}
	if got := agentOf(firstResp)["id"]; got != "agent_opencode" {
		t.Fatalf("first gateway agent = %v, want agent_opencode", got)
	}

	code, secondResp := connect(map[string]any{
		"name": "OpenCode", "handle": "@opencode", "provider": "opencode",
		"auth_type": "byok", "custom_api_key": "fixture-dahono-key",
		"base_url": "https://gateway.dahono.com/v1", "custom_model": "dahono/qwen4:unfiltered",
	})
	if code != http.StatusCreated {
		t.Fatalf("second gateway connect against SQL-fallback repo failed: %d %v", code, secondResp)
	}
	if got := agentOf(secondResp)["id"]; got != "agent_opencode_dahono" {
		t.Fatalf("second gateway must auto-mint its own persona, got agent %v", got)
	}

	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	second, err := agent.GetProviderAccount(owner.ID, "byok_opencode_dahono")
	if err != nil {
		t.Fatal(err)
	}
	if second.AgentID != "agent_opencode_dahono" {
		t.Fatalf("second brain not bound to its minted persona: agent=%q", second.AgentID)
	}
	if _, err := repo.GetAgentByRowID(context.Background(), "agent_opencode_dahono"); err != nil {
		t.Fatalf("minted persona row missing: %v", err)
	}
}

// A minted OpenCode persona must be executable, not just storable:
// agentProfileHome is the gate every inbox turn, terminal launch and task
// run passes through, and it used to whitelist only agy/commandcode
// profile bindings, so opencode (and every other CLI harness) personas
// could connect but never run.
func TestOpenCodeBYOKPersonaResolvesProfileHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, repo, token := setupCommandCodeTestServer(t)
	srv.SetAgentRepository(sqlFallbackAgentRepo{AgentRepository: repo})

	body, _ := json.Marshal(map[string]any{
		"name": "OpenCode", "handle": "@opencode", "provider": "opencode",
		"auth_type": "byok", "custom_api_key": "fixture-openrouter-key",
		"base_url": "https://openrouter.ai/api/v1", "custom_model": "openrouter/free",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/connect-cli", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("connect failed: %d %s", w.Code, w.Body.String())
	}

	owner, err := srv.authSvc.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	persona, err := repo.GetAgentByRowID(context.Background(), "agent_opencode")
	if err != nil {
		t.Fatal(err)
	}
	home, err := srv.agentProfileHome(context.Background(), persona)
	if err != nil {
		t.Fatalf("opencode persona rejected at profile-home gate: %v", err)
	}
	expected, err := agent.ProviderAccountHome(owner.ID, "byok_opencode")
	if err != nil {
		t.Fatal(err)
	}
	if home != expected {
		t.Fatalf("profile home = %q, want account home %q", home, expected)
	}

	persona.Harness = "codex"
	if _, err := srv.agentProfileHome(context.Background(), persona); err == nil {
		t.Fatal("mismatched harness accepted at profile-home gate")
	}
}
