package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/go-chi/chi/v5"
	mcpAuth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	remoteMCPOAuthCallbackPath      = "/api/v1/apps/connect-remote/oauth/callback"
	remoteMCPOAuthMetadataPath      = "/api/v1/apps/connect-remote/oauth/client-metadata"
	remoteMCPOAuthCookie            = "cuan_mcp_oauth_flow"
	remoteMCPOAuthFlowTTL           = 10 * time.Minute
	remoteMCPOAuthMaxFlows          = 32
	remoteMCPOAuthClientIDEnv       = "MCP_OAUTH_CLIENT_ID"
	remoteMCPOAuthClientSecretEnv   = "MCP_OAUTH_CLIENT_SECRET"
	remoteMCPOAuthClientModeEnv     = "MCP_OAUTH_CLIENT_MODE"
	remoteMCPOAuthPreregisteredMode = "preregistered"
)

type remoteMCPOAuthCodeResult struct {
	code  string
	state string
	iss   string
	err   error
}

type remoteMCPOAuthFlow struct {
	id      string
	ownerID string
	expires time.Time
	ctx     context.Context
	cancel  context.CancelFunc

	codeResult chan remoteMCPOAuthCodeResult
	done       chan struct{}
	finishOnce sync.Once

	mu               sync.RWMutex
	status           string
	message          string
	authorizationURL string
	callbackReceived bool
	app              *mcp.App
	tools            []mcp.ToolDefinition
}

func (f *remoteMCPOAuthFlow) finish(status, message string, app *mcp.App, tools []mcp.ToolDefinition) {
	f.finishOnce.Do(func() {
		f.mu.Lock()
		f.status = status
		f.message = message
		f.app = app
		f.tools = tools
		f.mu.Unlock()
		close(f.done)
	})
}

func (f *remoteMCPOAuthFlow) snapshot() (status, message, authorizationURL string, app *mcp.App, tools []mcp.ToolDefinition) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	status, message, app = f.status, f.message, f.app
	tools = append([]mcp.ToolDefinition(nil), f.tools...)
	authorizationURL = f.authorizationURL
	return
}

func remoteMCPOAuthPublicBaseURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return ""
	}
	if u.Scheme == "https" {
		return u.String()
	}
	if u.Scheme == "http" {
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1" || host == "::1" {
			return u.String()
		}
	}
	return ""
}

