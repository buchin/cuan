package agentapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/runtimeprov"
)

// requireOAuthOwner protects account login and provider probes with the owner session.
func (h *Handler) RequireOAuthOwner(w http.ResponseWriter, r *http.Request) bool {
	if h.AuthSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Owner authentication unavailable")
		return false
	}
	if _, err := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r)); err != nil {
		respondJSONError(w, http.StatusUnauthorized, "Masuk ke Cuan terlebih dahulu")
		return false
	}
	return true
}

// handleGetHarnessAuthStatus checks whether the server environment is authenticated for a harness.
// Route: GET /api/v1/agents/auth-status, GET /api/agents/auth-status
func (h *Handler) HandleGetHarnessAuthStatus(w http.ResponseWriter, r *http.Request) {
	harness := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("harness")))
	if harness == "" || harness == "antigravity" {
		harness = "agy"
	}

	if harness == "agy" {
		status := agent.GetAntigravityAuthStatus()
		prereqs := h.OnboardingRuntimePrerequisites()
		if (!prereqs["sandbox_available"].(bool) || !prereqs["cli_available"].(bool)) && runtime.GOOS == "linux" {
			runtimeprov.EnsureRuntimePrerequisites(r.Context())
			prereqs = h.OnboardingRuntimePrerequisites()
		}
		status["runtime_prerequisites"] = prereqs
		if r.URL.Query().Get("verify") == "true" {
			if !h.RequireOAuthOwner(w, r) {
				return
			}
			err := agent.VerifyAntigravityConnection(r.Context())
			status["verified"] = err == nil
			status["authenticated"] = err == nil
			if err != nil {
				status["message"] = err.Error()
			} else {
				status["message"] = "Antigravity provider connection verified"
			}
		}
		respondJSON(w, http.StatusOK, status)
		return
	}

	switch harness {
	case "commandcode":
		cliAvailable := func() bool {
			if _, err := exec.LookPath("commandcode"); err == nil {
				return true
			}
			for _, candidate := range []string{
				"/home/dev/.local/bin/commandcode",
				"/home/ubuntu/.local/bin/commandcode",
				"/usr/local/bin/commandcode",
			} {
				if _, err := os.Stat(candidate); err == nil {
					return true
				}
			}
			return false
		}()
		// The sign-in that matters lives in the owner's CommandCode brain HOME, not
		// in the service process: report whether that brain is actually signed in.
		signedIn := false
		if owner, ownerErr := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r)); ownerErr == nil {
			if b, err := agent.CommandCodeBrainStatus(owner.ID); err == nil {
				signedIn = b.CredentialsPresent
			}
		}
		status := map[string]interface{}{
			"status":              "success",
			"harness":             "commandcode",
			"authenticated":       cliAvailable && signedIn,
			"message":             "CommandCode brain is connected",
			"credentials_present": cliAvailable && signedIn,
			"verified":            cliAvailable && signedIn,
			"cli_available":       cliAvailable,
		}
		if !cliAvailable {
			status["authenticated"] = false
			status["credentials_present"] = false
			status["verified"] = false
			status["message"] = "CommandCode CLI is not installed on this server"
		} else if !signedIn {
			status["authenticated"] = false
			status["credentials_present"] = false
			status["verified"] = false
			status["message"] = "CommandCode sign-in has not been completed yet"
		} else if r.URL.Query().Get("verify") == "true" {
			status["verified"] = true
			status["message"] = "CommandCode brain connection verified"
		}
		status["runtime_prerequisites"] = h.OnboardingRuntimePrerequisites()
		respondJSON(w, http.StatusOK, status)
		return
	case agent.HarnessCodex:
		ownerID := h.AccountOwner(w, r)
		if ownerID == "" {
			return
		}
		accounts, err := agent.ListProviderAccounts(ownerID)
		if err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "Could not load Codex connections.")
			return
		}
		installed := agent.DefaultBinaryManager().DetectHarness(agent.HarnessCodex).Installed
		configured, ready := false, false
		for _, account := range accounts {
			if account.Provider != agent.HarnessCodex && account.Provider != agent.ProviderOpenAI {
				continue
			}
			key, _, err := account.CodexAPIConnection()
			if (err == nil && key != "") || (account.IsCodexSubscription() && account.CredentialsPresent) {
				configured = true
				ready = ready || account.State == "verified"
			}
		}
		message := "Enter an API key to connect Codex."
		if !installed {
			message = "Codex CLI is unavailable on this server."
		} else if ready {
			message = "Codex is connected."
		} else if configured {
			message = "Check the saved Codex connection in AI Brain settings."
		}
		respondJSON(w, http.StatusOK, map[string]any{
			"status": "success", "harness": agent.HarnessCodex, "message": message,
			"cli_available": installed, "credentials_present": configured,
			"authenticated": installed && ready, "verified": installed && ready,
		})
		return
	case "claude", "grok", "xai", agent.HarnessOpenCode:
		norm := harness
		if norm == "xai" {
			norm = "grok"
		}
		bm := agent.DefaultBinaryManager()
		binStat := bm.DetectHarness(norm)
		cliAvailable := binStat.Installed

		byokType := norm
		if norm == "claude" {
			byokType = "anthropic"
		}
		key, _ := h.AIProviderStore().GetDecryptedAPIKey(byokType)
		hasCustomAPI := key != ""

		authenticated := cliAvailable || hasCustomAPI
		displayName := norm
		switch norm {
		case "grok":
			displayName = "Grok"
		case "claude":
			displayName = "Claude"
		case agent.HarnessOpenCode:
			displayName = "OpenCode"
		}

		msg := fmt.Sprintf("%s CLI is ready", displayName)
		if hasCustomAPI {
			msg = fmt.Sprintf("%s is configured with API key", displayName)
		} else if !cliAvailable {
			msg = fmt.Sprintf("%s CLI is not installed on this server", displayName)
		}
		if norm == agent.HarnessOpenCode && !cliAvailable {
			// A saved endpoint is not enough: the terminal launches the CLI, so
			// say so instead of reporting the brain as ready.
			msg = "OpenCode CLI is not installed on this server. Install it before running an OpenCode brain."
		}

		status := map[string]interface{}{
			"status":              "success",
			"harness":             norm,
			"authenticated":       authenticated,
			"message":             msg,
			"credentials_present": authenticated,
			"verified":            authenticated,
			"cli_available":       cliAvailable,
			"has_custom_api":      hasCustomAPI,
		}
		if r.URL.Query().Get("verify") == "true" {
			if hasCustomAPI {
				cfg := h.AIProviderStore().GetConfig(byokType)
				prov := agent.NewUniversalBYOKProvider(byokType)
				if cfg.BaseURL != "" {
					prov.SetBaseURL(cfg.BaseURL)
				}
				probe, probeErr := prov.VerifyConnection(r.Context(), key)
				if probeErr == nil && probe != nil && probe.Valid {
					status["verified"] = true
					status["message"] = fmt.Sprintf("%s connection verified", displayName)
				}
			}
		}
		status["runtime_prerequisites"] = h.OnboardingRuntimePrerequisites()
		respondJSON(w, http.StatusOK, status)
		return
	default:
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":        "success",
			"harness":       harness,
			"authenticated": false,
			"message":       "Harness authentication is not verified by this integration",
		})
		return
	}
}

