package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/mcp"
)

const (
	googleWorkspaceAuthorize    = "https://accounts.google.com/o/oauth2/v2/auth"
	googleWorkspaceTokenURL     = "https://oauth2.googleapis.com/token"
	googleWorkspaceCallbackPath = "/api/v1/integrations/google-workspace/oauth/callback"
	googleSheetsLegacyCallback  = "/api/v1/integrations/google-sheets/oauth/callback"
	googleSheetsScope           = "https://www.googleapis.com/auth/drive.readonly https://www.googleapis.com/auth/drive.file https://www.googleapis.com/auth/spreadsheets.readonly https://www.googleapis.com/auth/spreadsheets"
	googleDriveScope            = "https://www.googleapis.com/auth/drive.readonly https://www.googleapis.com/auth/drive.file"
	googleTasksScope            = "https://www.googleapis.com/auth/tasks.readonly https://www.googleapis.com/auth/tasks"
	googleGmailScope            = "https://www.googleapis.com/auth/gmail.readonly https://www.googleapis.com/auth/gmail.compose"
	googleCalendarScope         = "https://www.googleapis.com/auth/calendar.calendarlist.readonly https://www.googleapis.com/auth/calendar.events.freebusy https://www.googleapis.com/auth/calendar.events.readonly https://www.googleapis.com/auth/calendar.events"
	googleDocsScope             = "https://www.googleapis.com/auth/drive.readonly https://www.googleapis.com/auth/drive.file https://www.googleapis.com/auth/documents.readonly https://www.googleapis.com/auth/documents"
	googleChatScope             = "https://www.googleapis.com/auth/chat.spaces.readonly https://www.googleapis.com/auth/chat.memberships.readonly https://www.googleapis.com/auth/chat.messages.readonly"
	googleSlidesScope           = "https://www.googleapis.com/auth/presentations"
	googlePeopleScope           = "https://www.googleapis.com/auth/contacts.readonly https://www.googleapis.com/auth/directory.readonly https://www.googleapis.com/auth/userinfo.profile"
)

type googleWorkspaceService struct {
	ID, Name, URL, Scope string
}

var googleWorkspaceServices = map[string]googleWorkspaceService{
	mcp.AppGoogleSheetsID:   {ID: mcp.AppGoogleSheetsID, Name: "Google Sheets", URL: "https://sheetsmcp.googleapis.com/mcp/v1", Scope: googleSheetsScope},
	mcp.AppGoogleDriveID:    {ID: mcp.AppGoogleDriveID, Name: "Google Drive", URL: "https://drivemcp.googleapis.com/mcp/v1", Scope: googleDriveScope},
	mcp.AppGoogleTasksID:    {ID: mcp.AppGoogleTasksID, Name: "Google Tasks", URL: "https://tasksmcp.googleapis.com/mcp/v1", Scope: googleTasksScope},
	mcp.AppGoogleGmailID:    {ID: mcp.AppGoogleGmailID, Name: "Gmail", URL: "https://gmailmcp.googleapis.com/mcp/v1", Scope: googleGmailScope},
	mcp.AppGoogleCalendarID: {ID: mcp.AppGoogleCalendarID, Name: "Google Calendar", URL: "https://calendarmcp.googleapis.com/mcp/v1", Scope: googleCalendarScope},
	mcp.AppGoogleDocsID:     {ID: mcp.AppGoogleDocsID, Name: "Google Docs", URL: "https://docsmcp.googleapis.com/mcp/v1", Scope: googleDocsScope},
	mcp.AppGoogleChatID:     {ID: mcp.AppGoogleChatID, Name: "Google Chat", URL: "https://chatmcp.googleapis.com/mcp/v1", Scope: googleChatScope},
	mcp.AppGoogleSlidesID:   {ID: mcp.AppGoogleSlidesID, Name: "Google Slides", URL: "https://slidesmcp.googleapis.com/mcp/v1", Scope: googleSlidesScope},
	mcp.AppGooglePeopleID:   {ID: mcp.AppGooglePeopleID, Name: "Google Contacts", URL: "https://people.googleapis.com/mcp/v1", Scope: googlePeopleScope},
}

