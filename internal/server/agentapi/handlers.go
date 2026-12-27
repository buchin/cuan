package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/go-chi/chi/v5"
)

// Handler exposes agent persona, provider connection, and CLI harness auth HTTP handlers.
type Handler struct {
	AgentRepo                      db.AgentRepository
	ProjectStudioRepo              db.ProjectStudioRepository
	AuthSvc                        *auth.Service
	ProviderRegistry               func() *agent.ProviderRegistry
	CatalogCache                   func() *agent.ModelCatalogCache
	AIProviderStore                func() *agent.AIProviderStore
	AccountOwner                   func(http.ResponseWriter, *http.Request) string
	RequireOwnerRole               func(http.ResponseWriter, *http.Request) bool
	AgentProfileHome               func(context.Context, *db.Agent) (string, error)
	RollbackAgentRegistration      func(agentID, connectionID string, connectionCreated bool)
	AccountPersonaSuffix           func(accountID string) string
	OnboardingRuntimePrerequisites func() map[string]any
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// ============================================================================
// Agent Personas Handlers
// ============================================================================

// handleListAgents lists agents with optional filters (?provider=, ?status=, ?role=, ?search=, ?limit=, ?offset=).
// Route: GET /api/agents
// Aliases: GET /api/v1/agents
func (h *Handler) HandleListAgents(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	q := r.URL.Query()
	filter := db.AgentFilter{
		Provider: strings.TrimSpace(q.Get("provider")),
		Status:   strings.TrimSpace(q.Get("status")),
		Role:     strings.TrimSpace(q.Get("role")),
		Search:   strings.TrimSpace(q.Get("search")),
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

	agents, err := h.AgentRepo.ListAgents(r.Context(), filter)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Agent list is unavailable. Try again later")
		return
	}

	total, err := h.AgentRepo.CountAgents(r.Context(), filter)
	if err != nil {
		total = len(agents)
	}

	type rosterAgent struct {
		db.AgentDTO
		ConnectionState string     `json:"connection_state"`
		LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
		VerifiedAt      *time.Time `json:"verified_at,omitempty"`
	}
	dtos := make([]rosterAgent, len(agents))
	ownerID := ""
	if h.AuthSvc != nil {
		if owner, err := h.AuthSvc.ValidateToken(r.Context(), auth.ExtractToken(r)); err == nil {
			ownerID = owner.ID
		}
	}
	var commandCodeConn *db.AgentConnection
	if ownerID != "" {
		if userConn, err := h.AgentRepo.GetConnectionByUserAndProvider(r.Context(), ownerID, "commandcode"); err == nil && userConn != nil && userConn.CredentialsEncrypted != "" {
			commandCodeConn = userConn
		}
	}
	cachedConnByID := make(map[string]*db.AgentConnection)
	getConnByID := func(connID string) *db.AgentConnection {
		if connID == "" {
			return nil
		}
		if c, found := cachedConnByID[connID]; found {
			return c
		}
		if conn, err := h.AgentRepo.GetConnectionByID(r.Context(), connID); err == nil && conn != nil {
			cachedConnByID[connID] = conn
			return conn
		}
		cachedConnByID[connID] = nil
		return nil
	}
	var cachedAccounts []*agent.ProviderAccount
	var accountsLoaded bool
	getAccounts := func() []*agent.ProviderAccount {
		if !accountsLoaded {
			accountsLoaded = true
			if ownerID != "" {
				cachedAccounts, _ = agent.ListProviderAccounts(ownerID)
			}
		}
		return cachedAccounts
	}

	for i, a := range agents {
		status := agent.LegacyConnectionVerification(ownerID, a.ID, a.ConnectionID)
		state := status.State
		checkedAt, verifiedAt := status.LastCheckedAt, status.VerifiedAt
		dto := a.ToDTO()
		if a.Harness == "commandcode" || a.Provider == "commandcode" {
			conn := getConnByID(a.ConnectionID)
			if (conn == nil || conn.CredentialsEncrypted == "") && commandCodeConn != nil {
				conn = commandCodeConn
			}
			if conn != nil && conn.CredentialsEncrypted != "" {
				dto.AuthType = "byok"
			} else {
				dto.AuthType = "subscription"
			}
			if conn != nil && conn.Status == db.ConnectionStatusActive {
				state = "verified"
				checkedAt = &conn.UpdatedAt
				verifiedAt = &conn.UpdatedAt
			}
		} else if strings.HasPrefix(a.ConnectionID, "conn_profile_") {
			state = "login_required"
			conn := getConnByID(a.ConnectionID)
			if conn != nil && conn.UserID == ownerID {
				_, bindingErr := h.AgentProfileHome(r.Context(), &a)
				if profile, err := agent.ProviderAccountForConnection(ownerID, a.ID, conn.ID); err == nil && bindingErr == nil {
					state = profile.State
					checkedAt, verifiedAt = profile.LastCheckedAt, profile.VerifiedAt
					if state == "quota_limited" || state == "unavailable" {
						for _, p := range getAccounts() {
							if p.ID != conn.ID && p.AllowFailover && p.CredentialsPresent && p.State != "quota_limited" && p.State != "login_required" && p.State != "unavailable" {
								state = "verified"
								break
							}
						}
					}
				}
			}
		}
		dtos[i] = rosterAgent{AgentDTO: dto, ConnectionState: state, LastCheckedAt: checkedAt, VerifiedAt: verifiedAt}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status": "success",
		"agents": dtos,
		"count":  len(dtos),
		"total":  total,
	})
}

