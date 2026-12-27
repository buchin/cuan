package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/auth"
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
	_ = json.NewDecoder(r.Body).Decode(&req)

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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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

func (s *Server) remoteMCPSecret() (string, error) {
	if s != nil && s.cfg != nil && strings.TrimSpace(s.cfg.AuthSecret) != "" {
		return strings.TrimSpace(s.cfg.AuthSecret), nil
	}
	return "", errors.New("server AuthSecret must be configured to encrypt/decrypt remote MCP credentials")
}

type remoteMCPSecretPayload struct {
	APIKey      string            `json:"api_key,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	SecretFiles map[string]string `json:"secret_files,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

func (s *Server) persistRemoteMCP(ctx context.Context, cfg mcp.ServerConfig, app *mcp.App) error {
	if s.remoteMCPRepo == nil || app == nil {
		return nil
	}
	var encKey string
	trimmedKey := strings.TrimSpace(cfg.APIKey)
	if trimmedKey != "" || len(cfg.Env) > 0 || len(cfg.SecretFiles) > 0 || len(cfg.Headers) > 0 {
		secret, err := s.remoteMCPSecret()
		if err != nil {
			return err
		}
		rawSecret := trimmedKey
		if len(cfg.Env) > 0 || len(cfg.SecretFiles) > 0 || len(cfg.Headers) > 0 {
			b, mErr := json.Marshal(remoteMCPSecretPayload{
				APIKey:      trimmedKey,
				Env:         cfg.Env,
				SecretFiles: cfg.SecretFiles,
				Headers:     cfg.Headers,
			})
			if mErr != nil {
				return mErr
			}
			rawSecret = string(b)
		}
		encKey, err = crypto.EncryptStringAES256GCM(rawSecret, secret)
		if err != nil {
			return err
		}
	}
	return s.remoteMCPRepo.UpsertRemoteMCPConnector(ctx, &cuanDB.RemoteMCPConnector{
		ID:                  app.ID,
		ProjectID:           strings.TrimSpace(cfg.ProjectID),
		Name:                app.Name,
		Description:         app.Description,
		BaseURL:             app.BaseURL,
		Transport:           app.Transport,
		APIKeyEncrypted:     encKey,
		Enabled:             true,
		AllowPrivateNetwork: cfg.AllowPrivateNetwork,
	})
}

func (s *Server) persistRemoteMCPRefreshToken(ctx context.Context, id, previous, rotated string) error {
	if s.remoteMCPRepo == nil {
		return errors.New("remote MCP credential storage is unavailable")
	}
	conn, err := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, id)
	if err != nil {
		return fmt.Errorf("load remote MCP connector for OAuth token rotation: %w", err)
	}
	if conn == nil {
		return errors.New("remote MCP connector for OAuth token rotation was not found")
	}
	secret, err := s.remoteMCPSecret()
	if err != nil {
		return err
	}
	plain, err := crypto.DecryptStringAES256GCM(conn.APIKeyEncrypted, secret)
	if err != nil {
		return fmt.Errorf("decrypt remote MCP credentials for OAuth token rotation: %w", err)
	}
	var payload remoteMCPSecretPayload
	if err := json.Unmarshal([]byte(plain), &payload); err != nil {
		return errors.New("remote MCP OAuth credential payload is invalid")
	}
	current := strings.TrimSpace(payload.Env["MCP_OAUTH_REFRESH_TOKEN"])
	if current == rotated {
		return nil
	}
	if current != previous {
		return errors.New("remote MCP OAuth credentials changed during token rotation")
	}
	if payload.Env == nil {
		payload.Env = make(map[string]string)
	}
	payload.Env["MCP_OAUTH_REFRESH_TOKEN"] = rotated
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	conn.APIKeyEncrypted, err = crypto.EncryptStringAES256GCM(string(encoded), secret)
	if err != nil {
		return err
	}
	if err := s.remoteMCPRepo.UpsertRemoteMCPConnector(ctx, conn); err != nil {
		return err
	}
	if saved, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, id); getErr == nil && saved != nil {
		s.recordSyncedRemoteMCP(saved, "connected")
	}
	return nil
}