type googleWorkspaceOAuthFlow struct {
	Owner, AppID, CookieHash, CodeVerifier string
	Expires                                time.Time
}

var googleWorkspaceOAuthFlows = struct {
	sync.Mutex
	flows map[string]googleWorkspaceOAuthFlow
}{flows: map[string]googleWorkspaceOAuthFlow{}}

var googleWorkspaceOAuthHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var googleWorkspaceOAuthTokenURL = googleWorkspaceTokenURL

func googleWorkspaceOAuthConfig(serviceID string) (clientID, clientSecret, callback string, ok bool) {
	if _, exists := googleWorkspaceServices[serviceID]; !exists {
		return "", "", "", false
	}
	config, source, present := googleWorkspaceEnvironmentConfig(serviceID)
	if !present {
		return "", "", "", false
	}
	expectedPath := googleWorkspaceCallbackPath
	if source == "legacy_environment" {
		expectedPath = googleSheetsLegacyCallback
	}
	return config.ClientID, config.ClientSecret, config.RedirectURL, googleWorkspaceOAuthConfigValid(config, expectedPath)
}

func (s *Server) handleGoogleSheetsOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleSheetsID)
}

func (s *Server) handleGoogleDriveOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleDriveID)
}

func (s *Server) handleGoogleTasksOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleTasksID)
}

func (s *Server) handleGoogleGmailOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleGmailID)
}

func (s *Server) handleGoogleCalendarOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleCalendarID)
}

func (s *Server) handleGoogleDocsOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleDocsID)
}

func (s *Server) handleGoogleChatOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleChatID)
}

func (s *Server) handleGoogleSlidesOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGoogleSlidesID)
}

func (s *Server) handleGooglePeopleOAuth(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuth(w, r, mcp.AppGooglePeopleID)
}