// handleCreateAgent registers a new agent persona.
// Route: POST /api/agents
// Aliases: POST /api/v1/agents
func (h *Handler) HandleCreateAgent(w http.ResponseWriter, r *http.Request) {
	if !h.RequireOwnerRole(w, r) {
		return
	}
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	var input db.CreateAgentInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if err := input.Validate(); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if input.Harness == "agy" || input.Provider == "agy" || input.Provider == "antigravity" {
		if !h.RequireOAuthOwner(w, r) {
			return
		}
		respondJSONError(w, http.StatusConflict, "Use Add agent to connect this agent account")
		return
	}
	entity, err := input.ToEntity()
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.AgentRepo.CreateAgent(r.Context(), entity); err != nil {
		if errors.Is(err, db.ErrDuplicateAgent) {
			respondJSONError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, db.ErrEmptyAgentName) || errors.Is(err, db.ErrInvalidAgentStatus) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to create agent: "+err.Error())
		return
	}

	// S23: Securely store credentials / connection configuration
	connID := entity.ConnectionID
	if connID == "" {
		connID = "conn_" + entity.ID
		entity.ConnectionID = connID
		_ = h.AgentRepo.UpdateAgent(r.Context(), entity)
	}

	var encryptedCred string

	planHint := "Host server session (no API key)"
	switch entity.Harness {
	case "agy":
		planHint = "Antigravity CLI session"
	case "claude":
		planHint = "Claude CLI session"
	case "codex":
		planHint = "Codex CLI session"
	case "custom":
		planHint = "Custom model session"
	}

	conn := &db.AgentConnection{
		ID:                   connID,
		UserID:               "default",
		Provider:             entity.Harness,
		CredentialsEncrypted: encryptedCred,
		PlanHint:             planHint,
		Status:               db.ConnectionStatusActive,
		CreatedAt:            time.Now().UTC(),
		UpdatedAt:            time.Now().UTC(),
	}
	_ = h.AgentRepo.CreateConnection(r.Context(), conn)

	// Ensure direct chat room exists for this agent
	if h.ProjectStudioRepo != nil {
		roomExists := false
		if allRooms, err := h.ProjectStudioRepo.ListAllRooms(r.Context()); err == nil {
			for _, rm := range allRooms {
				if rm.Topic == "agent:"+entity.ID || rm.Title == entity.Name {
					roomExists = true
					break
				}
			}
		}
		if !roomExists {
			roomID := db.GenerateUUID()
			now := time.Now().UTC()
			_ = h.ProjectStudioRepo.CreateRoom(r.Context(), &db.ProjectRoom{
				ID:        roomID,
				ProjectID: "default",
				Title:     entity.Name,
				Topic:     "agent:" + entity.ID,
				CreatedAt: now,
				UpdatedAt: now,
			})
			_ = h.ProjectStudioRepo.CreateMessage(r.Context(), &db.ProjectMessage{
				ID:         db.GenerateUUID(),
				RoomID:     roomID,
				AuthorType: "agent",
				AuthorID:   entity.ID,
				AuthorName: entity.Name,
				Content:    fmt.Sprintf("Hello! I am %s. My agent session is connected through the UI (%s) and ready for instructions.", entity.Name, entity.Harness),
				CreatedAt:  now,
				UpdatedAt:  now,
			})
		}
	}

	respondJSON(w, http.StatusCreated, map[string]interface{}{
		"status": "success",
		"agent":  entity.ToDTO(),
	})
}

