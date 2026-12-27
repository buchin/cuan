package agentapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

// handleListAgentConnections lists agent connections (?user_id=, ?provider=, ?status=, ?limit=, ?offset=).
// Route: GET /api/agent-connections
// Aliases: GET /api/v1/agent-connections, GET /api/agents/connections, GET /api/v1/agents/connections
func (h *Handler) HandleListAgentConnections(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	q := r.URL.Query()
	filter := db.AgentConnectionFilter{
		UserID:   strings.TrimSpace(q.Get("user_id")),
		Provider: strings.TrimSpace(q.Get("provider")),
		Status:   strings.TrimSpace(q.Get("status")),
	}

	if limitStr := strings.TrimSpace(q.Get("limit")); limitStr != "" {
		if limit, err := strconv.Atoi(limitStr); err == nil && limit > 0 {
			filter.Limit = limit
		}
	}
	if offsetStr := strings.TrimSpace(q.Get("offset")); offsetStr != "" {
		if offset, err := strconv.Atoi(offsetStr); err == nil && offset >= 0 {
			filter.Offset = offset
		}
	}

	connections, err := h.AgentRepo.ListConnections(r.Context(), filter)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list connections: "+err.Error())
		return
	}

	total, err := h.AgentRepo.CountConnections(r.Context(), filter)
	if err != nil {
		total = len(connections)
	}

	dtos := make([]db.AgentConnectionDTO, len(connections))
	for i, c := range connections {
		dtos[i] = c.ToDTO()
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "success",
		"connections": dtos,
		"count":       len(dtos),
		"total":       total,
	})
}

// handleCreateAgentConnection creates a new agent provider connection with AES-256-GCM encrypted credentials.
// Route: POST /api/agent-connections
// Aliases: POST /api/v1/agent-connections, POST /api/agents/connections, POST /api/v1/agents/connections
func (h *Handler) HandleCreateAgentConnection(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	var req CreateAgentConnectionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		userID = "default"
	}

	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider == "" {
		provider = db.DefaultConnectionProvider
	}

	rawSecret := strings.TrimSpace(req.APIKey)
	if rawSecret == "" {
		rawSecret = strings.TrimSpace(req.Credentials)
	}
	if rawSecret == "" && (req.AuthType == "cli_login" || req.AuthType == "oauth" || provider == "antigravity" || provider == "gemini-cli" || provider == "claude-cli" || req.SessionToken != "") {
		if req.SessionToken != "" {
			rawSecret = req.SessionToken
		} else {
			rawSecret = "cuan_cli_session_" + db.GenerateUUID()
		}
		if req.PlanHint == "" {
			req.PlanHint = "Host server session (no API key)"
		}
	}

	encryptedCredentials := strings.TrimSpace(req.CredentialsEncrypted)
	if encryptedCredentials == "" && rawSecret != "" {
		encrypted, err := agent.EncryptCredential(rawSecret)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to encrypt credentials: "+err.Error())
			return
		}
		encryptedCredentials = encrypted
	}

	if encryptedCredentials == "" {
		respondJSONError(w, http.StatusBadRequest, "api_key or credentials are required")
		return
	}

	status := db.ConnectionStatusActive
	if req.Status != "" {
		norm, err := db.NormalizeConnectionStatus(req.Status)
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		status = norm
	}

	planHint := strings.TrimSpace(req.PlanHint)

	// If verify_now requested, probe connection before persistence
	var probeResult *agent.ConnectionProbeResult
	if req.VerifyNow && rawSecret != "" {
		reg := h.ProviderRegistry()
		if reg == nil {
			reg = agent.DefaultRegistry()
		}
		prov, err := reg.Get(provider)
		if err != nil {
			respondJSONError(w, http.StatusBadRequest, "unsupported provider: "+provider)
			return
		}

		probe, err := prov.VerifyConnection(r.Context(), rawSecret)
		probeResult = probe
		if err != nil || (probe != nil && !probe.Valid) {
			status = db.ConnectionStatusInvalid
			errMsg := "connection verification failed"
			if probe != nil && probe.ErrorMessage != "" {
				errMsg = probe.ErrorMessage
			} else if err != nil {
				errMsg = err.Error()
			}
			respondJSON(w, http.StatusUnprocessableEntity, map[string]interface{}{
				"status":   "failed",
				"verified": false,
				"error":    errMsg,
				"probe":    probeResult,
			})
			return
		}

		if probe != nil && probe.PlanHint != "" && planHint == "" {
			planHint = probe.PlanHint
		}
	}

	connID := strings.TrimSpace(req.ID)
	if connID == "" {
		connID = db.GenerateUUID()
	}

	connEntity := &db.AgentConnection{
		ID:                   connID,
		UserID:               userID,
		Provider:             provider,
		CredentialsEncrypted: encryptedCredentials,
		PlanHint:             planHint,
		Status:               status,
	}

	if err := h.AgentRepo.CreateConnection(r.Context(), connEntity); err != nil {
		if errors.Is(err, db.ErrDuplicateConnection) {
			respondJSONError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, db.ErrEmptyUserID) || errors.Is(err, db.ErrInvalidConnectionStatus) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create connection: "+err.Error())
		return
	}

	resp := map[string]interface{}{
		"status":     "success",
		"connection": connEntity.ToDTO(),
	}
	if probeResult != nil {
		resp["probe"] = probeResult
		resp["verified"] = probeResult.Valid
	}

	respondJSON(w, http.StatusCreated, resp)
}