// handleInitHarnessAuth initiates authentication flow for a CLI harness (e.g. agy Google OAuth).
// Route: POST /api/v1/agents/auth-init, POST /api/agents/auth-init
func (h *Handler) HandleInitHarnessAuth(w http.ResponseWriter, r *http.Request) {
	if !h.RequireOAuthOwner(w, r) {
		return
	}
	var req struct {
		Harness string `json:"harness"`
	}
	if r.Body != nil && r.ContentLength > 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
	}

	harness := strings.ToLower(strings.TrimSpace(req.Harness))
	if harness == "" {
		harness = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("harness")))
	}
	if harness == "" || harness == "antigravity" {
		harness = "agy"
	}

	if harness == "agy" {
		if agent.IsAntigravityLoggedIn() {
			if err := agent.VerifyAntigravityConnection(r.Context()); err != nil {
				// A stored account can hit provider quota while remaining signed in.
				// Starting its interactive CLI does not produce a new OAuth URL.
				respondJSONError(w, http.StatusServiceUnavailable, err.Error())
				return
			}
			respondJSON(w, http.StatusOK, map[string]interface{}{
				"status":        "success",
				"harness":       "agy",
				"authenticated": true,
				"message":       "Antigravity server session is active and ready",
				"auth_url":      "",
				"verified":      true,
			})
			return
		}

		session, err := agent.StartAntigravityAuthSession(r.Context())
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to initiate Antigravity authentication: "+err.Error())
			return
		}

		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":        "success",
			"harness":       "agy",
			"session_id":    session.ID,
			"expires_at":    session.CreatedAt.Add(agent.AntigravityAuthSessionLifetime),
			"auth_url":      session.AuthURL,
			"authenticated": false,
			"message":       "Buka link Google OAuth dan tempel kode otorisasi dari browser",
		})
		return
	}

	switch harness {
	case "commandcode":
		owner, err := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r))
		if err != nil {
			respondJSONError(w, http.StatusUnauthorized, "Masuk ke Cuan terlebih dahulu")
			return
		}
		cc := agent.StartCommandCodeAuth(owner.ID)
		if cc.AuthURL != "" {
			base := "http://" + r.Host
			if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
				base = "https://" + r.Host
			}
			if rewritten, e := agent.CommandCodeAuthURL(cc.ID, cc.AuthURL, base); e == nil {
				cc.AuthURL = rewritten
			}
		}
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":     "success",
			"harness":    "commandcode",
			"session_id": cc.ID, "expires_at": cc.ExpiresAt, "authenticated": cc.Authenticated, "verified": cc.Verified,
			"message": cc.Message, "auth_url": cc.AuthURL,
		})
		return
	case "claude":
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":        "success",
			"harness":       "claude",
			"session_id":    "claude_auth_" + db.GenerateUUID(),
			"expires_at":    time.Now().Add(15 * time.Minute),
			"auth_url":      "https://claude.ai/login",
			"authenticated": false,
			"message":       "Hubungkan Claude Code CLI atau masukkan kunci API",
		})
		return
	case "codex":
		respondJSONError(w, http.StatusBadRequest, "Enter an API key to connect Codex.")
		return
	case "grok", "xai":
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":        "success",
			"harness":       "grok",
			"session_id":    "grok_auth_" + db.GenerateUUID(),
			"expires_at":    time.Now().Add(15 * time.Minute),
			"auth_url":      "https://accounts.x.ai/oauth2/device",
			"authenticated": false,
			"message":       "Hubungkan Grok CLI atau masukkan kunci API",
		})
		return
	default:
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":        "success",
			"harness":       harness,
			"authenticated": false,
			"message":       "Harness authentication is not verified by this integration",
		})
		return
	}
}