func (s *Server) attachRemoteMCPOAuthPersistence(cfg *mcp.ServerConfig) {
	if cfg == nil || s.remoteMCPRepo == nil {
		return
	}
	cfg.PersistOAuthRefreshToken = func(connectorID, previous, rotated string) error {
		persistCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.persistRemoteMCPRefreshToken(persistCtx, connectorID, previous, rotated)
	}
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
			reg.LoadAgentSkillPermissions(p.AgentID, p.SkillID, p.Enabled, p.AllowedTools)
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
	s.syncMCPRegistryState(ctx)
}

func (s *Server) decryptRemoteMCPKey(id, encrypted string) string {
	if encrypted == "" {
		return ""
	}
	secret, secretErr := s.remoteMCPSecret()
	if secretErr != nil {
		log.Printf("[MCP] Cannot decrypt API key for remote MCP %s: %v", id, secretErr)
		return ""
	}
	decrypted, decErr := crypto.DecryptStringAES256GCM(encrypted, secret)
	if decErr != nil {
		log.Printf("[MCP] Failed to decrypt API key for remote MCP %s: %v", id, decErr)
		return ""
	}
	return decrypted
}

func (s *Server) decryptRemoteMCPConfigSecrets(id, encrypted string) (string, map[string]string, map[string]string, map[string]string) {
	decrypted := s.decryptRemoteMCPKey(id, encrypted)
	if strings.HasPrefix(strings.TrimSpace(decrypted), "{") {
		var payload remoteMCPSecretPayload
		if err := json.Unmarshal([]byte(decrypted), &payload); err == nil {
			return payload.APIKey, payload.Env, payload.Headers, payload.SecretFiles
		}
	}
	return decrypted, nil, nil, nil
}

type syncedRemoteMCPRecord struct {
	UpdatedAt           time.Time
	ProjectID           string
	Name                string
	Description         string
	BaseURL             string
	Transport           string
	APIKeyEncrypted     string
	Enabled             bool
	AllowPrivateNetwork bool
	LastStatus          string
	LastAttemptAt       time.Time
}

func (s *Server) recordSyncedRemoteMCP(c *cuanDB.RemoteMCPConnector, status string) {
	if s == nil || c == nil || strings.TrimSpace(c.ID) == "" {
		return
	}
	s.mcpSyncMu.Lock()
	defer s.mcpSyncMu.Unlock()
	if s.syncedRemoteMCP == nil {
		s.syncedRemoteMCP = make(map[string]syncedRemoteMCPRecord)
	}
	s.syncedRemoteMCP[c.ID] = syncedRemoteMCPRecord{
		UpdatedAt:           c.UpdatedAt,
		ProjectID:           c.ProjectID,
		Name:                c.Name,
		Description:         c.Description,
		BaseURL:             c.BaseURL,
		Transport:           c.Transport,
		APIKeyEncrypted:     c.APIKeyEncrypted,
		Enabled:             c.Enabled,
		AllowPrivateNetwork: c.AllowPrivateNetwork,
		LastStatus:          status,
		LastAttemptAt:       time.Now(),
	}
}

func (s *Server) forgetSyncedRemoteMCP(id string) {
	if s == nil || strings.TrimSpace(id) == "" {
		return
	}
	s.mcpSyncMu.Lock()
	delete(s.syncedRemoteMCP, id)
	s.mcpSyncMu.Unlock()
}