func (s *Server) handleGoogleWorkspaceOAuth(w http.ResponseWriter, r *http.Request, serviceID string) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	service, supported := googleWorkspaceServices[serviceID]
	if !supported {
		respondJSONError(w, http.StatusNotFound, "Google Workspace service is not supported.")
		return
	}
	credentials, source, configErr := s.loadGoogleWorkspaceOAuthCredentials(r.Context(), serviceID)
	configured := configErr == nil && googleWorkspaceOAuthConfigValid(credentials, googleWorkspaceCallbackPath)
	if source == "legacy_environment" {
		configured = configErr == nil && googleWorkspaceOAuthConfigValid(credentials, googleSheetsLegacyCallback)
	}
	if configErr != nil {
		respondJSONError(w, http.StatusServiceUnavailable, service.Name+" sign-in settings are temporarily unavailable.")
		return
	}
	if r.Method == http.MethodGet {
		s.syncMCPRegistryState(r.Context())
		connected := false
		if app, err := s.MCPRegistry().GetApp(serviceID); err == nil {
			connected = app.Status == "connected" && app.ConnectionSupported
		}
		respondJSON(w, http.StatusOK, map[string]any{"configured": configured, "connected": connected})
		return
	}
	if !configured {
		respondJSONError(w, http.StatusServiceUnavailable, service.Name+" sign-in is not configured yet.")
		return
	}
	var body struct{}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid Google Workspace connection request.")
		return
	}
	state, err := oauthRandom()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start Google sign-in.")
		return
	}
	cookie, err := oauthRandom()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start Google sign-in.")
		return
	}
	verifier, err := oauthRandom()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start Google sign-in.")
		return
	}
	googleWorkspaceOAuthFlows.Lock()
	for key, flow := range googleWorkspaceOAuthFlows.flows {
		if time.Now().After(flow.Expires) {
			delete(googleWorkspaceOAuthFlows.flows, key)
		}
	}
	if len(googleWorkspaceOAuthFlows.flows) >= 100 {
		googleWorkspaceOAuthFlows.Unlock()
		respondJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many pending Google connections. Try again later."})
		return
	}
	googleWorkspaceOAuthFlows.flows[oauthHash(state)] = googleWorkspaceOAuthFlow{Owner: owner, AppID: serviceID, CookieHash: oauthHash(cookie), CodeVerifier: verifier, Expires: time.Now().Add(10 * time.Minute)}
	googleWorkspaceOAuthFlows.Unlock()
	cookieName := googleWorkspaceCookieName(serviceID)
	callbackURL, _ := url.Parse(credentials.RedirectURL)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: cookie, Path: callbackURL.Path, HttpOnly: true, Secure: strings.HasPrefix(credentials.RedirectURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	challenge := sha256.Sum256([]byte(verifier))
	values := url.Values{
		"client_id":              {credentials.ClientID},
		"redirect_uri":           {credentials.RedirectURL},
		"response_type":          {"code"},
		"scope":                  {"openid email " + service.Scope},
		"state":                  {state},
		"access_type":            {"offline"},
		"prompt":                 {"consent"},
		"include_granted_scopes": {"true"},
		"code_challenge":         {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method":  {"S256"},
	}
	respondJSON(w, http.StatusOK, map[string]string{"authorize_url": googleWorkspaceAuthorize + "?" + values.Encode()})
}

func googleWorkspaceCookieName(serviceID string) string {
	return "cuan_" + serviceID + "_oauth"
}

func (s *Server) handleGoogleSheetsOAuthCallback(w http.ResponseWriter, r *http.Request) {
	s.handleGoogleWorkspaceOAuthCallback(w, r)
}

func (s *Server) handleGoogleWorkspaceOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	state := r.URL.Query().Get("state")
	googleWorkspaceOAuthFlows.Lock()
	flow, exists := googleWorkspaceOAuthFlows.flows[oauthHash(state)]
	service, supported := googleWorkspaceServices[flow.AppID]
	cookie, cookieErr := r.Cookie(googleWorkspaceCookieName(flow.AppID))
	valid := exists && supported && len(state) == 64 && cookieErr == nil && time.Now().Before(flow.Expires)
	if valid {
		valid = subtle.ConstantTimeCompare([]byte(flow.CookieHash), []byte(oauthHash(cookie.Value))) == 1
	}
	if valid {
		delete(googleWorkspaceOAuthFlows.flows, oauthHash(state))
	}
	googleWorkspaceOAuthFlows.Unlock()
	statusKey := flow.AppID + "_status"
	redirect := func(status string) {
		if !supported {
			statusKey = "google_sheets_status"
		}
		http.Redirect(w, r, "/settings/apps-skills?"+url.QueryEscape(statusKey)+"="+url.QueryEscape(status), http.StatusSeeOther)
	}
	if !valid {
		redirect("expired")
		return
	}
	credentials, source, configErr := s.loadGoogleWorkspaceOAuthCredentials(r.Context(), flow.AppID)
	configured := configErr == nil && googleWorkspaceOAuthConfigValid(credentials, googleWorkspaceCallbackPath)
	if source == "legacy_environment" {
		configured = configErr == nil && googleWorkspaceOAuthConfigValid(credentials, googleSheetsLegacyCallback)
	}
	if !configured {
		redirect("unavailable")
		return
	}
	callbackURL, _ := url.Parse(credentials.RedirectURL)
	http.SetCookie(w, &http.Cookie{Name: googleWorkspaceCookieName(flow.AppID), Value: "", Path: callbackURL.Path, HttpOnly: true, Secure: strings.HasPrefix(credentials.RedirectURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: -1})
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if r.URL.Query().Get("error") != "" || code == "" {
		redirect("cancelled")
		return
	}
	current, err := s.authSvc.OwnerID(r.Context())
	if err != nil || current != flow.Owner {
		redirect("expired")
		return
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {credentials.ClientID}, "client_secret": {credentials.ClientSecret}, "redirect_uri": {credentials.RedirectURL}, "code_verifier": {flow.CodeVerifier}}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, googleWorkspaceOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		redirect("failed")
		return
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response, err := googleWorkspaceOAuthHTTP.Do(request)
	if err != nil {
		redirect("failed")
		return
	}
	defer response.Body.Close()
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
		TokenType    string `json:"token_type"`
		Error        string `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&token)
	grantedScopes := token.Scope
	if strings.TrimSpace(grantedScopes) == "" {
		grantedScopes = service.Scope
	}
	if response.StatusCode != http.StatusOK || decodeErr != nil || token.AccessToken == "" || token.RefreshToken == "" || !strings.EqualFold(token.TokenType, "Bearer") || token.Error != "" || !hasAllOAuthScopes(grantedScopes, service.Scope) {
		redirect("failed")
		return
	}
	env := map[string]string{"MCP_OAUTH_CLIENT_ID": credentials.ClientID, "MCP_OAUTH_CLIENT_SECRET": credentials.ClientSecret, "MCP_OAUTH_REFRESH_TOKEN": token.RefreshToken, "MCP_OAUTH_TOKEN_URL": googleWorkspaceOAuthTokenURL}
	cfg := mcp.ServerConfig{ID: service.ID, Name: service.Name, Description: service.Name + " MCP, connected with your Google account.", BaseURL: service.URL, Transport: mcp.TransportHTTP, Env: env, Enabled: true}
	if _, _, _, err := s.upsertAndPersistRemoteMCP(r.Context(), cfg, true); err != nil {
		redirect("failed")
		return
	}
	enabled, err := s.enableGoogleWorkspaceSkillForAgent(r.Context(), service.ID, "agent_cuan")
	if err != nil {
		redirect("connected_setup_failed")
		return
	}
	if !enabled {
		redirect("connected_skill_disabled")
		return
	}
	redirect("connected")
}

// enableGoogleWorkspaceSkillForAgent enables a newly connected Google service
// only when the agent has no saved preference for that skill. An explicit
// disabled preference survives reconnects.
func (s *Server) enableGoogleWorkspaceSkillForAgent(ctx context.Context, appID, agentID string) (bool, error) {
	skillID := mcp.GoogleWorkspaceSkillID(appID)
	if !mcp.IsGoogleWorkspaceAppID(appID) || skillID == "" {
		return false, errors.New("unsupported Google Workspace skill")
	}
	normAgentID := mcp.NormalizeSkillAgentID(agentID)
	if s.agentSkillPermRepo != nil {
		permissions, err := s.agentSkillPermRepo.ListAgentSkillPermissions(ctx)
		if err != nil {
			return false, err
		}
		for _, permission := range permissions {
			if permission != nil && mcp.NormalizeSkillAgentID(permission.AgentID) == normAgentID && permission.SkillID == skillID {
				return permission.Enabled, nil
			}
		}
	}

	reg := s.MCPRegistry()
	if _, err := reg.UpdateAgentSkills(normAgentID, []mcp.AgentSkillInput{{SkillID: skillID, Enabled: true}}); err != nil {
		return false, err
	}
	if s.agentSkillPermRepo != nil {
		if err := s.agentSkillPermRepo.SetAgentSkillPermission(ctx, normAgentID, skillID, true); err != nil {
			_, _ = reg.UpdateAgentSkills(normAgentID, []mcp.AgentSkillInput{{SkillID: skillID, Enabled: false}})
			return false, err
		}
	}
	return true, nil
}

func hasAllOAuthScopes(granted, required string) bool {
	grantedScopes := make(map[string]struct{})
	for _, scope := range strings.Fields(granted) {
		grantedScopes[scope] = struct{}{}
	}
	for _, scope := range strings.Fields(required) {
		if _, ok := grantedScopes[scope]; !ok {
			return false
		}
	}
	return true
}

func revokeGoogleWorkspaceToken(ctx context.Context, token string) error {
	form := url.Values{"token": {token}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := googleWorkspaceOAuthHTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("Google token revocation failed")
	}
	return nil
}
