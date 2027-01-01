package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

func (s *Server) handleListRemoteMCPTools(w http.ResponseWriter, r *http.Request) {
	s.syncMCPRegistryState(r.Context())
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("X-Cuan-Agent-ID"))
	}
	reg := s.MCPRegistry()
	projectID := s.remoteMCPProjectScope(r)
	respondJSON(w, http.StatusOK, reg.DiscoverRemoteMCPToolsForAgentInProject(agentID, projectID))
}

// handleListRemoteMCPContext exposes MCP resources, templates and prompts from the
// connectors available to the current agent and project.
func (s *Server) handleListRemoteMCPContext(w http.ResponseWriter, r *http.Request) {
	kind := mcp.RemoteMCPContextKind(r.URL.Query().Get("kind"))
	if !kind.Valid() {
		respondJSONError(w, http.StatusBadRequest, "invalid MCP context kind")
		return
	}
	s.syncMCPRegistryState(r.Context())
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("X-Cuan-Agent-ID"))
	}
	context := s.MCPRegistry().ListRemoteMCPContextForAgentInProject(r.Context(), agentID, s.remoteMCPProjectScope(r), kind)
	respondJSON(w, http.StatusOK, map[string]any{"status": "success", "resources": context.Resources, "resourceTemplates": context.ResourceTemplates, "prompts": context.Prompts, "warnings": context.Warnings})
}

// handleReadRemoteMCPResource reads one Cuan-namespaced remote MCP resource.
func (s *Server) handleReadRemoteMCPResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("X-Cuan-Agent-ID"))
	}
	s.syncMCPRegistryState(r.Context())
	result, err := s.MCPRegistry().ReadRemoteMCPResourceForAgentInProject(r.Context(), agentID, s.remoteMCPProjectScope(r), req.URI)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

// handleGetRemoteMCPPrompt expands one Cuan-namespaced remote MCP prompt.
func (s *Server) handleGetRemoteMCPPrompt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentID == "" {
		agentID = strings.TrimSpace(r.Header.Get("X-Cuan-Agent-ID"))
	}
	s.syncMCPRegistryState(r.Context())
	result, err := s.MCPRegistry().GetRemoteMCPPromptForAgentInProject(r.Context(), agentID, s.remoteMCPProjectScope(r), req.Name, req.Arguments)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, result)
}