func remoteMCPOAuthDocument(base string) map[string]any {
	return map[string]any{
		"client_id":                  base + remoteMCPOAuthMetadataPath,
		"client_name":                "Cuan (self-hosted)",
		"client_uri":                 base,
		"redirect_uris":              []string{base + remoteMCPOAuthCallbackPath},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
}

func applyRemoteMCPPreregisteredOAuthClient(env map[string]string, clientID, clientSecret string, clear bool) error {
	if env == nil {
		return errors.New("remote MCP OAuth configuration is unavailable")
	}
	clientID = strings.TrimSpace(clientID)
	if clear {
		if clientID != "" || strings.TrimSpace(clientSecret) != "" {
			return errors.New("clear saved OAuth client details or enter new details, not both")
		}
		delete(env, remoteMCPOAuthClientIDEnv)
		delete(env, remoteMCPOAuthClientSecretEnv)
		delete(env, remoteMCPOAuthClientModeEnv)
		return nil
	}
	if clientID == "" {
		if strings.TrimSpace(clientSecret) != "" {
			return errors.New("OAuth client ID is required when a client secret is provided")
		}
		return nil
	}
	previousID := strings.TrimSpace(env[remoteMCPOAuthClientIDEnv])
	env[remoteMCPOAuthClientIDEnv] = clientID
	env[remoteMCPOAuthClientModeEnv] = remoteMCPOAuthPreregisteredMode
	if strings.TrimSpace(clientSecret) != "" {
		env[remoteMCPOAuthClientSecretEnv] = clientSecret
	} else if previousID != clientID {
		delete(env, remoteMCPOAuthClientSecretEnv)
	}
	return nil
}

func remoteMCPPreregisteredOAuthClient(env map[string]string) *oauthex.ClientCredentials {
	if strings.TrimSpace(env[remoteMCPOAuthClientModeEnv]) != remoteMCPOAuthPreregisteredMode {
		return nil
	}
	clientID := strings.TrimSpace(env[remoteMCPOAuthClientIDEnv])
	if clientID == "" {
		return nil
	}
	client := &oauthex.ClientCredentials{ClientID: clientID}
	if secret := env[remoteMCPOAuthClientSecretEnv]; strings.TrimSpace(secret) != "" {
		client.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
	}
	return client
}

func (s *Server) remoteMCPOAuthBaseURL() (string, error) {
	base := remoteMCPOAuthPublicBaseURL(os.Getenv("CUAN_PUBLIC_APP_URL"))
	if base == "" {
		return "", errors.New("set CUAN_PUBLIC_APP_URL to this Cuan installation's public HTTPS URL before using MCP sign-in")
	}
	return base, nil
}

func (s *Server) newRemoteMCPOAuthHandler(flow *remoteMCPOAuthFlow, cfg *mcp.ServerConfig, base string) (*mcpAuth.AuthorizationCodeHandler, error) {
	callbackURL := base + remoteMCPOAuthCallbackPath
	metadataURL := base + remoteMCPOAuthMetadataPath
	if cfg.Env == nil {
		cfg.Env = make(map[string]string)
	}
	allowPrivateNetwork := cfg.AllowPrivateNetwork || (s.cfg != nil && s.cfg.MCPAllowPrivateNetwork)
	client := mcp.NewOAuthHTTPClient(allowPrivateNetwork)
	handlerConfig := &mcpAuth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &mcpAuth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			RedirectURIs:            []string{callbackURL},
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			ClientName:              "Cuan (self-hosted)",
			ClientURI:               base,
		}},
		RedirectURL:         callbackURL,
		RequestRefreshToken: true,
		Client:              client,
		AuthorizationCodeFetcher: func(ctx context.Context, args *mcpAuth.AuthorizationArgs) (*mcpAuth.AuthorizationResult, error) {
			flow.mu.Lock()
			if flow.status != "starting" && flow.status != "authorizing" {
				flow.mu.Unlock()
				return nil, errors.New("MCP sign-in was cancelled")
			}
			flow.authorizationURL = args.URL
			flow.status = "authorizing"
			flow.mu.Unlock()
			select {
			case result := <-flow.codeResult:
				if result.err != nil {
					return nil, result.err
				}
				return &mcpAuth.AuthorizationResult{Code: result.code, State: result.state, Iss: result.iss}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-flow.ctx.Done():
				return nil, flow.ctx.Err()
			}
		},
		NewTokenSource: func(ctx context.Context, tokenConfig *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			if token == nil || strings.TrimSpace(token.RefreshToken) == "" {
				return nil, errors.New("this MCP authorization server did not issue a refresh token; reconnect with an account that allows Cuan to stay connected")
			}
			cfg.Env["MCP_OAUTH_CLIENT_ID"] = tokenConfig.ClientID
			cfg.Env["MCP_OAUTH_CLIENT_SECRET"] = tokenConfig.ClientSecret
			cfg.Env["MCP_OAUTH_REFRESH_TOKEN"] = token.RefreshToken
			cfg.Env["MCP_OAUTH_TOKEN_URL"] = tokenConfig.Endpoint.TokenURL
			return tokenConfig.TokenSource(ctx, token), nil
		},
	}
	if preregistered := remoteMCPPreregisteredOAuthClient(cfg.Env); preregistered != nil {
		handlerConfig.PreregisteredClient = preregistered
	} else {
		handlerConfig.ClientIDMetadataDocumentConfig = &mcpAuth.ClientIDMetadataDocumentConfig{URL: metadataURL}
	}
	return mcpAuth.NewAuthorizationCodeHandler(handlerConfig)
}

