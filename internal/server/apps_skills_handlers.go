package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

// MCPRegistry returns the server's MCP registry, initializing with default if nil.
func (s *Server) MCPRegistry() *mcp.Registry {
	if s.mcpRegistry == nil {
		s.mcpRegistry = mcp.GetDefaultRegistry()
	}
	return s.mcpRegistry
}

// ============================================================================
// Apps Endpoints
// ============================================================================

// handleListApps returns catalog of integrated external third-party apps.
// Route: GET /api/v1/apps
// Alias: GET /api/apps
func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	apps := reg.ListApps()

	category := strings.TrimSpace(r.URL.Query().Get("category"))
	if category != "" {
		filtered := make([]*mcp.App, 0, len(apps))
		for _, a := range apps {
			if strings.EqualFold(a.Category, category) {
				filtered = append(filtered, a)
			}
		}
		apps = filtered
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"apps":   apps,
		"total":  len(apps),
	})
}

// handleConnectApp connects an external app via 1-click user action.
// Route: POST /api/v1/apps/{id}/connect
// Alias: POST /api/apps/{id}/connect
func (s *Server) handleConnectApp(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "app id is required")
		return
	}

	var req struct {
		Account string `json:"account"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	app, err := reg.ConnectApp(id, req.Account)
	if err != nil {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"app":    app,
	})
}

// handleDisconnectApp disconnects an external app.
// Route: POST /api/v1/apps/{id}/disconnect
// Alias: POST /api/apps/{id}/disconnect
func (s *Server) handleDisconnectApp(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "app id is required")
		return
	}

	app, err := reg.DisconnectApp(id)
	if err != nil {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	if app.IsCustom && s.remoteMCPRepo != nil {
		if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(r.Context(), id); getErr == nil && existing != nil {
			existing.Enabled = false
			if upErr := s.remoteMCPRepo.UpsertRemoteMCPConnector(r.Context(), existing); upErr != nil {
				log.Printf("[Apps] Failed to persist disabled state for remote MCP %s: %v", id, upErr)
			}
		}
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"app":    app,
	})
}

// handleConnectRemoteApp registers and connects an external MCP server (e.g. tebar.app).
// Route: POST /api/v1/apps/connect-remote
// Alias: POST /api/apps/connect-remote
func (s *Server) handleConnectRemoteApp(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	var req struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		BaseURL     string `json:"base_url"`
		Transport   string `json:"transport"`
		APIKey      string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if strings.TrimSpace(req.BaseURL) == "" {
		respondJSONError(w, http.StatusBadRequest, "base_url is required")
		return
	}

	apiKey := strings.TrimSpace(req.APIKey)
	if reqID := strings.TrimSpace(req.ID); reqID != "" && apiKey == "" && s.remoteMCPRepo != nil {
		if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(r.Context(), reqID); getErr == nil && existing != nil && existing.APIKeyEncrypted != "" {
			if secret, secErr := s.remoteMCPSecret(); secErr == nil {
				if decrypted, decErr := crypto.DecryptStringAES256GCM(existing.APIKeyEncrypted, secret); decErr == nil {
					apiKey = decrypted
				}
			}
		}
	}

	cfg := mcp.ServerConfig{
		ID:          strings.TrimSpace(req.ID),
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		BaseURL:     strings.TrimSpace(req.BaseURL),
		Transport:   mcp.TransportType(strings.TrimSpace(req.Transport)),
		APIKey:      apiKey,
		Enabled:     true,
	}

	s.syncKnownAgentsToRegistry(r.Context())
	s.loadPersistedAgentSkillPermissions(r.Context())

	app, tools, err := reg.RegisterRemoteMCP(r.Context(), cfg)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.persistRemoteMCP(r.Context(), cfg, app); err != nil {
		_ = reg.UnregisterRemoteMCP(r.Context(), app.ID)
		respondJSONError(w, http.StatusInternalServerError, "failed to persist remote MCP connector: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"app":    app,
		"tools":  tools,
	})
}

// handleUnregisterRemoteApp disconnects and removes a custom remote MCP server.
// Route: DELETE /api/v1/apps/{id}/custom
// Alias: DELETE /api/apps/{id}/custom
func (s *Server) handleUnregisterRemoteApp(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "app id is required")
		return
	}

	if err := reg.UnregisterRemoteMCP(r.Context(), id); err != nil {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := s.deletePersistedRemoteMCP(r.Context(), id); err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to delete persisted remote MCP connector: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"app_id": id,
	})
}

func (s *Server) remoteMCPSecret() (string, error) {
	if s != nil && s.cfg != nil && strings.TrimSpace(s.cfg.AuthSecret) != "" {
		return strings.TrimSpace(s.cfg.AuthSecret), nil
	}
	return "", errors.New("server AuthSecret must be configured to encrypt/decrypt remote MCP credentials")
}

func (s *Server) persistRemoteMCP(ctx context.Context, cfg mcp.ServerConfig, app *mcp.App) error {
	if s.remoteMCPRepo == nil || app == nil {
		return nil
	}
	var encKey string
	if strings.TrimSpace(cfg.APIKey) != "" {
		secret, err := s.remoteMCPSecret()
		if err != nil {
			return err
		}
		encKey, err = crypto.EncryptStringAES256GCM(strings.TrimSpace(cfg.APIKey), secret)
		if err != nil {
			return err
		}
	}
	return s.remoteMCPRepo.UpsertRemoteMCPConnector(ctx, &cuanDB.RemoteMCPConnector{
		ID:              app.ID,
		Name:            app.Name,
		Description:     app.Description,
		BaseURL:         app.BaseURL,
		Transport:       app.Transport,
		APIKeyEncrypted: encKey,
		Enabled:         true,
	})
}

func (s *Server) syncKnownAgentsToRegistry(ctx context.Context) {
	if s == nil || s.agentRepo == nil {
		return
	}
	agents, err := s.agentRepo.ListAgents(ctx, cuanDB.AgentFilter{})
	if err != nil || len(agents) == 0 {
		return
	}
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		if strings.TrimSpace(a.ID) != "" {
			ids = append(ids, a.ID)
		}
	}
	s.MCPRegistry().SetKnownAgents(ids)
}

func (s *Server) loadPersistedAgentSkillPermissions(ctx context.Context) {
	if s == nil || s.agentSkillPermRepo == nil {
		return
	}
	perms, err := s.agentSkillPermRepo.ListAgentSkillPermissions(ctx)
	if err != nil {
		log.Printf("[Startup] ListAgentSkillPermissions error: %v", err)
		return
	}
	reg := s.MCPRegistry()
	for _, p := range perms {
		if p != nil {
			reg.LoadAgentSkillPermissions(p.AgentID, p.SkillID, p.Enabled)
		}
	}
}

func (s *Server) deletePersistedRemoteMCP(ctx context.Context, appID string) error {
	if s.agentSkillPermRepo != nil && strings.TrimSpace(appID) != "" {
		_ = s.agentSkillPermRepo.DeleteSkillPermissions(ctx, "skill_"+strings.TrimSpace(appID))
	}
	if s.remoteMCPRepo == nil {
		return nil
	}
	return s.remoteMCPRepo.DeleteRemoteMCPConnector(ctx, appID)
}

// RestoreRemoteMCPConnectors reloads saved Remote MCP connectors from the database into the registry.
// Unreachable endpoints are recorded with status "error" without blocking startup.
func (s *Server) RestoreRemoteMCPConnectors(ctx context.Context) {
	s.syncKnownAgentsToRegistry(ctx)
	s.loadPersistedAgentSkillPermissions(ctx)
	if s.remoteMCPRepo == nil {
		return
	}
	connectors, err := s.remoteMCPRepo.ListRemoteMCPConnectors(ctx)
	if err != nil {
		log.Printf("[Startup] ListRemoteMCPConnectors error: %v", err)
		return
	}
	if len(connectors) == 0 {
		return
	}

	reg := s.MCPRegistry()
	secret, secretErr := s.remoteMCPSecret()

	var wg sync.WaitGroup
	for _, c := range connectors {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			var apiKey string
			if c.APIKeyEncrypted != "" {
				if secretErr != nil {
					log.Printf("[Startup] Cannot decrypt API key for remote MCP %s: %v", c.ID, secretErr)
				} else if decrypted, decErr := crypto.DecryptStringAES256GCM(c.APIKeyEncrypted, secret); decErr != nil {
					log.Printf("[Startup] Failed to decrypt API key for remote MCP %s: %v", c.ID, decErr)
				} else {
					apiKey = decrypted
				}
			}

			connCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			cfg := mcp.ServerConfig{
				ID:          c.ID,
				Name:        c.Name,
				Description: c.Description,
				BaseURL:     c.BaseURL,
				Transport:   mcp.TransportType(c.Transport),
				APIKey:      apiKey,
				Enabled:     c.Enabled,
				Timeout:     5 * time.Second,
			}
			if _, _, restoreErr := reg.RestoreRemoteMCP(connCtx, cfg); restoreErr != nil {
				log.Printf("[Startup] Remote MCP %s (%s) unavailable at boot: %v", c.ID, c.BaseURL, restoreErr)
			}
		}()
	}
	wg.Wait()
}

// handleListRemoteMCPTools returns active tools exposed by connected custom Remote MCP servers.
// Route: GET /api/v1/mcp/remote-tools
// Alias: GET /api/mcp/remote-tools
func (s *Server) handleListRemoteMCPTools(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("X-Cuan-Agent-ID"))
	}
	reg := s.MCPRegistry()
	tools := reg.ListRemoteMCPToolsForAgent(agentID)
	if tools == nil {
		tools = []mcp.ToolDefinition{}
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"tools":  tools,
		"total":  len(tools),
	})
}

// handleExecuteRemoteMCPTool executes a tool on a connected custom Remote MCP server.
// Route: POST /api/v1/mcp/remote-tools/call
// Alias: POST /api/mcp/remote-tools/call
func (s *Server) handleExecuteRemoteMCPTool(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
		AgentID   string         `json:"agent_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	toolName := strings.TrimSpace(req.Name)
	if toolName == "" {
		respondJSONError(w, http.StatusBadRequest, "tool name is required")
		return
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = strings.TrimSpace(r.URL.Query().Get("agent_id"))
	}
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("X-Cuan-Agent-ID"))
	}

	reg := s.MCPRegistry()
	var resp *mcp.ToolCallResponse
	var err error
	if agentID != "" {
		resp, err = reg.ExecuteRemoteMCPToolForAgent(r.Context(), agentID, toolName, req.Arguments)
		if err != nil {
			if errors.Is(err, mcp.ErrPermissionDenied) {
				respondJSONError(w, http.StatusForbidden, err.Error())
				return
			}
			if strings.Contains(err.Error(), "not found") {
				respondJSONError(w, http.StatusNotFound, err.Error())
				return
			}
			respondJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
	} else {
		if !reg.IsRemoteMCPTool(toolName) {
			respondJSONError(w, http.StatusNotFound, "remote MCP tool not found or connector disconnected: "+toolName)
			return
		}
		resp, err = reg.ExecuteTool(r.Context(), toolName, req.Arguments)
		if err != nil {
			respondJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	respondJSON(w, http.StatusOK, resp)
}

// ============================================================================
// Skills Endpoints
// ============================================================================

// handleListSkills returns catalog of modular intelligence capabilities.
// Route: GET /api/v1/skills
// Alias: GET /api/skills
func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	s.syncKnownAgentsToRegistry(r.Context())
	s.loadPersistedAgentSkillPermissions(r.Context())
	reg := s.MCPRegistry()
	skills := reg.ListSkills()

	category := strings.TrimSpace(r.URL.Query().Get("category"))
	if category != "" {
		filtered := make([]*mcp.Skill, 0, len(skills))
		for _, sk := range skills {
			if strings.EqualFold(sk.Category, category) {
				filtered = append(filtered, sk)
			}
		}
		skills = filtered
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"skills": skills,
		"total":  len(skills),
	})
}