// handleGetAgentConnection retrieves a single agent connection by ID.
// Route: GET /api/agent-connections/{id}
// Aliases: GET /api/v1/agent-connections/{id}, GET /api/agents/connections/{id}, GET /api/v1/agents/connections/{id}
func (h *Handler) HandleGetAgentConnection(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "connection id is required")
		return
	}

	conn, err := h.AgentRepo.GetConnectionByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentConnectionNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent connection not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get connection: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":     "success",
		"connection": conn.ToDTO(),
	})
}

// handleDeleteAgentConnection deletes an agent connection by ID.
// Route: DELETE /api/agent-connections/{id}
// Aliases: DELETE /api/v1/agent-connections/{id}, DELETE /api/agents/connections/{id}, DELETE /api/v1/agents/connections/{id}
func (h *Handler) HandleDeleteAgentConnection(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "connection id is required")
		return
	}

	if err := h.AgentRepo.DeleteConnection(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrAgentConnectionNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent connection not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to delete connection: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "agent connection deleted successfully",
	})
}

// handleVerifyAgentConnection tests and verifies an existing agent connection.
// Route: POST /api/agent-connections/{id}/verify
// Aliases: POST /api/v1/agent-connections/{id}/verify, POST /api/agents/connections/{id}/verify, POST /api/v1/agents/connections/{id}/verify
func (h *Handler) HandleVerifyAgentConnection(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "connection id is required")
		return
	}

	conn, err := h.AgentRepo.GetConnectionByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentConnectionNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent connection not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get connection: "+err.Error())
		return
	}

	if conn.CredentialsEncrypted == "" {
		respondJSONError(w, http.StatusBadRequest, "connection does not contain encrypted credentials")
		return
	}

	decryptedKey, err := agent.DecryptCredential(conn.CredentialsEncrypted)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to decrypt connection credentials: "+err.Error())
		return
	}

	reg := h.ProviderRegistry()
	if reg == nil {
		reg = agent.DefaultRegistry()
	}

	prov, err := reg.Get(conn.Provider)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, "unsupported provider: "+conn.Provider)
		return
	}

	probe, err := prov.VerifyConnection(r.Context(), decryptedKey)
	if err != nil || (probe != nil && !probe.Valid) {
		conn.Status = db.ConnectionStatusInvalid
		_ = h.AgentRepo.UpdateConnection(r.Context(), conn)

		errMsg := "verification failed"
		if probe != nil && probe.ErrorMessage != "" {
			errMsg = probe.ErrorMessage
		} else if err != nil {
			errMsg = err.Error()
		}

		respondJSON(w, http.StatusOK, map[string]interface{}{
			"status":     "failed",
			"verified":   false,
			"error":      errMsg,
			"probe":      probe,
			"connection": conn.ToDTO(),
		})
		return
	}

	// Update connection to active and apply plan hint if discovered
	conn.Status = db.ConnectionStatusActive
	if probe != nil && probe.PlanHint != "" {
		conn.PlanHint = probe.PlanHint
	}
	if err := h.AgentRepo.UpdateConnection(r.Context(), conn); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to update connection status: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":     "success",
		"verified":   true,
		"probe":      probe,
		"connection": conn.ToDTO(),
	})
}

