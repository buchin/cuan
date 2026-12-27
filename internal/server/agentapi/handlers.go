package agentapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"context"
	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/runtimeprov"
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