// syncMCPRegistryState keeps the in-memory MCP registry aligned with persisted
// Remote MCP connectors and per-agent skill permissions across separate processes
// (e.g., --external-chat-worker HTTP API and --chat-worker).
func (s *Server) syncMCPRegistryState(ctx context.Context) {
	if s == nil {
		return
	}
	s.mcpRestoreMu.Lock()
	defer s.mcpRestoreMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	s.syncKnownAgentsToRegistry(ctx)
	s.loadPersistedAgentSkillPermissions(ctx)
	if s.remoteMCPRepo == nil {
		return
	}
	connectors, err := s.remoteMCPRepo.ListRemoteMCPConnectors(ctx)
	if err != nil {
		log.Printf("[MCP] ListRemoteMCPConnectors error: %v", err)
		return
	}

	s.mcpSyncMu.Lock()
	if s.syncedRemoteMCP == nil {
		s.syncedRemoteMCP = make(map[string]syncedRemoteMCPRecord)
	}

	reg := s.MCPRegistry()
	seen := make(map[string]bool, len(connectors))
	var toRestore []*cuanDB.RemoteMCPConnector

	for _, c := range connectors {
		if c == nil || strings.TrimSpace(c.ID) == "" {
			continue
		}
		seen[c.ID] = true
		prev, hasPrev := s.syncedRemoteMCP[c.ID]
		_, inRegErr := reg.GetApp(c.ID)
		unchanged := hasPrev && inRegErr == nil &&
			prev.UpdatedAt.Equal(c.UpdatedAt) &&
			prev.ProjectID == c.ProjectID &&
			prev.Enabled == c.Enabled &&
			prev.BaseURL == c.BaseURL &&
			prev.Transport == c.Transport &&
			prev.Name == c.Name &&
			prev.Description == c.Description &&
			prev.APIKeyEncrypted == c.APIKeyEncrypted &&
			prev.AllowPrivateNetwork == c.AllowPrivateNetwork
		if unchanged {
			if prev.LastStatus != "error" || time.Since(prev.LastAttemptAt) < 30*time.Second {
				continue
			}
		}
		toRestore = append(toRestore, c)
	}

	for id := range s.syncedRemoteMCP {
		if !seen[id] {
			_ = reg.UnregisterRemoteMCP(ctx, id)
			delete(s.syncedRemoteMCP, id)
		}
	}
	s.mcpSyncMu.Unlock()

	if len(toRestore) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, c := range toRestore {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiKey, envMap, headers, secretFiles := s.decryptRemoteMCPConfigSecrets(c.ID, c.APIKeyEncrypted)
			// The registry is shared across requests. A caller that times out
			// waiting for tools should not turn restoration into a connector
			// failure and start the retry cooldown for everyone.
			connCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()

			cfg := mcp.ServerConfig{
				ID:                  c.ID,
				ProjectID:           c.ProjectID,
				Name:                c.Name,
				Description:         c.Description,
				BaseURL:             c.BaseURL,
				Transport:           mcp.TransportType(c.Transport),
				Env:                 envMap,
				SecretFiles:         secretFiles,
				APIKey:              apiKey,
				Headers:             headers,
				Enabled:             c.Enabled,
				AllowPrivateNetwork: c.AllowPrivateNetwork,
				Timeout:             5 * time.Second,
			}
			s.attachRemoteMCPOAuthPersistence(&cfg)
			app, _, restoreErr := reg.RestoreRemoteMCP(connCtx, cfg)
			status := "connected"
			if restoreErr != nil {
				log.Printf("[MCP] Remote MCP %s (%s) unavailable during sync: %v", c.ID, c.BaseURL, restoreErr)
				status = "error"
			} else if app != nil {
				status = app.Status
			}
			// A settings edit during discovery belongs to the next sync. Only
			// record the configuration actually passed to the registry.
			s.recordSyncedRemoteMCP(c, status)
		}()
	}
	wg.Wait()
}

