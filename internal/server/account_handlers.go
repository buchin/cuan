package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

var fetchSettingsModelUsage = agent.FetchAccountModelUsage

func (s *Server) authenticateOwner(w http.ResponseWriter, r *http.Request) *auth.Owner {
	if s.authSvc == nil {
		respondJSONError(w, 503, "Owner authentication is unavailable")
		return nil
	}
	owner, err := s.authSvc.ValidateToken(r.Context(), auth.ExtractToken(r))
	if err != nil {
		respondJSONError(w, 401, "Masuk ke Cuan terlebih dahulu")
		return nil
	}
	return owner
}

func (s *Server) accountOwner(w http.ResponseWriter, r *http.Request) string {
	owner := s.authenticateOwner(w, r)
	if owner == nil {
		return ""
	}
	return owner.ID
}

// sanitizeAccounts returns account copies safe to send to a client: the encrypted
// key never leaves the server, only its masked hint does. Doing it in one place
// keeps every account response consistent instead of relying on each handler.
func sanitizeAccounts(accounts []*agent.ProviderAccount) []*agent.ProviderAccount {
	out := make([]*agent.ProviderAccount, 0, len(accounts))
	for _, a := range accounts {
		if a == nil {
			continue
		}
		copied := *a
		copied.EncryptedAPIKey = ""
		copied.OwnerID = ""
		out = append(out, &copied)
	}
	return out
}

func sanitizeAccount(a *agent.ProviderAccount) *agent.ProviderAccount {
	if a == nil {
		return nil
	}
	return sanitizeAccounts([]*agent.ProviderAccount{a})[0]
}