// handleGetAgent retrieves a single agent by ID.
// Route: GET /api/agents/{id}
// Aliases: GET /api/v1/agents/{id}
func (h *Handler) HandleGetAgent(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	entity, err := h.AgentRepo.GetAgentByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get agent: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status": "success",
		"agent":  entity.ToDTO(),
	})
}

// handleUpdateAgent modifies an existing agent.
// Route: PUT /api/agents/{id}
// Aliases: PUT /api/v1/agents/{id}
func (h *Handler) HandleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	if !h.RequireOwnerRole(w, r) {
		return
	}
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	entity, err := h.AgentRepo.GetAgentByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get agent: "+err.Error())
		return
	}

	var input db.UpdateAgentInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if err := input.ApplyTo(entity); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.AgentRepo.UpdateAgent(r.Context(), entity); err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		if errors.Is(err, db.ErrEmptyAgentName) || errors.Is(err, db.ErrInvalidAgentStatus) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to update agent: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status": "success",
		"agent":  entity.ToDTO(),
	})
}

// handlePatchAgent modifies an existing agent partially (Universal Agent format { id, name, harness, connection_id, enabled }).
// Route: PATCH /api/agents/{id}
// Aliases: PATCH /api/v1/agents/{id}
func (h *Handler) HandlePatchAgent(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	entity, err := h.AgentRepo.GetAgentByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get agent: "+err.Error())
		return
	}

	var input db.PatchAgentInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if err := input.ApplyTo(entity); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.AgentRepo.UpdateAgent(r.Context(), entity); err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		if errors.Is(err, db.ErrEmptyAgentName) || errors.Is(err, db.ErrInvalidAgentStatus) {
			respondJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to update agent: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status": "success",
		"agent":  entity.ToDTO(),
	})
}

// handleGetAgentModelConfig retrieves the AI model configuration of an agent.
// Route: GET /api/v1/agents/{id}/model-config, GET /api/agents/{id}/model-config
func (h *Handler) HandleGetAgentModelConfig(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	entity, err := h.AgentRepo.GetAgentByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get agent: "+err.Error())
		return
	}

	provider := entity.Provider
	if provider == "" {
		provider = entity.Harness
	}
	if provider == "" {
		provider = "google"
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

	var supportedModels []agent.ModelInfo
	if models, err := cache.DiscoverModels(r.Context(), reg, provider, refresh); err == nil && len(models) > 0 {
		supportedModels = models
	} else if models, err := cache.DiscoverModels(r.Context(), reg, "google", false); err == nil && len(models) > 0 {
		supportedModels = models
	} else {
		supportedModels = agent.DefaultGeminiModels()
	}

	// 100% Backward Compatibility: Ensure saved ModelID and FallbackModelID are preserved
	supportedModels = agent.PreserveAgentModels(supportedModels, provider, entity.ModelID, entity.FallbackModelID)

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":            "success",
		"agent_id":          entity.ID,
		"name":              entity.Name,
		"role":              entity.Role,
		"harness":           entity.Harness,
		"provider":          entity.Provider,
		"model_id":          entity.ModelID,
		"fallback_model_id": entity.FallbackModelID,
		"temperature":       entity.Temperature,
		"token_budget":      entity.TokenBudget,
		"system_prompt":     entity.SystemPrompt,
		"supported_models":  supportedModels,
	})
}