func (s *Server) findRemoteMCPConnector(ctx context.Context, idOrName string) (*cuanDB.RemoteMCPConnector, *mcp.App, error) {
	needle := strings.TrimSpace(idOrName)
	if needle == "" {
		return nil, nil, errors.New("connector id or name is required")
	}
	s.syncMCPRegistryState(ctx)
	reg := s.MCPRegistry()

	if app, err := reg.GetApp(needle); err == nil && app != nil && app.IsCustom {
		var dbConn *cuanDB.RemoteMCPConnector
		if s.remoteMCPRepo != nil {
			dbConn, _ = s.remoteMCPRepo.GetRemoteMCPConnector(ctx, app.ID)
		}
		return dbConn, app, nil
	}
	if s.remoteMCPRepo != nil {
		if dbConn, err := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, needle); err == nil && dbConn != nil {
			app, _ := reg.GetApp(dbConn.ID)
			return dbConn, app, nil
		}
	}

	var matchedApps []*mcp.App
	for _, app := range reg.ListApps() {
		if app == nil || !app.IsCustom {
			continue
		}
		if strings.EqualFold(app.Name, needle) || strings.EqualFold(strings.TrimRight(app.BaseURL, "/"), strings.TrimRight(needle, "/")) {
			matchedApps = append(matchedApps, app)
		}
	}
	if len(matchedApps) == 1 {
		app := matchedApps[0]
		var dbConn *cuanDB.RemoteMCPConnector
		if s.remoteMCPRepo != nil {
			dbConn, _ = s.remoteMCPRepo.GetRemoteMCPConnector(ctx, app.ID)
		}
		return dbConn, app, nil
	}
	if len(matchedApps) > 1 {
		return nil, nil, fmt.Errorf("multiple MCP connectors match %q; specify the exact connector id", needle)
	}
	return nil, nil, fmt.Errorf("remote MCP connector %q not found", needle)
}

func (s *Server) upsertAndPersistRemoteMCP(ctx context.Context, cfg mcp.ServerConfig, clearAPIKey bool) (*mcp.App, []mcp.ToolDefinition, int, error) {
	if projectID := strings.TrimSpace(cfg.ProjectID); projectID != "" {
		if s.projectSvc == nil {
			return nil, nil, http.StatusServiceUnavailable, errors.New("project-scoped MCP connectors are unavailable")
		}
		if _, err := s.projectSvc.Get(ctx, projectID); err != nil {
			return nil, nil, http.StatusBadRequest, errors.New("selected project was not found")
		}
		cfg.ProjectID = projectID
	}
	s.syncMCPRegistryState(ctx)
	reg := s.MCPRegistry()

	if cfg.ID != "" {
		var existingDesc string
		var existingEncKey string
		if s.remoteMCPRepo != nil {
			if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, cfg.ID); getErr == nil && existing != nil {
				existingDesc = existing.Description
				existingEncKey = existing.APIKeyEncrypted
				if cfg.Name == "" {
					cfg.Name = existing.Name
				}
				if cfg.BaseURL == "" {
					cfg.BaseURL = existing.BaseURL
				}
				if cfg.Transport == "" {
					cfg.Transport = mcp.TransportType(existing.Transport)
				}
			}
		}
		if existingApp, err := reg.GetApp(cfg.ID); err == nil && existingApp != nil && existingApp.IsCustom {
			if cfg.Name == "" {
				cfg.Name = existingApp.Name
			}
			if cfg.BaseURL == "" {
				cfg.BaseURL = existingApp.BaseURL
			}
			if cfg.Transport == "" {
				cfg.Transport = mcp.TransportType(existingApp.Transport)
			}
			if existingDesc == "" {
				existingDesc = existingApp.Description
			}
		}
		if cfg.Description == "" && existingDesc != "" {
			cfg.Description = existingDesc
		}
		if existingEncKey != "" {
			decKey, decEnv, decHeaders, decSecretFiles := s.decryptRemoteMCPConfigSecrets(cfg.ID, existingEncKey)
			if !clearAPIKey && cfg.APIKey == "" {
				cfg.APIKey = decKey
			}
			if len(cfg.Env) == 0 && len(decEnv) > 0 {
				cfg.Env = decEnv
			}
			if len(cfg.Headers) == 0 && len(decHeaders) > 0 {
				cfg.Headers = decHeaders
			}
			if len(decSecretFiles) > 0 {
				if len(cfg.SecretFiles) == 0 {
					cfg.SecretFiles = decSecretFiles
				} else {
					merged := make(map[string]string, len(decSecretFiles)+len(cfg.SecretFiles))
					for name, contents := range decSecretFiles {
						merged[name] = contents
					}
					for name, contents := range cfg.SecretFiles {
						merged[name] = contents
					}
					cfg.SecretFiles = merged
				}
			}
		}
	}
	s.attachRemoteMCPOAuthPersistence(&cfg)

	app, tools, err := reg.RegisterRemoteMCP(ctx, cfg)
	if err != nil {
		return nil, nil, http.StatusBadRequest, err
	}
	if err := s.persistRemoteMCP(ctx, cfg, app); err != nil {
		_ = reg.UnregisterRemoteMCP(ctx, app.ID)
		return nil, nil, http.StatusInternalServerError, fmt.Errorf("failed to persist remote MCP connector: %w", err)
	}
	if s.remoteMCPRepo != nil {
		if saved, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, app.ID); getErr == nil && saved != nil {
			s.recordSyncedRemoteMCP(saved, app.Status)
		}
	}
	return app, tools, http.StatusOK, nil
}

