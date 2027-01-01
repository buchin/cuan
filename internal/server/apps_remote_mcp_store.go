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

	"github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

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