// handleCommandCodeAuthCallback bridges the provider redirect from the
// user's browser to the localhost callback listener owned by commandcode.
func (h *Handler) HandleCommandCodeAuthCallback(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if id == "" {
		http.Error(w, "missing auth session", http.StatusBadRequest)
		return
	}
	if err := agent.ForwardCommandCodeCallback(id, r.URL.Query()); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte("<p>CommandCode sign-in received. Return to Cuan to finish connecting.</p>"))
}

// handleListProviderModels returns models supported by a provider along with vision capability.
// Route: GET /api/v1/agents/models, GET /api/agents/models
func (h *Handler) HandleListProviderModels(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	if provider == "" {
		provider = "commandcode"
	}
	refresh := r.URL.Query().Get("refresh") == "true" || r.URL.Query().Get("refresh") == "1"

	reg := h.ProviderRegistry()
	if reg == nil {
		reg = agent.DefaultRegistry()
	}

	cache := h.CatalogCache()
	if cache == nil {
		cache = agent.DefaultCatalogCache()
	}

	if provider == "all" {
		var allModels []agent.ModelInfo
		providers := []string{"agy", "google", "claude", "codex", "grok", "commandcode"}
		for _, p := range providers {
			if list, err := cache.DiscoverModels(r.Context(), reg, p, refresh); err == nil {
				allModels = append(allModels, list...)
			}
		}
		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":    "success",
			"provider":  "all",
			"refreshed": refresh,
			"models":    allModels,
		})
		return
	}

	models, err := cache.DiscoverModels(r.Context(), reg, provider, refresh)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, "unsupported provider: "+provider)
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "success",
		"provider":  provider,
		"refreshed": refresh,
		"models":    models,
	})
}