func writeRemoteMCPContextError(w http.ResponseWriter, err error) {
	if errors.Is(err, mcp.ErrPermissionDenied) {
		respondJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "invalid Cuan remote MCP") {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	respondJSONError(w, http.StatusBadGateway, err.Error())
}

// handleExecuteRemoteMCPTool executes a tool on a connected custom Remote MCP server.
// Route: POST /api/v1/mcp/remote-tools/call
// Alias: POST /api/mcp/remote-tools/call
func (s *Server) handleExecuteRemoteMCPTool(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string         `json:"name"`
		Arguments      map[string]any `json:"arguments"`
		RequestState   string         `json:"request_state,omitempty"`
		InputResponses map[string]any `json:"input_responses,omitempty"`
		AgentID        string         `json:"agent_id,omitempty"`
		ProjectID      string         `json:"project_id,omitempty"`
		InvocationID   string         `json:"invocation_id,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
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
	roomID, requestID, inboxTurn := auth.InboxTurnSessionBinding(auth.ExtractToken(r))
	projectID := s.remoteMCPProjectScope(r)
	ctx := r.Context()
	_, projectTerminalCall := r.Context().Value(remoteMCPProjectScopeKey{}).(string)
	if !projectTerminalCall {
		// Owner API calls can surface input_required to the Owner. Project
		// terminal capabilities are used by unattended agents and cannot approve.
		ctx = mcp.WithFormElicitation(ctx, true)
	}
	if inboxTurn {
		rootRequestID := requestID
		owner := s.accountOwner(w, r)
		if owner == "" {
			return
		}
		lifecycle, ok := s.projectStudioRepo.(cuanDB.InboxLifecycleRepository)
		requests, requestsOK := s.projectStudioRepo.(cuanDB.InboxRequestRepository)
		if !ok || !requestsOK {
			respondJSONError(w, http.StatusServiceUnavailable, "Inbox task storage is unavailable; the MCP action was not started")
			return
		}
		scope := inboxMCPTaskCheckpointScope{
			RoomID:        roomID,
			RequestID:     requestID,
			RootRequestID: rootRequestID,
			AgentID:       agentID,
			ProjectID:     projectID,
			ToolName:      toolName,
			InvocationID:  req.InvocationID,
			Arguments:     req.Arguments,
		}
		checkpoint, findErr := findInboxMCPTaskCheckpoint(r.Context(), requests, scope)
		if findErr != nil {
			respondJSONError(w, http.StatusConflict, findErr.Error())
			return
		}
		if checkpoint != nil {
			if req.RequestState != "" && req.RequestState != checkpoint.Checkpoint.RequestState {
				respondJSONError(w, http.StatusConflict, "MCP task continuation does not match the saved Inbox task")
				return
			}
			req.RequestState = checkpoint.Checkpoint.RequestState
			if len(req.InputResponses) > 0 && len(checkpoint.Checkpoint.InputResponses) > 0 && !sameMCPInputResponses(req.InputResponses, checkpoint.Checkpoint.InputResponses) {
				respondJSONError(w, http.StatusConflict, "MCP task input does not match the saved Inbox continuation")
				return
			}
			if len(req.InputResponses) == 0 {
				req.InputResponses = checkpoint.Checkpoint.InputResponses
			}
			rootRequestID = checkpoint.Checkpoint.RootRequestID
			if checkpoint.Checkpoint.InvocationID != "" {
				req.InvocationID = checkpoint.Checkpoint.InvocationID
			}
			if checkpoint.Checkpoint.Complete && checkpoint.Checkpoint.Response != nil && (checkpoint.Exact || checkpoint.State == "interrupted") {
				respondJSON(w, http.StatusOK, checkpoint.Checkpoint.Response)
				return
			}
		} else if strings.HasPrefix(req.RequestState, "mcp-task:") {
			respondJSONError(w, http.StatusConflict, "MCP task continuation is not bound to a saved Inbox task")
			return
		}
		ctx = mcp.WithTaskCheckpoint(ctx, func(_ context.Context, update mcp.TaskCheckpoint) error {
			scope.RootRequestID = rootRequestID
			scope.InvocationID = req.InvocationID
			return appendInboxMCPTaskCheckpoint(lifecycle, scope, update)
		})
		ctx = mcp.WithTaskCancellationCheck(ctx, func(context.Context) bool {
			checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			state, stateErr := lifecycle.GetInboxRequestState(checkCtx, roomID, requestID)
			return stateErr == nil && (state == "cancelling" || state == "cancelled")
		})
	}

	s.syncMCPRegistryState(ctx)
	reg := s.MCPRegistry()
	resp, err := reg.ExecuteRemoteMCPToolWithInputForAgentInProject(ctx, agentID, projectID, toolName, req.Arguments, req.RequestState, req.InputResponses)
	if err != nil {
		writeRemoteMCPContextError(w, err)
		return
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
	s.syncMCPRegistryState(r.Context())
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
	s.syncMCPRegistryState(r.Context())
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
	s.syncMCPRegistryState(r.Context())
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
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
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
					AgentID:      normAgent,
					SkillID:      strings.TrimSpace(in.SkillID),
					Enabled:      in.Enabled,
					AllowedTools: in.AllowedTools,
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

type installMCPConnectorRequest struct {
	AppID       string            `json:"app_id"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	BaseURL     string            `json:"base_url"`
	Transport   string            `json:"transport"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	SecretFiles map[string]string `json:"secret_files"`
	WorkingDir  string            `json:"working_dir"`
	APIKey      string            `json:"api_key"`
	Headers     map[string]string `json:"headers"`
}

// handleInstallSkill installs a modular skill from URL or raw markdown content,
// and optionally attaches an MCP connector as an Integration Pack bundle.
// Route: POST /api/v1/skills/install
// Alias: POST /api/skills/install
func (s *Server) handleInstallSkill(w http.ResponseWriter, r *http.Request) {
	reg := s.MCPRegistry()
	var req struct {
		URL          string                      `json:"url"`
		ID           string                      `json:"id"`
		Name         string                      `json:"name"`
		Description  string                      `json:"description"`
		Category     string                      `json:"category"`
		Content      string                      `json:"content"`
		BoundAgents  []string                    `json:"bound_agents"`
		MCPConnector *installMCPConnectorRequest `json:"mcp_connector"`
		Connector    *installMCPConnectorRequest `json:"connector"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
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

	connReq := req.MCPConnector
	if connReq == nil {
		connReq = req.Connector
	}

	resp := map[string]any{
		"status": "success",
		"skill":  skill,
	}

	if connReq != nil {
		if existingID := strings.TrimSpace(connReq.AppID); existingID != "" {
			app, appErr := reg.GetApp(existingID)
			if appErr != nil || app == nil || !app.IsCustom || app.Status != "connected" {
				_ = reg.UninstallSkill(r.Context(), skill.ID)
				respondJSONError(w, http.StatusBadRequest, "selected MCP connector is not connected")
				return
			}
			if attachErr := reg.AttachSkillApp(skill.ID, app.ID, app.Capabilities); attachErr != nil {
				_ = reg.UninstallSkill(r.Context(), skill.ID)
				respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to save integration pack metadata: %v", attachErr))
				return
			}
			if updated, getErr := reg.GetSkill(skill.ID); getErr == nil && updated != nil {
				skill = updated
			}
			resp["skill"] = skill
			resp["app"] = app
			resp["tools"] = app.Capabilities
			respondJSON(w, http.StatusCreated, resp)
			return
		}
		connName := strings.TrimSpace(connReq.Name)
		if connName == "" {
			connName = skill.Name
		}
		connDesc := strings.TrimSpace(connReq.Description)
		if connDesc == "" {
			connDesc = skill.Description
		}
		transport := mcp.TransportType(strings.TrimSpace(connReq.Transport))
		if transport == "" && strings.TrimSpace(connReq.Command) != "" {
			transport = mcp.TransportStdio
		}
		cfg := mcp.ServerConfig{
			ID:          strings.TrimSpace(connReq.ID),
			Name:        connName,
			Description: connDesc,
			BaseURL:     strings.TrimSpace(connReq.BaseURL),
			Transport:   transport,
			Command:     strings.TrimSpace(connReq.Command),
			Args:        connReq.Args,
			Env:         connReq.Env,
			SecretFiles: connReq.SecretFiles,
			WorkingDir:  strings.TrimSpace(connReq.WorkingDir),
			APIKey:      strings.TrimSpace(connReq.APIKey),
			Headers:     connReq.Headers,
			Enabled:     true,
		}
		app, tools, statusCode, connErr := s.upsertAndPersistRemoteMCP(r.Context(), cfg, false)
		if connErr != nil {
			_ = reg.UninstallSkill(r.Context(), skill.ID)
			respondJSONError(w, statusCode, fmt.Sprintf("integration pack MCP connector failed: %v", connErr))
			return
		}
		toolNames := make([]string, 0, len(tools))
		for _, t := range tools {
			toolNames = append(toolNames, t.Name)
		}
		if attachErr := reg.AttachSkillApp(skill.ID, app.ID, toolNames); attachErr != nil {
			_ = reg.UninstallSkill(r.Context(), skill.ID)
			respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to save integration pack metadata: %v", attachErr))
			return
		}
		if updated, getErr := reg.GetSkill(skill.ID); getErr == nil && updated != nil {
			skill = updated
			resp["skill"] = skill
		}
		resp["app"] = app
		resp["tools"] = tools
	}

	respondJSON(w, http.StatusCreated, resp)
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