func (s *Server) disconnectAndPersistRemoteMCP(ctx context.Context, id string) (*mcp.App, error) {
	reg := s.MCPRegistry()
	app, err := reg.DisconnectApp(id)
	if err != nil {
		return nil, err
	}
	if (app.IsCustom || mcp.IsGoogleWorkspaceAppID(id)) && s.remoteMCPRepo != nil {
		if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, id); getErr == nil && existing != nil {
			if mcp.IsGoogleWorkspaceAppID(id) {
				_, env, _, _ := s.decryptRemoteMCPConfigSecrets(existing.ID, existing.APIKeyEncrypted)
				if refresh := strings.TrimSpace(env["MCP_OAUTH_REFRESH_TOKEN"]); refresh != "" {
					if err := revokeGoogleWorkspaceToken(ctx, refresh); err != nil {
						log.Printf("[Apps] Google Workspace token revocation could not be confirmed for %s", id)
					}
				}
				// Local access is removed even when Google's revoke endpoint is
				// temporarily unavailable.
				existing.APIKeyEncrypted = ""
			}
			existing.Enabled = false
			if upErr := s.remoteMCPRepo.UpsertRemoteMCPConnector(ctx, existing); upErr != nil {
				log.Printf("[Apps] Failed to persist disabled state for remote MCP %s: %v", id, upErr)
			} else {
				s.recordSyncedRemoteMCP(existing, app.Status)
			}
		}
	}
	return app, nil
}

func (s *Server) removeAndDeleteRemoteMCP(ctx context.Context, id string) (int, error) {
	s.syncMCPRegistryState(ctx)
	reg := s.MCPRegistry()
	regErr := reg.UnregisterRemoteMCP(ctx, id)
	var existsInDB bool
	if s.remoteMCPRepo != nil {
		if dbConn, err := s.remoteMCPRepo.GetRemoteMCPConnector(ctx, id); err == nil && dbConn != nil {
			existsInDB = true
		}
	}
	if regErr != nil && !existsInDB {
		return http.StatusNotFound, regErr
	}
	if err := s.deletePersistedRemoteMCP(ctx, id); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("failed to delete persisted remote MCP connector: %w", err)
	}
	s.forgetSyncedRemoteMCP(id)
	return http.StatusOK, nil
}

// handleListRemoteMCPTools returns active tools exposed by connected custom Remote MCP servers.
// Route: GET /api/v1/mcp/remote-tools
// Alias: GET /api/mcp/remote-tools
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