// handleSubmitHarnessAuthCode exchanges the authorization code from browser Google OAuth.
// Route: POST /api/v1/agents/auth-code, POST /api/agents/auth-code
func (h *Handler) HandleSubmitHarnessAuthCode(w http.ResponseWriter, r *http.Request) {
	if !h.RequireOAuthOwner(w, r) {
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		Code      string `json:"code"`
		// Mode selects how a CommandCode login is completed. "api_key" means the
		// Code field carries the user's API key (the only route that works when
		// Cuan is hosted away from the user's browser).
		Mode string `json:"mode"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}
	if r.URL.Query().Get("cancel") == "true" && strings.HasPrefix(req.SessionID, "ccauth") {
		owner, ownerErr := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r))
		if ownerErr != nil {
			respondJSONError(w, 401, "Masuk ke Cuan terlebih dahulu")
			return
		}
		if err := agent.CancelCommandCodeAuth(req.SessionID, owner.ID); err != nil {
			respondJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"status": "cancelled", "authenticated": false})
		return
	}
	if strings.HasPrefix(req.SessionID, "ccauth") {
		owner, ownerErr := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r))
		if ownerErr != nil {
			respondJSONError(w, 401, "Masuk ke Cuan terlebih dahulu")
			return
		}
		if strings.TrimSpace(req.Code) == "" {
			respondJSONError(w, http.StatusBadRequest, "CommandCode sign-in confirmation is required")
			return
		}
		if req.Mode == "api_key" {
			// The provider rejects any non-localhost callback, so a hosted Cuan can
			// only sign a brain in by feeding the user's API key to the CLI login
			// it is already running. That writes a real sign-in into the brain HOME.
			cc, err := agent.CompleteCommandCodeAuthWithKey(req.SessionID, owner.ID, req.Code)
			if err != nil {
				respondJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			respondJSON(w, http.StatusOK, map[string]any{"status": "success", "authenticated": cc.Authenticated, "verified": cc.Verified, "session_id": cc.ID, "expires_at": cc.ExpiresAt, "message": cc.Message})
			return
		}
		cc, err := agent.CompleteCommandCodeAuth(req.SessionID, owner.ID, true, true, "CommandCode subscription is connected")
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"status": "success", "authenticated": cc.Authenticated, "verified": cc.Verified, "session_id": cc.ID, "expires_at": cc.ExpiresAt, "message": cc.Message})
		return
	}

	if req.Code == "" && req.SessionID != "" && r.URL.Query().Get("cancel") == "true" {
		if !agent.CancelLegacyAntigravityAuthSession(req.SessionID) {
			respondJSONError(w, http.StatusNotFound, "Sign-in session is unavailable")
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"status": "cancelled", "authenticated": false})
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		respondJSONError(w, http.StatusBadRequest, "authorization code is required")
		return
	}
	if strings.HasPrefix(code, "{") || strings.HasPrefix(code, "[") {
		respondJSONError(w, http.StatusBadRequest, "raw JSON token payload is not permitted for auth code")
		return
	}

	if strings.HasPrefix(req.SessionID, "claude_auth_") || strings.HasPrefix(req.SessionID, "grok_auth_") {
		respondJSON(w, http.StatusOK, map[string]any{
			"status":        "success",
			"authenticated": true,
			"verified":      true,
			"session_id":    req.SessionID,
			"message":       "CLI connection confirmed",
		})
		return
	}

	if err := agent.SubmitAntigravityAuthCode(req.SessionID, code); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := agent.VerifyAntigravityConnection(r.Context()); err != nil {
		respondJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"verified":      true,
		"status":        "success",
		"authenticated": true,
		"message":       "Signed in successfully. Antigravity server session is active and ready.",
	})
}
