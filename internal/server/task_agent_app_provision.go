package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/task"
)

type taskAgentProvisionRemoteAppRequest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	BaseURL     string            `json:"base_url"`
	Transport   string            `json:"transport"`
	APIKey      string            `json:"api_key"`
	Headers     map[string]string `json:"headers"`
}

// handleTaskAgentProvisionRemoteApp provides a write-only, project-scoped path
// for a non-readonly bound task session to register or update a custom HTTPS
// MCP connector without ever printing or echoing credential values into chat
// messages or task logs.
// Route: POST /api/v1/task-agent/{id}/apps/provision-remote
func (s *Server) handleTaskAgentProvisionRemoteApp(w http.ResponseWriter, r *http.Request) {
	g, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "task service is unavailable")
		return
	}
	detail, err := s.taskSvc.GetTaskDetail(r.Context(), g.TaskID)
	if err != nil || detail == nil {
		respondJSONError(w, http.StatusNotFound, "task project is unavailable")
		return
	}
	projectID := strings.TrimSpace(detail.ProjectID)
	if projectID == "" {
		respondJSONError(w, http.StatusForbidden, "task must be bound to a registered project")
		return
	}
	policy := executionpolicy.FromInstructions(detail.Instructions)
	// Read-only tasks and read-only code audits cannot provision connectors.
	// Operational (ops) tasks with read_only_repository=true only restrict git
	// repository edits; they may still provision a project-scoped HTTPS MCP
	// connector through this sealed write-only endpoint.
	if detail.ExecutionCategory == task.ExecutionCategoryReadOnly ||
		(policy.ReadOnlyRepository && detail.ExecutionCategory != task.ExecutionCategoryOps) {
		respondJSONError(w, http.StatusForbidden, "read-only tasks cannot provision connectors")
		return
	}

	var req taskAgentProvisionRemoteAppRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 64*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	transport := mcp.TransportType(strings.ToLower(strings.TrimSpace(req.Transport)))
	if transport == "" {
		transport = mcp.TransportHTTP
	}
	if transport != mcp.TransportHTTP && transport != mcp.TransportSSE {
		respondJSONError(w, http.StatusBadRequest, "only http or sse transport is permitted")
		return
	}

	baseURL := strings.TrimSpace(req.BaseURL)
	parsedURL, err := url.Parse(baseURL)
	if err != nil || parsedURL.Scheme != "https" || parsedURL.Host == "" {
		respondJSONError(w, http.StatusBadRequest, "base_url must be a valid https:// URL")
		return
	}

	appID := strings.TrimSpace(req.ID)
	if appID != "" && s.remoteMCPRepo != nil {
		if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(r.Context(), appID); getErr == nil && existing != nil {
			if strings.TrimSpace(existing.ProjectID) != projectID {
				respondJSONError(w, http.StatusForbidden, "cannot modify a connector outside the task project")
				return
			}
		} else if getErr != nil && !errors.Is(getErr, cuanDB.ErrRemoteMCPNotFound) {
			respondJSONError(w, http.StatusServiceUnavailable, "saved MCP connection settings are unavailable")
			return
		}
	}

	cfg := mcp.ServerConfig{
		ID:                  appID,
		ProjectID:           projectID,
		Name:                strings.TrimSpace(req.Name),
		Description:         strings.TrimSpace(req.Description),
		BaseURL:             baseURL,
		Transport:           transport,
		APIKey:              strings.TrimSpace(req.APIKey),
		Headers:             req.Headers,
		AllowPrivateNetwork: false,
		Enabled:             true,
	}
	if cfg.Name == "" {
		respondJSONError(w, http.StatusBadRequest, "name is required")
		return
	}

	app, tools, statusCode, err := s.upsertAndPersistRemoteMCP(r.Context(), cfg, false)
	if err != nil {
		respondJSONError(w, statusCode, err.Error())
		return
	}

	toolNames := make([]string, 0, len(tools))
	for _, t := range tools {
		toolNames = append(toolNames, t.Name)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"status":         app.Status,
		"app_id":         app.ID,
		"project_id":     projectID,
		"name":           app.Name,
		"base_url":       app.BaseURL,
		"transport":      app.Transport,
		"tool_count":     len(toolNames),
		"tools":          toolNames,
		"api_key_stored": cfg.APIKey != "" || len(cfg.Headers) > 0,
	})
}