func (s *Server) newRemoteMCPOAuthFlow(ownerID string, cfg mcp.ServerConfig) (*remoteMCPOAuthFlow, error) {
	if cfg.Transport != mcp.TransportHTTP {
		return nil, errors.New("OAuth sign-in requires Streamable HTTP transport")
	}
	base, err := s.remoteMCPOAuthBaseURL()
	if err != nil {
		return nil, err
	}
	var randomID [32]byte
	if _, err := rand.Read(randomID[:]); err != nil {
		return nil, fmt.Errorf("create MCP sign-in session: %w", err)
	}
	id := hex.EncodeToString(randomID[:])
	flowCtx, cancel := context.WithTimeout(context.Background(), remoteMCPOAuthFlowTTL)
	flow := &remoteMCPOAuthFlow{
		id: id, ownerID: ownerID, expires: time.Now().Add(remoteMCPOAuthFlowTTL), ctx: flowCtx, cancel: cancel,
		codeResult: make(chan remoteMCPOAuthCodeResult, 1), done: make(chan struct{}), status: "starting",
	}

	s.remoteMCPOAuthMu.Lock()
	if s.remoteMCPOAuthFlows == nil {
		s.remoteMCPOAuthFlows = make(map[string]*remoteMCPOAuthFlow)
	}
	for key, existing := range s.remoteMCPOAuthFlows {
		if time.Now().After(existing.expires) {
			existing.cancel()
			delete(s.remoteMCPOAuthFlows, key)
			continue
		}
		existing.mu.RLock()
		active := existing.status == "starting" || existing.status == "authorizing"
		existingOwner := existing.ownerID
		existing.mu.RUnlock()
		if active && existingOwner == ownerID {
			s.remoteMCPOAuthMu.Unlock()
			cancel()
			return nil, errors.New("an MCP sign-in is already in progress; finish or cancel it before starting another")
		}
	}
	if len(s.remoteMCPOAuthFlows) >= remoteMCPOAuthMaxFlows {
		s.remoteMCPOAuthMu.Unlock()
		cancel()
		return nil, errors.New("too many MCP sign-ins are in progress; try again shortly")
	}
	s.remoteMCPOAuthFlows[id] = flow
	s.remoteMCPOAuthMu.Unlock()

	go s.runRemoteMCPOAuthFlow(flow, cfg, base)
	return flow, nil
}

func (s *Server) runRemoteMCPOAuthFlow(flow *remoteMCPOAuthFlow, cfg mcp.ServerConfig, base string) {
	defer flow.cancel()
	cfg.Enabled = true
	handler, err := s.newRemoteMCPOAuthHandler(flow, &cfg, base)
	if err != nil {
		flow.finish("failed", err.Error(), nil, nil)
		return
	}
	cfg.OAuthHandler = handler
	s.attachRemoteMCPOAuthPersistence(&cfg)
	reg := s.MCPRegistry()
	app, tools, err := reg.RegisterRemoteMCP(flow.ctx, cfg)
	if err != nil {
		if flow.ctx.Err() != nil {
			flow.finish("cancelled", "MCP sign-in was cancelled or expired.", nil, nil)
		} else {
			flow.finish("failed", err.Error(), nil, nil)
		}
		return
	}
	cfg.ID = app.ID
	if strings.TrimSpace(cfg.Env["MCP_OAUTH_REFRESH_TOKEN"]) != "" {
		s.attachRemoteMCPOAuthPersistence(&cfg)
	}
	if err := s.persistRemoteMCP(flow.ctx, cfg, app); err != nil {
		_ = reg.UnregisterRemoteMCP(context.Background(), app.ID)
		flow.finish("failed", "Cuan could not securely save this MCP connection.", nil, nil)
		return
	}
	if saved, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(flow.ctx, app.ID); getErr == nil && saved != nil {
		s.recordSyncedRemoteMCP(saved, app.Status)
	}
	flow.finish("connected", "", app, tools)
}

func (s *Server) remoteMCPOAuthFlow(id string) *remoteMCPOAuthFlow {
	s.remoteMCPOAuthMu.Lock()
	defer s.remoteMCPOAuthMu.Unlock()
	return s.remoteMCPOAuthFlows[id]
}