func (s *Server) handleListProviderAccounts(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	accounts, err := agent.ListProviderAccounts(owner)
	if err != nil {
		respondJSONError(w, 500, "Could not load accounts")
		return
	}
	out := sanitizeAccounts(accounts)
	if r.URL.Query().Get("quota") == "1" {
		// Enrich subscription brains with their binding-window remaining
		// percent — the exact metric lease-time deprioritization reads
		// (cached 60s, fetched in parallel, unknown stays nil). The terminal
		// brain menu orders candidates by it; other list consumers skip the
		// reads entirely.
		var wg sync.WaitGroup
		for _, a := range out {
			if !agent.IsSubscriptionQuotaAccount(a) {
				continue
			}
			wg.Add(1)
			go func(a *agent.ProviderAccount) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				if v, ok := agent.SubscriptionRemainingPercent(ctx, owner, a); ok {
					value := v
					a.QuotaRemainingPercent = &value
				} else if refreshed, err := agent.GetProviderAccount(owner, a.ID); err == nil && refreshed != nil && refreshed.State != a.State {
					a.State = refreshed.State
					a.Message = refreshed.Message
					a.VerifiedAt = refreshed.VerifiedAt
				}
			}(a)
		}
		wg.Wait()
	}
	respondJSON(w, 200, map[string]any{"accounts": out})
}
func (s *Server) handleCreateProviderAccount(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	var req struct {
		Label string `json:"label"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		respondJSONError(w, 400, "Invalid account name")
		return
	}
	a, err := agent.CreateProviderAccount(owner, req.Label)
	if err != nil {
		respondJSONError(w, 400, "Could not create the account. Enter a name of up to 100 characters.")
		return
	}
	respondJSON(w, 201, map[string]any{"account": sanitizeAccount(a)})
}
func (s *Server) handleProviderAccountAuthInit(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "accountID")
	if _, err := agent.GetProviderAccount(owner, id); err != nil {
		respondJSONError(w, 404, "Account not found")
		return
	}
	session, err := agent.StartProviderAccountAuth(r.Context(), owner, id)
	if err != nil {
		respondJSONError(w, 409, err.Error())
		return
	}
	respondJSON(w, 200, map[string]any{"account_id": id, "session_id": session.ID, "auth_url": session.AuthURL, "expires_at": session.CreatedAt.Add(agent.AntigravityAuthSessionLifetime), "authenticated": false, "verified": false})
}
func (s *Server) handleProviderAccountAuthCode(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "accountID")
	var req struct {
		SessionID   string `json:"session_id"`
		AcceptTerms bool   `json:"accept_provider_terms"`
		Code        string `json:"code"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil {
		respondJSONError(w, 400, "Invalid authorization code request")
		return
	}
	if r.URL.Query().Get("cancel") == "true" {
		if err := agent.CancelProviderAccountAuth(owner, id, req.SessionID); err != nil {
			respondJSONError(w, 404, "Sign-in session is unavailable")
			return
		}
		respondJSON(w, 200, map[string]any{"status": "cancelled"})
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		respondJSONError(w, 400, "Enter an authorization code")
		return
	}
	if err := agent.SubmitProviderAccountAuth(owner, id, req.SessionID, req.Code, req.AcceptTerms); err != nil {
		respondJSONError(w, 400, err.Error())
		return
	}
	a, err := agent.VerifyProviderAccount(r.Context(), owner, id)
	if err != nil {
		respondJSONError(w, 500, "Sign-in processed, but account status could not be saved. Reload the account list.")
		return
	}
	// Successful exchange and provider availability are distinct; quota never discards login.
	respondJSON(w, 200, map[string]any{"account": sanitizeAccount(a), "credentials_saved": a.CredentialsPresent})
}
func (s *Server) handleVerifyProviderAccount(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	if r.ContentLength != 0 {
		var req struct {
			FinishSetup bool `json:"finish_setup"`
			AcceptTerms bool `json:"accept_provider_terms"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil {
			respondJSONError(w, 400, "Invalid setup request")
			return
		}
		if req.FinishSetup {
			if err := agent.FinishProviderAccountSetup(r.Context(), owner, chi.URLParam(r, "accountID"), req.AcceptTerms); err != nil {
				respondJSONError(w, 409, err.Error())
				return
			}
		}
	}

	a, err := agent.VerifyProviderAccount(r.Context(), owner, chi.URLParam(r, "accountID"))
	if err != nil {
		respondJSONError(w, 404, "Account is unavailable for verification")
		return
	}
	respondJSON(w, 200, map[string]any{"account": sanitizeAccount(a)})
}

func (s *Server) handleProviderAccountFailover(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	var req struct {
		Enabled *bool   `json:"enabled"`
		ModelID *string `json:"model_id,omitempty"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil || req.Enabled == nil {
		respondJSONError(w, 400, "Choose whether this account can be used as a backup")
		return
	}
	id := chi.URLParam(r, "accountID")
	setPolicy := agent.SetProviderAccountFailover
	if strings.HasSuffix(r.URL.Path, "/model-fallback") {
		setPolicy = agent.SetProviderAccountModelFallback
	}
	profile, err := agent.GetProviderAccount(owner, id)
	if err != nil {
		respondJSONError(w, 404, "Account not found")
		return
	}
	if strings.HasSuffix(r.URL.Path, "/model-fallback") && req.ModelID != nil {
		model := strings.TrimSpace(*req.ModelID)
		if (*req.Enabled && model == "") || (!*req.Enabled && model != "") {
			respondJSONError(w, 400, "Choose a fallback model or disable fallback")
			return
		}
		if *req.Enabled {
			models, err := agent.ProviderAccountModels(r.Context(), owner, id)
			found := false
			for _, entry := range models {
				found = found || entry.ID == model
			}
			if err != nil || !found {
				respondJSONError(w, 409, "Choose a fallback from this account's native model catalog")
				return
			}
		}
		updated, err := agent.SetProviderAccountFallbackModel(owner, id, model)
		if err != nil {
			respondJSONError(w, 409, err.Error())
			return
		}
		respondJSON(w, 200, map[string]any{"account": sanitizeAccount(updated)})
		return
	}
	if !*req.Enabled {
		profile, err = setPolicy(owner, id, false)
		if err != nil {
			respondJSONError(w, 409, "Could not update backup account settings")
			return
		}
		respondJSON(w, 200, map[string]any{"account": sanitizeAccount(profile)})
		return
	}
	if s.agentRepo == nil {
		respondJSONError(w, 503, "Agent list is unavailable")
		return
	}
	// A brain with its own persona must still prove that persona is intact. A brain
	// without one — every API-key brain — has no connection to compare, and its
	// route eligibility is decided per agent when routes are built. Requiring a
	// binding here refused every enable attempt with 409 while the disable path
	// succeeded, so the checkbox could only ever be turned off.
	if profile.AgentID != "" || profile.ConnectionID != "" {
		registered, err := s.agentRepo.GetAgentByID(r.Context(), profile.AgentID)
		isCuanFacade := err == nil && registered != nil && (registered.ID == db.AgentIDCuan || registered.Name == db.DefaultAgentHandle || registered.Name == "@cuan")
		if err != nil || registered == nil || (!isCuanFacade && registered.ConnectionID != profile.ConnectionID) {
			respondJSONError(w, 409, "Account connection does not match its agent")
			return
		}
		if _, err := s.ownedAgentProfileHome(r.Context(), owner, registered); err != nil {
			respondJSONError(w, 409, "Account connection is unavailable")
			return
		}
	}
	profile, err = setPolicy(owner, id, *req.Enabled)
	if err != nil {
		// Surface the reason when it is actionable ("choose a fallback model
		// first"): a generic message left the owner with a rejected toggle and no
		// hint about what to do.
		message := err.Error()
		if message == "" {
			message = "Could not update backup account settings"
		}
		respondJSONError(w, 409, message)
		return
	}
	respondJSON(w, 200, map[string]any{"account": sanitizeAccount(profile)})
}

func (s *Server) handleProviderAccountUsage(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "accountID")
	account, err := agent.GetProviderAccount(owner, id)
	if err != nil {
		respondJSONError(w, 404, "Account not found")
		return
	}
	if account.IsCodexSubscription() {
		respondJSON(w, 200, agent.FetchCodexSubscriptionUsage(r.Context(), owner, account))
		return
	}
	if account.IsCommandCodeSubscription() {
		respondJSON(w, 200, agent.FetchCommandCodeSubscriptionUsage(r.Context(), owner, account))
		return
	}
	usage := fetchSettingsModelUsage(r.Context(), owner, id)
	_, _ = agent.ReconcileQuotaLimitedFromUsage(owner, id, usage)
	respondJSON(w, 200, usage)
}

func (s *Server) handleProviderAccountModels(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "accountID")
	if _, err := agent.GetProviderAccount(owner, id); err != nil {
		respondJSONError(w, http.StatusNotFound, "Account not found")
		return
	}
	models, err := agent.ProviderAccountModels(r.Context(), owner, id)
	if err != nil {
		respondJSONError(w, http.StatusConflict, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleDeleteProviderAccount(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "accountID")
	force := r.URL.Query().Get("force") == "true"
	if err := agent.DeleteProviderAccount(owner, id, force); err != nil {
		if errors.Is(err, agent.ErrAccountBusy) {
			respondJSONError(w, http.StatusConflict, "This AI account is in use. Wait for its active work to finish, then disconnect.")
		} else if errors.Is(err, agent.ErrAccountNotFound) {
			respondJSONError(w, http.StatusNotFound, "AI account not found")
		} else {
			respondJSONError(w, http.StatusBadRequest, "Could not disconnect this account. Try again.")
		}
		return
	}
	respondJSON(w, 200, map[string]any{"status": "deleted", "id": id})
}

func (s *Server) handleUpdateProviderAccountSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerRole(w, r) {
		return
	}
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	id := chi.URLParam(r, "accountID")
	if _, err := agent.GetProviderAccount(owner, id); err != nil {
		respondJSONError(w, 404, "Account not found")
		return
	}
	var input struct {
		Label           string  `json:"label"`
		Model           string  `json:"model_id"`
		ReasoningEffort *string `json:"reasoning_effort,omitempty"`
		// An API-key brain can point somewhere else: a new key or a different
		// gateway is a normal edit, not a reconnect. Both are optional so the model
		// picker keeps working without touching the credential.
		APIKey  *string `json:"api_key,omitempty"`
		BaseURL *string `json:"base_url,omitempty"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil {
		respondJSONError(w, 400, "Enter valid brain settings")
		return
	}
	updated, err := agent.UpdateProviderAccountModelSettings(r.Context(), owner, id, input.Label, input.Model, input.ReasoningEffort)
	if err != nil {
		respondJSONError(w, 400, err.Error())
		return
	}
	if input.APIKey != nil || input.BaseURL != nil {
		changed, credErr := agent.UpdateBYOKCredential(owner, id, input.APIKey, input.BaseURL)
		if credErr != nil {
			respondJSONError(w, 400, credErr.Error())
			return
		}
		updated = changed
	}
	if updated.State == "quota_limited" && updated.ModelID != "" {
		usage := fetchSettingsModelUsage(r.Context(), owner, id)
		updated, err = agent.ReconcileSelectedModelQuota(owner, id, usage)
		if err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "Model settings saved, but quota status could not be confirmed")
			return
		}
	}
	respondJSON(w, 200, map[string]any{"account": sanitizeAccount(updated)})
}

func (s *Server) handleProviderAccountRouting(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerRole(w, r) {
		return
	}
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	var input struct {
		FreeModelID  *string `json:"free_model_id"`
		AllowMetered *bool   `json:"allow_metered_routing"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || (input.FreeModelID == nil && input.AllowMetered == nil) {
		respondJSONError(w, 400, "Choose a free model or set metered routing permission")
		return
	}
	account, err := agent.SetProviderAccountRouting(owner, chi.URLParam(r, "accountID"), input.FreeModelID, input.AllowMetered)
	if errors.Is(err, agent.ErrAccountNotFound) {
		respondJSONError(w, 404, "Account not found")
		return
	}
	if err != nil {
		respondJSONError(w, 409, err.Error())
		return
	}
	respondJSON(w, 200, map[string]any{"account": sanitizeAccount(account)})
}