// handleGetAgentSkills returns the skill enablement configuration for a specific agent.
// Route: GET /api/v1/agents/{id}/skills
// Alias: GET /api/agents/{id}/skills
func (s *Server) handleGetAgentSkills(w http.ResponseWriter, r *http.Request) {
	s.syncKnownAgentsToRegistry(r.Context())
	s.loadPersistedAgentSkillPermissions(r.Context())
	reg := s.MCPRegistry()
	agentID := strings.TrimSpace(chi.URLParam(r, "id"))
	if agentID == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	views, err := reg.GetAgentSkills(agentID)
	if err != nil {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"agent_id": agentID,
		"skills":   views,
		"total":    len(views),
	})
}

// handleUpdateAgentSkills updates the skill enablement configuration for a specific agent.
// Route: PUT /api/v1/agents/{id}/skills
// Alias: PUT /api/agents/{id}/skills
func (s *Server) handleUpdateAgentSkills(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	agentID := strings.TrimSpace(chi.URLParam(r, "id"))
	if agentID == "" {
		respondJSONError(w, http.StatusBadRequest, "agent id is required")
		return
	}

	var inputs []mcp.AgentSkillInput

	// Accept either {"skills": [...]} or raw array [...]
	var payload struct {
		Skills []mcp.AgentSkillInput `json:"skills"`
	}
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&payload); err == nil && len(payload.Skills) > 0 {
		inputs = payload.Skills
	}

	views, err := reg.UpdateAgentSkills(agentID, inputs)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.agentSkillPermRepo != nil && len(inputs) > 0 {
		normAgent := mcp.NormalizeSkillAgentID(agentID)
		perms := make([]cuanDB.AgentSkillPermission, 0, len(inputs))
		for _, in := range inputs {
			if strings.TrimSpace(in.SkillID) != "" {
				perms = append(perms, cuanDB.AgentSkillPermission{
					AgentID: normAgent,
					SkillID: strings.TrimSpace(in.SkillID),
					Enabled: in.Enabled,
				})
			}
		}
		if err := s.agentSkillPermRepo.BulkSetAgentSkillPermissions(r.Context(), perms); err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to persist agent skill permissions: "+err.Error())
			return
		}
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"agent_id": agentID,
		"skills":   views,
		"total":    len(views),
	})
}