// handleUpdateAgentModelConfig safely updates an agent's AI model configuration without disrupting chat runtime.
// Route: PUT/PATCH /api/v1/agents/{id}/model-config, PUT/PATCH /api/agents/{id}/model-config
func (h *Handler) HandleUpdateAgentModelConfig(w http.ResponseWriter, r *http.Request) {
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	entity, err := h.AgentRepo.GetAgentByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get agent: "+err.Error())
		return
	}

	var input struct {
		ModelID         *string  `json:"model_id,omitempty"`
		FallbackModelID *string  `json:"fallback_model_id,omitempty"`
		Temperature     *float64 `json:"temperature,omitempty"`
		TokenBudget     *int     `json:"token_budget,omitempty"`
		SystemPrompt    *string  `json:"system_prompt,omitempty"`
		Role            *string  `json:"role,omitempty"`
	}

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request json: "+err.Error())
		return
	}

	if input.Temperature != nil && (*input.Temperature < 0.0 || *input.Temperature > 2.0) {
		respondJSONError(w, http.StatusBadRequest, "temperature must be between 0.0 and 2.0")
		return
	}
	if input.TokenBudget != nil && *input.TokenBudget < 0 {
		respondJSONError(w, http.StatusBadRequest, "token budget cannot be negative")
		return
	}
	if input.ModelID != nil {
		trimmedModel := strings.TrimSpace(*input.ModelID)
		if trimmedModel == "" {
			respondJSONError(w, http.StatusBadRequest, "model_id cannot be empty")
			return
		}
		entity.ModelID = trimmedModel
	}
	if input.FallbackModelID != nil {
		entity.FallbackModelID = strings.TrimSpace(*input.FallbackModelID)
	}
	if input.Temperature != nil {
		tVal := *input.Temperature
		entity.Temperature = &tVal
	}
	if input.TokenBudget != nil {
		bVal := *input.TokenBudget
		entity.TokenBudget = &bVal
	}
	if input.SystemPrompt != nil {
		entity.SystemPrompt = strings.TrimSpace(*input.SystemPrompt)
	}
	if input.Role != nil && strings.TrimSpace(*input.Role) != "" {
		entity.Role = strings.TrimSpace(*input.Role)
	}

	entity.UpdatedAt = time.Now().UTC()

	if err := h.AgentRepo.UpdateAgent(r.Context(), entity); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to update agent model config: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Konfigurasi model agent berhasil diperbarui",
		"agent":   entity.ToDTO(),
		"config": map[string]interface{}{
			"agent_id":          entity.ID,
			"name":              entity.Name,
			"model_id":          entity.ModelID,
			"fallback_model_id": entity.FallbackModelID,
			"temperature":       entity.Temperature,
			"token_budget":      entity.TokenBudget,
			"system_prompt":     entity.SystemPrompt,
		},
	})
}

// handleDeleteAgent deletes an agent persona by ID.
// Route: DELETE /api/agents/{id}
// Aliases: DELETE /api/v1/agents/{id}
func (h *Handler) HandleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	if !h.RequireOwnerRole(w, r) {
		return
	}
	if h.AgentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "agent repository is unavailable")
		return
	}

	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	if err := h.AgentRepo.DeleteAgent(r.Context(), id); err != nil {
		if errors.Is(err, db.ErrAgentNotFound) {
			respondJSONError(w, http.StatusNotFound, "agent not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to delete agent: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "agent deleted successfully",
	})
}

// ============================================================================
// Agent Connections Handlers
// ============================================================================

// CreateAgentConnectionRequest defines the JSON payload for creating an AgentConnection.
type CreateAgentConnectionRequest struct {
	ID                   string `json:"id,omitempty"`
	UserID               string `json:"user_id,omitempty"`
	Provider             string `json:"provider,omitempty"`
	APIKey               string `json:"api_key,omitempty"`
	Credentials          string `json:"credentials,omitempty"`
	CredentialsEncrypted string `json:"credentials_encrypted,omitempty"`
	AuthType             string `json:"auth_type,omitempty"`
	SessionToken         string `json:"session_token,omitempty"`
	Handle               string `json:"handle,omitempty"`
	PlanHint             string `json:"plan_hint,omitempty"`
	Status               string `json:"status,omitempty"`
	VerifyNow            bool   `json:"verify_now,omitempty"`
}