func (s *Server) handleStartRemoteMCPOAuth(w http.ResponseWriter, r *http.Request) {
	ownerID, err := s.authSvc.OwnerID(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusUnauthorized, "sign in to Cuan before connecting an MCP server")
		return
	}
	var req struct {
		ID                  string `json:"id"`
		ProjectID           string `json:"project_id"`
		Name                string `json:"name"`
		Description         string `json:"description"`
		BaseURL             string `json:"base_url"`
		Transport           string `json:"transport"`
		AllowPrivateNetwork *bool  `json:"allow_private_network"`
		OAuthClientID       string `json:"oauth_client_id"`
		OAuthClientSecret   string `json:"oauth_client_secret"`
		ClearOAuthClient    bool   `json:"clear_oauth_client"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	cfg := mcp.ServerConfig{
		ID: strings.TrimSpace(req.ID), ProjectID: strings.TrimSpace(req.ProjectID), Name: strings.TrimSpace(req.Name), Description: strings.TrimSpace(req.Description),
		BaseURL: strings.TrimSpace(req.BaseURL), Transport: mcp.TransportType(strings.TrimSpace(req.Transport)), Enabled: true,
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
	if cfg.Name == "" || cfg.BaseURL == "" {
		respondJSONError(w, http.StatusBadRequest, "connector name and MCP server URL are required")
		return
	}
	if cfg.ProjectID != "" {
		if s.projectSvc == nil {
			respondJSONError(w, http.StatusServiceUnavailable, "project-scoped MCP connectors are unavailable")
			return
		}
		if _, err := s.projectSvc.Get(r.Context(), cfg.ProjectID); err != nil {
			respondJSONError(w, http.StatusBadRequest, "selected project was not found")
			return
		}
	}
	if cfg.Transport == "" {
		cfg.Transport = mcp.TransportHTTP
	}
	cfg.Env = make(map[string]string)
	if cfg.ID != "" && s.remoteMCPRepo != nil {
		if existing, getErr := s.remoteMCPRepo.GetRemoteMCPConnector(r.Context(), cfg.ID); getErr == nil && existing != nil {
			_, savedEnv, _, _ := s.decryptRemoteMCPConfigSecrets(existing.ID, existing.APIKeyEncrypted)
			if savedEnv[remoteMCPOAuthClientModeEnv] == remoteMCPOAuthPreregisteredMode {
				cfg.Env[remoteMCPOAuthClientModeEnv] = remoteMCPOAuthPreregisteredMode
				cfg.Env[remoteMCPOAuthClientIDEnv] = savedEnv[remoteMCPOAuthClientIDEnv]
				cfg.Env[remoteMCPOAuthClientSecretEnv] = savedEnv[remoteMCPOAuthClientSecretEnv]
			}
		} else if getErr != nil && !errors.Is(getErr, cuanDB.ErrRemoteMCPNotFound) {
			respondJSONError(w, http.StatusServiceUnavailable, "saved MCP connection settings are unavailable")
			return
		}
	}
	if err := applyRemoteMCPPreregisteredOAuthClient(cfg.Env, req.OAuthClientID, req.OAuthClientSecret, req.ClearOAuthClient); err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	flow, err := s.newRemoteMCPOAuthFlow(ownerID, cfg)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	base, _ := s.remoteMCPOAuthBaseURL()
	http.SetCookie(w, &http.Cookie{Name: remoteMCPOAuthCookie, Value: flow.id, Path: remoteMCPOAuthCallbackPath, HttpOnly: true, Secure: strings.HasPrefix(base, "https://"), SameSite: http.SameSiteLaxMode, Expires: flow.expires, MaxAge: int(remoteMCPOAuthFlowTTL.Seconds())})
	respondJSON(w, http.StatusAccepted, map[string]any{"status": "starting", "flow_id": flow.id})
}

func (s *Server) handleRemoteMCPOAuthStatus(w http.ResponseWriter, r *http.Request) {
	ownerID, err := s.authSvc.OwnerID(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusUnauthorized, "sign in to Cuan to view this MCP connection")
		return
	}
	flow := s.remoteMCPOAuthFlow(chi.URLParam(r, "flowID"))
	if flow == nil || flow.ownerID != ownerID || time.Now().After(flow.expires) {
		respondJSONError(w, http.StatusNotFound, "MCP sign-in session expired")
		return
	}
	status, message, authorizationURL, app, tools := flow.snapshot()
	respondJSON(w, http.StatusOK, map[string]any{"status": status, "message": message, "authorization_url": authorizationURL, "app": app, "tools": tools})
}

func (s *Server) handleCancelRemoteMCPOAuth(w http.ResponseWriter, r *http.Request) {
	ownerID, err := s.authSvc.OwnerID(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusUnauthorized, "sign in to Cuan to cancel this MCP connection")
		return
	}
	flow := s.remoteMCPOAuthFlow(chi.URLParam(r, "flowID"))
	if flow == nil || flow.ownerID != ownerID {
		respondJSONError(w, http.StatusNotFound, "MCP sign-in session expired")
		return
	}
	flow.mu.RLock()
	done := flow.status == "connected" || flow.status == "failed" || flow.status == "cancelled"
	flow.mu.RUnlock()
	if !done {
		flow.cancel()
		flow.finish("cancelled", "MCP sign-in was cancelled.", nil, nil)
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (s *Server) handleRemoteMCPOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	cookie, err := r.Cookie(remoteMCPOAuthCookie)
	if err != nil || len(cookie.Value) != 64 {
		http.Error(w, "This Cuan MCP sign-in session expired. Return to Cuan and try again.", http.StatusBadRequest)
		return
	}
	flow := s.remoteMCPOAuthFlow(cookie.Value)
	if flow == nil || time.Now().After(flow.expires) {
		http.Error(w, "This Cuan MCP sign-in session expired. Return to Cuan and try again.", http.StatusBadRequest)
		return
	}
	var result remoteMCPOAuthCodeResult
	if strings.TrimSpace(r.URL.Query().Get("error")) != "" {
		result.err = errors.New("authorization was declined by the provider")
	} else {
		code := strings.TrimSpace(r.URL.Query().Get("code"))
		state := strings.TrimSpace(r.URL.Query().Get("state"))
		iss := strings.TrimSpace(r.URL.Query().Get("iss"))
		if code == "" || len(code) > 4096 || state == "" || len(state) > 512 || len(iss) > 2048 {
			http.Error(w, "The authorization response is incomplete. Return to Cuan and try again.", http.StatusBadRequest)
			return
		}
		result = remoteMCPOAuthCodeResult{code: code, state: state, iss: iss}
	}
	flow.mu.Lock()
	if flow.status != "authorizing" || flow.callbackReceived {
		flow.mu.Unlock()
		http.Error(w, "This Cuan MCP authorization response was already received.", http.StatusConflict)
		return
	}
	flow.callbackReceived = true
	flow.mu.Unlock()
	select {
	case flow.codeResult <- result:
	case <-flow.ctx.Done():
		http.Error(w, "This Cuan MCP sign-in session has expired.", http.StatusGone)
		return
	default:
		http.Error(w, "This Cuan MCP authorization response was already received.", http.StatusConflict)
		return
	}
	base, _ := s.remoteMCPOAuthBaseURL()
	http.SetCookie(w, &http.Cookie{Name: remoteMCPOAuthCookie, Value: "", Path: remoteMCPOAuthCallbackPath, HttpOnly: true, Secure: strings.HasPrefix(base, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: -1})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("<!doctype html><html><head><meta charset=\"utf-8\"><title>Cuan MCP sign-in</title></head><body><p>Sign-in response received. Return to the Cuan window to finish connecting.</p></body></html>"))
}

func (s *Server) handleRemoteMCPOAuthClientMetadata(w http.ResponseWriter, r *http.Request) {
	base, err := s.remoteMCPOAuthBaseURL()
	if err != nil {
		http.Error(w, "MCP client metadata is unavailable until CUAN_PUBLIC_APP_URL is configured.", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	respondJSON(w, http.StatusOK, remoteMCPOAuthDocument(base))
}