// handleInstallSkill installs a modular skill from URL or raw markdown content.
// Route: POST /api/v1/skills/install
// Alias: POST /api/skills/install
func (s *Server) handleInstallSkill(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	var req struct {
		URL         string   `json:"url"`
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Category    string   `json:"category"`
		Content     string   `json:"content"`
		BoundAgents []string `json:"bound_agents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var skill *mcp.Skill
	var err error

	if strings.TrimSpace(req.URL) != "" {
		skill, err = reg.InstallSkill(r.Context(), req.URL, req.BoundAgents)
	} else if strings.TrimSpace(req.Content) != "" || strings.TrimSpace(req.Name) != "" {
		skill, err = reg.InstallSkillFromContent(r.Context(), req.ID, req.Name, req.Description, req.Category, req.Content, req.BoundAgents)
	} else {
		respondJSONError(w, http.StatusBadRequest, "provide a skill URL or markdown content")
		return
	}

	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, map[string]any{
		"status": "success",
		"skill":  skill,
	})
}

// handleUninstallSkill uninstalls a custom modular skill.
// Route: DELETE /api/v1/skills/{id}
// Alias: DELETE /api/skills/{id}
func (s *Server) handleUninstallSkill(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "skill id is required")
		return
	}

	if err := reg.UninstallSkill(r.Context(), id); err != nil {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"skill_id": id,
	})
}