// handleConnectCLIAgent registers an agent and its connection without a raw API Key.
// Route: POST /api/v1/agents/connect-cli, POST /api/agents/connect-cli
func (h *Handler) HandleConnectCLIAgent(w http.ResponseWriter, r *http.Request) {
	if !h.RequireOAuthOwner(w, r) {
		return
	}
	if h.AgentRepo == nil || h.ProjectStudioRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Agent registry or Inbox storage is unavailable")
		return
	}

	var req struct {
		Name         string `json:"name"`
		Handle       string `json:"handle"`
		Provider     string `json:"provider"`
		ModelID      string `json:"model_id"`
		Role         string `json:"role"`
		SystemPrompt string `json:"system_prompt"`
		AuthType     string `json:"auth_type"`
		SessionToken string `json:"session_token"`
		AccountID    string `json:"account_id"`
		BaseURL      string `json:"base_url"`
		CustomAPIKey string `json:"custom_api_key"`
		CustomModel  string `json:"custom_model"`
		ContextLimit int    `json:"context_limit"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if req.CustomAPIKey != "" && req.SessionToken == "" {
		req.SessionToken = req.CustomAPIKey
	}
	if req.CustomModel != "" && req.ModelID == "" {
		req.ModelID = req.CustomModel
	}
	if req.AuthType == "custom" {
		req.AuthType = "byok"
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		respondJSONError(w, http.StatusBadRequest, "agent name is required")
		return
	}

	handle := strings.TrimSpace(req.Handle)
	if handle == "" {
		handle = "@" + strings.ToLower(strings.ReplaceAll(name, " ", "_"))
	}
	if !strings.HasPrefix(handle, "@") {
		handle = "@" + handle
	}

	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider == "" {
		provider = "antigravity"
	}

	if provider == agent.ProviderOpenAI {
		provider = agent.HarnessCodex
	}

	ownerID := "default"
	var profile *agent.ProviderAccount
	isCommandCode := provider == "commandcode"
	isOpenCode := provider == "opencode"
	isCLIHarness := provider == "claude" || provider == "codex" || provider == "grok" || provider == "xai" || isCommandCode || isOpenCode
	if provider == "agy" || provider == "antigravity" || isCLIHarness {
		ownerID = h.AccountOwner(w, r)
		if ownerID == "" {
			return
		}
		if isCLIHarness && (req.AuthType == "byok" || req.SessionToken != "") {
			// Custom provider BYOK: store the user's API key encrypted in ProviderAccount.
			// No CLI OAuth flow is involved; credentials belong to the user.
		} else if isCLIHarness && (req.AuthType == "subscription" || req.SessionToken == "") {
			// Subscription connect: CLI handles its own authentication.
			// No provider account / Google OAuth flow is involved.
		} else {
			var err error
			profile, err = agent.GetProviderAccount(ownerID, req.AccountID)
			if err != nil || profile.Legacy || !profile.CredentialsPresent {
				respondJSONError(w, http.StatusConflict, "Complete sign-in for this agent first")
				return
			}
		}
	}
	modelID := strings.TrimSpace(req.ModelID)
	if modelID == "" {
		modelID = "default"
	}

	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = "Development Team (Worker)"
	}

	if provider == agent.HarnessCodex {
		if strings.TrimSpace(req.SessionToken) == "" {
			respondJSONError(w, http.StatusBadRequest, "Enter an API key to connect Codex.")
			return
		}
		probe := agent.ProbeCodexConnection(r.Context(), strings.TrimSpace(req.SessionToken), strings.TrimSpace(req.BaseURL), modelID)
		if !probe.Available {
			respondJSONError(w, http.StatusBadGateway, probe.Message)
			return
		}
	}

	// OAuth credentials remain in the CLI-owned credential store; do not invent a token.
	var encryptedToken string
	if isCLIHarness && (req.AuthType == "byok" || req.SessionToken != "") {
		apiKey := strings.TrimSpace(req.SessionToken)
		if isCommandCode && len(apiKey) < 8 {
			respondJSONError(w, http.StatusBadRequest, "CommandCode API key is required for custom provider BYOK (at least 8 characters)")
			return
		} else if len(apiKey) < 4 {
			respondJSONError(w, http.StatusBadRequest, "API key is required for custom provider BYOK")
			return
		}
		var err error
		encryptedToken, err = agent.EncryptCredential(apiKey)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "Failed to protect credential")
			return
		}
		// The credential and endpoint are stored on this brain's own account. A
		// provider may own several brains — a free gateway and a paid one, for
		// example — and the per-provider store can only remember one of them, so
		// saving there made the second brain silently replace the first. The store
		// is still updated when this is the provider's only brain, so older readers
		// and the single-account layout keep working.
		modelHint := ""
		if req.ModelID != "" && req.ModelID != "default" {
			modelHint = req.ModelID
		}
		if byokAccount, accErr := agent.EnsureBYOKProviderAccountWithCredential(ownerID, provider, name, modelHint, strings.TrimSpace(req.BaseURL), apiKey); accErr == nil && byokAccount != nil {
			byokAccount.EncryptedAPIKey = encryptedToken
			byokAccount.BaseURL = strings.TrimSpace(req.BaseURL)
			if modelHint != "" {
				byokAccount.ModelID = modelHint
			}
			if err := agent.SaveProviderAccountCredential(byokAccount); err == nil {
				profile = byokAccount
			}
			if h.AIProviderStore() != nil && agent.IsSoleBYOKBrain(ownerID, provider) {
				_ = h.AIProviderStore().SaveConfig(agent.AIProviderConfig{
					ID:              provider,
					Mode:            "byok",
					EncryptedAPIKey: encryptedToken,
					BaseURL:         strings.TrimSpace(req.BaseURL),
					DefaultModel:    modelID,
					Enabled:         true,
				})
			}
		}
		if provider == agent.HarnessCodex && profile == nil {
			respondJSONError(w, http.StatusInternalServerError, "Could not save the verified Codex account. Try again.")
			return
		}
	} else if isCLIHarness && (req.AuthType == "subscription" || req.SessionToken == "") {
		// Subscription connect: no token to encrypt; the CLI signs in through its
		// own login into the brain's private HOME. Every subscription brain still
		// gets a real account bound 1:1 (CommandCode reuses the owner's existing
		// brain; CLI harnesses materialize a fresh acct_ account), so the agent
		// joins the pool and chat, tasks and terminals can lease it. Without the
		// binding the agent existed but never joined the pool.
		modelHint := ""
		if req.ModelID != "" && req.ModelID != "default" {
			modelHint = req.ModelID
		}
		var subAccount *agent.ProviderAccount
		var subErr error
		if isCommandCode {
			subAccount, subErr = agent.EnsureCommandCodeAccount(ownerID, name, modelHint)
		} else {
			subAccount, subErr = agent.EnsureCLIHarnessSubscriptionAccount(ownerID, provider, name, modelHint)
		}
		if subErr == nil && subAccount != nil {
			if subAccount.ModelID == "" && modelHint != "" {
				subAccount.ModelID = modelHint
			}
			profile = subAccount
		}
	} else if req.SessionToken != "" && provider != "agy" && provider != "antigravity" {
		var err error
		encryptedToken, err = agent.EncryptCredential(strings.TrimSpace(req.SessionToken))
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "Failed to protect credential")
			return
		}
	}

	// A brain whose account had to be distinguished from another brain of the
	// same provider (a second gateway added under the provider's default name,
	// or a second subscription brain) must not reuse the existing persona
	// either. The Add form defaults the handle to the provider's own name, and
	// reusing agent_opencode overwrote that agent's connection with the new
	// gateway's credential — the first brain disappeared from both the account
	// list and its agent while looking like a successful "update". A
	// distinguished brain gets a persona derived from its account id suffix; an
	// exact retry re-derives the same persona and is reconciled by the
	// existing-agent path below.
	if profile != nil && strings.Contains(profile.ID, "_") {
		clean := strings.ReplaceAll(strings.TrimPrefix(handle, "@"), "-", "_")
		generic := clean == provider || clean == strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), " ", "_")
		agentTaken := false
		// Existence must be the exact row: GetAgentByID resolves unknown ids
		// onto @cuan (runtime aliasing), so it reports every persona as taken
		// and connect could never mint a new brain against the SQL store.
		if h.AgentRepo.HasAgentRow(r.Context(), "agent_"+clean) && profile.AgentID != "agent_"+clean {
			agentTaken = true
		}
		// Only a distinguished brain needs a derived persona: one whose account
		// id carries a discriminator (byok_<provider>_<slug>, or any acct_
		// subscription account, which is always its own brain), or one whose
		// generic handle is already taken by another brain's persona. The
		// first, undifferentiated BYOK brain (byok_<provider>, no slug, handle
		// free) keeps the plain persona agent_<provider> — deriving one from
		// the absence of a slug turned it into agent_<provider>_subscription
		// on its very first connect. Generic-ness alone is not a reason to
		// rename: the Add form defaults every brain to the provider's name.
		suffix := h.AccountPersonaSuffix(profile.ID)
		distinguished := suffix != "" || strings.HasPrefix(profile.ID, "acct_")
		if (generic && distinguished) || agentTaken {
			if suffix == "" && strings.HasPrefix(profile.ID, "acct_") {
				suffix = strings.TrimPrefix(profile.ID, "acct_")
				if len(suffix) > 8 {
					suffix = suffix[:8]
				}
			}
			base := clean
			if suffix != "" {
				if base == suffix {
					base = provider + "_" + suffix
				}
				if !strings.HasSuffix(base, "_"+suffix) {
					base = base + "_" + suffix
				}
			} else if base == provider {
				base = provider + "_subscription"
			}
			handle = "@" + base
		}
	}

	// 1. Create / Persist Agent
	cleanHandle := strings.TrimPrefix(handle, "@")
	cleanHandle = strings.ReplaceAll(cleanHandle, "-", "_")
	agentID := "agent_" + cleanHandle
	// A deleted persona may leave a retained connection/history. Do not reuse its ID.
	connID := "conn_" + db.GenerateUUID()
	if profile != nil {
		connID = "conn_profile_" + db.GenerateUUID()
	}
	// The existing 19-migration schema persists the CLI connection link in model_id for agy.
	// For CommandCode, store the selected model ID (or default) so model selection & vision check work.
	if provider == "agy" || provider == "antigravity" {
		modelID = connID
	} else if isCommandCode {
		if req.ModelID != "" && req.ModelID != "default" {
			modelID = req.ModelID
		} else {
			modelID = "commandcode-default"
		}
	} else if provider == "claude" || provider == "codex" || provider == "grok" || provider == "xai" || provider == "opencode" {
		if req.ModelID != "" && req.ModelID != "default" {
			modelID = req.ModelID
		} else {
			switch provider {
			case "claude":
				modelID = "claude-sonnet-5-5"
			case "codex":
				modelID = "default"
			case "grok", "xai":
				modelID = "grok-4.7"
			case "opencode":
				modelID = "deepseek/deepseek-r1"
			default:
				modelID = "default"
			}
		}
	}
	agentDisplayName := handle
	if name != handle {
		agentDisplayName = fmt.Sprintf("%s (%s)", name, handle)
	}

	planHint := "Host server session (no API key)"
	if isCommandCode {
		if encryptedToken != "" {
			planHint = "CommandCode custom provider (BYOK)"
		} else {
			planHint = "CommandCode subscription"
		}
	} else if provider == "claude" {
		if encryptedToken != "" {
			planHint = "Claude Code custom provider (BYOK)"
		} else {
			planHint = "Claude Code subscription"
		}
	} else if provider == agent.HarnessCodex {
		planHint = "Codex custom provider (BYOK)"
	} else if provider == "grok" || provider == "xai" {
		if encryptedToken != "" {
			planHint = "Grok custom provider (BYOK)"
		} else {
			planHint = "Grok subscription"
		}
	} else if provider == "opencode" {
		if encryptedToken != "" {
			planHint = "OpenCode custom provider (BYOK)"
		} else {
			planHint = "OpenCode subscription"
		}
	}

	// Exact-row lookup, not GetAgentByID: the alias-resolving read falls back
	// to @cuan for unknown ids, which made every brand-new persona look
	// already taken ("Agent name is already in use") against the SQL store.
	if existing, err := h.AgentRepo.GetAgentByRowID(r.Context(), agentID); err == nil {
		// A client may retry after the successful response was lost. Reconcile
		// only the same dedicated binding, never another agent or account.
		if profile != nil && profile.AgentID == agentID && profile.ConnectionID == existing.ConnectionID {
			if conn, err := h.AgentRepo.GetConnectionByID(r.Context(), existing.ConnectionID); err == nil && conn.UserID == ownerID {
				rooms, err := h.ProjectStudioRepo.ListAllRooms(r.Context())
				if err == nil {
					for _, room := range rooms {
						if room.Topic == "agent:"+agentID {
							respondJSON(w, http.StatusOK, map[string]any{"status": "success", "agent": existing.ToDTO(), "connection": conn.ToDTO(), "conversation_id": room.ID, "room_id": room.ID, "provider": provider, "handle": handle, "message": "Agent already saved"})
							return
						}
					}
				}
			}
		}
		if isCLIHarness && existing.ConnectionID != "" {
			if conn, err := h.AgentRepo.GetConnectionByID(r.Context(), existing.ConnectionID); err == nil && conn.UserID == ownerID {
				if encryptedToken != "" {
					conn.CredentialsEncrypted = encryptedToken
					conn.PlanHint = planHint
					conn.Status = db.ConnectionStatusActive
					conn.UpdatedAt = time.Now().UTC()
					_ = h.AgentRepo.UpdateConnection(r.Context(), conn)
				}
				if modelID != "" && modelID != "default" {
					existing.ModelID = modelID
				}
				existing.UpdatedAt = time.Now().UTC()
				_ = h.AgentRepo.UpdateAgent(r.Context(), existing)
				rooms, _ := h.ProjectStudioRepo.ListAllRooms(r.Context())
				roomID := ""
				for _, room := range rooms {
					if room.Topic == "agent:"+agentID {
						roomID = room.ID
						break
					}
				}
				respondJSON(w, http.StatusOK, map[string]any{
					"status":          "success",
					"agent":           existing.ToDTO(),
					"connection":      conn.ToDTO(),
					"conversation_id": roomID,
					"room_id":         roomID,
					"provider":        provider,
					"handle":          handle,
					"message":         "Agent connection updated",
				})
				return
			}
		}
		respondJSONError(w, http.StatusConflict, "Agent name is already in use. Choose another name.")
		return
	}

	committed := false
	if profile != nil {
		if err := agent.BindProviderAccount(ownerID, profile.ID, agentID, connID); err != nil {
			respondJSONError(w, http.StatusConflict, err.Error())
			return
		}
		// Secondary or newly connected accounts default to active backup & model fallback
		// so quota failover works seamlessly without requiring non-developer users
		// to manually find and toggle checkboxes.
		if accounts, err := agent.ListProviderAccounts(ownerID); err == nil && len(accounts) > 1 {
			_, _ = agent.SetProviderAccountFailover(ownerID, profile.ID, true)
			_, _ = agent.SetProviderAccountModelFallback(ownerID, profile.ID, true)
		}
		defer func() {
			if !committed {
				agent.UnbindProviderAccount(ownerID, profile.ID, agentID, connID)
			}
		}()
	}

	agentEntity := &db.Agent{
		ID:           agentID,
		Name:         agentDisplayName,
		Harness:      provider,
		ConnectionID: connID,
		Enabled:      true,
		Avatar:       "🤖",
		Role:         role,
		SystemPrompt: req.SystemPrompt,
		ModelID:      modelID,
		Provider:     provider,
		Status:       db.AgentStatusActive,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}

	if err := h.AgentRepo.CreateAgent(r.Context(), agentEntity); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to create agent: "+err.Error())
		return
	}

	// 2. Create / Persist Connection
	connEntity := &db.AgentConnection{
		ID:                   connID,
		UserID:               ownerID,
		Provider:             provider,
		CredentialsEncrypted: encryptedToken,
		PlanHint:             planHint,
		Status:               db.ConnectionStatusActive,
		CreatedAt:            time.Now().UTC(),
		UpdatedAt:            time.Now().UTC(),
	}
	if err := h.AgentRepo.CreateConnection(r.Context(), connEntity); err != nil {
		h.RollbackAgentRegistration(agentID, connID, false)
		respondJSONError(w, http.StatusInternalServerError, "Could not save the agent. Try again.")
		return
	}

	// 3. Ensure a room in projectStudioRepo for direct chat with this agent
	var roomID string
	if h.ProjectStudioRepo != nil {
		if allRooms, err := h.ProjectStudioRepo.ListAllRooms(r.Context()); err == nil {
			for _, rm := range allRooms {
				if rm.Topic == "agent:"+agentID || rm.Title == agentDisplayName {
					roomID = rm.ID
					break
				}
			}
		}
		if roomID == "" {
			roomID = db.GenerateUUID()
			now := time.Now().UTC()
			if err := h.ProjectStudioRepo.CreateRoom(r.Context(), &db.ProjectRoom{
				ID:        roomID,
				ProjectID: "default",
				Title:     agentDisplayName,
				Topic:     "agent:" + agentID,
				CreatedAt: now,
				UpdatedAt: now,
			}); err != nil {
				h.RollbackAgentRegistration(agentID, connID, true)
				respondJSONError(w, http.StatusInternalServerError, "Could not save the agent to Inbox. Try again.")
				return
			}
		}
	} else {
		roomID = db.GenerateUUID()
	}

	committed = true
	dto := agentEntity.ToDTO()
	if isCLIHarness {
		if encryptedToken != "" {
			dto.AuthType = "byok"
		} else {
			dto.AuthType = "subscription"
		}
	}
	respondJSON(w, http.StatusCreated, map[string]interface{}{
		"status":          "success",
		"agent":           dto,
		"connection":      connEntity.ToDTO(),
		"handle":          handle,
		"provider":        provider,
		"room_id":         roomID,
		"conversation_id": roomID,
		"auth_model":      "cuan_cli_session",
		"message":         "Agent connected successfully via CLI login without API Key",
	})
}
