package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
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

type remoteMCPProjectScopeKey struct{}

func (s *Server) remoteMCPProjectScope(r *http.Request) string {
	if projectID, ok := r.Context().Value(remoteMCPProjectScopeKey{}).(string); ok {
		return strings.TrimSpace(projectID)
	}
	roomID, _, inboxTurn := auth.InboxTurnSessionBinding(auth.ExtractToken(r))
	if inboxTurn && s.projectStudioRepo != nil {
		if room, err := s.projectStudioRepo.GetRoomByID(r.Context(), roomID); err == nil && room != nil {
			return room.ProjectID
		}
	}
	return ""
}

// handleListApps returns catalog of integrated external third-party apps.
// Route: GET /api/v1/apps
// Alias: GET /api/apps
func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	s.syncMCPRegistryState(r.Context())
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
	if mcp.IsGoogleWorkspaceAppID(id) {
		respondJSONError(w, http.StatusBadRequest, "Use Google sign-in to connect this service.")
		return
	}

	var req struct {
		Account string `json:"account"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)

	app, err := reg.ConnectApp(id, req.Account)
	if err != nil {
		if errors.Is(err, mcp.ErrAppConnectionUnavailable) {
			respondJSONError(w, http.StatusNotImplemented, err.Error())
			return
		}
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
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "app id is required")
		return
	}

	s.syncMCPRegistryState(r.Context())
	app, err := s.disconnectAndPersistRemoteMCP(r.Context(), id)
	if err != nil {
		respondJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"app":    app,
	})
}

// handleConnectRemoteApp registers and connects an external MCP server (e.g. tebar.app or stdio).
// Route: POST /api/v1/apps/connect-remote
// Alias: POST /api/apps/connect-remote
func (s *Server) handleConnectRemoteApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID                  string            `json:"id"`
		ProjectID           string            `json:"project_id"`
		ExtensionID         string            `json:"extension_id"`
		Name                string            `json:"name"`
		Description         string            `json:"description"`
		BaseURL             string            `json:"base_url"`
		Transport           string            `json:"transport"`
		Command             string            `json:"command"`
		Args                []string          `json:"args"`
		Env                 map[string]string `json:"env"`
		SecretFiles         map[string]string `json:"secret_files"`
		WorkingDir          string            `json:"working_dir"`
		APIKey              string            `json:"api_key"`
		Headers             map[string]string `json:"headers"`
		AllowPrivateNetwork *bool             `json:"allow_private_network"`
		ClearAPIKey         bool              `json:"clear_api_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	transport := mcp.TransportType(strings.TrimSpace(req.Transport))
	if transport == "" && strings.TrimSpace(req.Command) != "" {
		transport = mcp.TransportStdio
	}
	if transport == mcp.TransportStdio {
		if strings.TrimSpace(req.Command) == "" && strings.TrimSpace(req.BaseURL) == "" {
			respondJSONError(w, http.StatusBadRequest, "command is required for stdio MCP server")
			return
		}
	} else if strings.TrimSpace(req.BaseURL) == "" {
		respondJSONError(w, http.StatusBadRequest, "base_url is required")
		return
	}

	cfg := mcp.ServerConfig{
		ID:          strings.TrimSpace(req.ID),
		ProjectID:   strings.TrimSpace(req.ProjectID),
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		BaseURL:     strings.TrimSpace(req.BaseURL),
		Transport:   transport,
		Command:     strings.TrimSpace(req.Command),
		Args:        req.Args,
		Env:         req.Env,
		SecretFiles: req.SecretFiles,
		WorkingDir:  strings.TrimSpace(req.WorkingDir),
		APIKey:      strings.TrimSpace(req.APIKey),
		Headers:     req.Headers,
		Enabled:     true,
	}
	if req.AllowPrivateNetwork != nil {
		cfg.AllowPrivateNetwork = *req.AllowPrivateNetwork
	} else if cfg.ID != "" && s.remoteMCPRepo != nil {
		if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(r.Context(), cfg.ID); getErr == nil && existing != nil {
			cfg.AllowPrivateNetwork = existing.AllowPrivateNetwork
		} else if getErr != nil && !errors.Is(getErr, cuanDB.ErrRemoteMCPNotFound) {
			respondJSONError(w, http.StatusServiceUnavailable, "saved MCP connection settings are unavailable")
			return
		}
	}

	// Extension-backed stdio launch: decrypt the persisted extension secret
	// config and map it to the extension-declared subprocess env via
	// BuildSecretEnv. This is the production host path by which stored
	// extension secrets reach a stdio MCP process; values go to the child
	// environment (and the existing encrypted connector store), never to
	// argv, logs, files or the API response.
	if extID := strings.TrimSpace(req.ExtensionID); extID != "" && transport == mcp.TransportStdio {
		extEnv, envErr := s.ExtensionStdioEnv(r.Context(), extID)
		if envErr != nil {
			log.Printf("[MCP] extension secret env unavailable id=%s ext=%s: %v", req.ID, extID, envErr)
			respondJSONError(w, http.StatusBadRequest, "Extension secret configuration is unavailable")
			return
		}
		if len(extEnv) > 0 {
			if cfg.Env == nil {
				cfg.Env = map[string]string{}
			}
			for k, v := range extEnv {
				cfg.Env[k] = v
			}
		}
	}

	app, tools, statusCode, err := s.upsertAndPersistRemoteMCP(r.Context(), cfg, req.ClearAPIKey)
	if err != nil {
		respondJSONError(w, statusCode, err.Error())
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
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "app id is required")
		return
	}

	statusCode, err := s.removeAndDeleteRemoteMCP(r.Context(), id)
	if err != nil {
		respondJSONError(w, statusCode, err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"app_id": id,
	})
}

