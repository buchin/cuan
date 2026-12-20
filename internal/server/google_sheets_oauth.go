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
	"os"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/mcp"
)

const (
	googleSheetsAppID        = mcp.AppGoogleSheetsID
	googleSheetsMCPURL       = "https://sheetsmcp.googleapis.com/mcp/v1self"
	googleSheetsAuthorize    = "https://accounts.google.com/o/oauth2/v2/auth"
	googleSheetsTokenURL     = "https://oauth2.googleapis.com/token"
	googleSheetsCallbackPath = "/api/v1/integrations/google-sheets/oauth/callback"
	googleSheetsScope        = "https://www.googleapis.com/auth/drive.readonly https://www.googleapis.com/auth/drive.file https://www.googleapis.com/auth/spreadsheets.readonly https://www.googleapis.com/auth/spreadsheets"
)

type googleSheetsOAuthFlow struct {
	Owner, CookieHash, CodeVerifier string
	Expires                         time.Time
}

var googleSheetsOAuthFlows = struct {
	sync.Mutex
	flows map[string]googleSheetsOAuthFlow
}{flows: map[string]googleSheetsOAuthFlow{}}

var googleSheetsOAuthHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var googleSheetsOAuthTokenURL = googleSheetsTokenURL
var googleSheetsRemoteURL = googleSheetsMCPURL

func googleSheetsOAuthConfig() (clientID, clientSecret, callback string, ok bool) {
	clientID = strings.TrimSpace(os.Getenv("CUAN_GOOGLE_SHEETS_CLIENT_ID"))
	clientSecret = strings.TrimSpace(os.Getenv("CUAN_GOOGLE_SHEETS_CLIENT_SECRET"))
	callback = strings.TrimSpace(os.Getenv("CUAN_GOOGLE_SHEETS_REDIRECT_URL"))
	u, err := url.Parse(callback)
	valid := err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == googleSheetsCallbackPath && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))
	return clientID, clientSecret, callback, valid && clientID != "" && clientSecret != ""
}

func (s *Server) handleGoogleSheetsOAuth(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	clientID, _, callback, configured := googleSheetsOAuthConfig()
	if r.Method == http.MethodGet {
		s.syncMCPRegistryState(r.Context())
		connected := false
		if app, err := s.MCPRegistry().GetApp(googleSheetsAppID); err == nil {
			connected = app.Status == "connected" && app.ConnectionSupported
		}
		respondJSON(w, http.StatusOK, map[string]any{"configured": configured, "connected": connected})
		return
	}
	if !configured {
		respondJSONError(w, http.StatusServiceUnavailable, "Google Sheets sign-in is not configured yet.")
		return
	}
	var body struct{}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil {
		respondJSONError(w, http.StatusBadRequest, "Invalid Google Sheets connection request.")
		return
	}
	state, err := oauthRandom()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start Google Sheets sign-in.")
		return
	}
	cookie, err := oauthRandom()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start Google Sheets sign-in.")
		return
	}
	verifier, err := oauthRandom()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Could not start Google Sheets sign-in.")
		return
	}
	googleSheetsOAuthFlows.Lock()
	for key, flow := range googleSheetsOAuthFlows.flows {
		if time.Now().After(flow.Expires) {
			delete(googleSheetsOAuthFlows.flows, key)
		}
	}
	if len(googleSheetsOAuthFlows.flows) >= 100 {
		googleSheetsOAuthFlows.Unlock()
		respondJSONError(w, http.StatusTooManyRequests, "Too many pending Google Sheets connections. Try again later.")
		return
	}
	googleSheetsOAuthFlows.flows[oauthHash(state)] = googleSheetsOAuthFlow{Owner: owner, CookieHash: oauthHash(cookie), CodeVerifier: verifier, Expires: time.Now().Add(10 * time.Minute)}
	googleSheetsOAuthFlows.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "cuan_google_sheets_oauth", Value: cookie, Path: googleSheetsCallbackPath, HttpOnly: true, Secure: strings.HasPrefix(callback, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	challenge := sha256.Sum256([]byte(verifier))
	values := url.Values{
		"client_id":              {clientID},
		"redirect_uri":           {callback},
		"response_type":          {"code"},
		"scope":                  {"openid email " + googleSheetsScope},
		"state":                  {state},
		"access_type":            {"offline"},
		"prompt":                 {"consent"},
		"include_granted_scopes": {"true"},
		"code_challenge":         {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method":  {"S256"},
	}
	respondJSON(w, http.StatusOK, map[string]string{"authorize_url": googleSheetsAuthorize + "?" + values.Encode()})
}

func (s *Server) handleGoogleSheetsOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	state := r.URL.Query().Get("state")
	cookie, cookieErr := r.Cookie("cuan_google_sheets_oauth")
	googleSheetsOAuthFlows.Lock()
	flow, exists := googleSheetsOAuthFlows.flows[oauthHash(state)]
	valid := exists && len(state) == 64 && cookieErr == nil && time.Now().Before(flow.Expires)
	if valid {
		valid = subtle.ConstantTimeCompare([]byte(flow.CookieHash), []byte(oauthHash(cookie.Value))) == 1
	}
	if valid {
		delete(googleSheetsOAuthFlows.flows, oauthHash(state))
	}
	googleSheetsOAuthFlows.Unlock()
	redirect := func(status string) {
		http.Redirect(w, r, "/settings/apps-skills?google_sheets_status="+url.QueryEscape(status), http.StatusSeeOther)
	}
	if !valid {
		redirect("expired")
		return
	}
	_, clientSecret, callback, configured := googleSheetsOAuthConfig()
	if !configured {
		redirect("unavailable")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "cuan_google_sheets_oauth", Value: "", Path: googleSheetsCallbackPath, HttpOnly: true, Secure: strings.HasPrefix(callback, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: -1})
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
	clientID, _, _, _ := googleSheetsOAuthConfig()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"redirect_uri":  {callback},
		"code_verifier": {flow.CodeVerifier},
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, googleSheetsOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		redirect("failed")
		return
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response, err := googleSheetsOAuthHTTP.Do(request)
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
		// OAuth 2.0 omits scope when the granted set equals the requested set.
		grantedScopes = googleSheetsScope
	}
	if response.StatusCode != http.StatusOK || decodeErr != nil || token.AccessToken == "" || token.RefreshToken == "" || !strings.EqualFold(token.TokenType, "Bearer") || token.Error != "" || !hasAllOAuthScopes(grantedScopes, googleSheetsScope) {
		redirect("failed")
		return
	}

	env := map[string]string{
		"MCP_OAUTH_CLIENT_ID":     clientID,
		"MCP_OAUTH_CLIENT_SECRET": clientSecret,
		"MCP_OAUTH_REFRESH_TOKEN": token.RefreshToken,
		"MCP_OAUTH_TOKEN_URL":     googleSheetsOAuthTokenURL,
	}
	cfg := mcp.ServerConfig{ID: googleSheetsAppID, Name: "Google Sheets", Description: "Google Workspace Sheets MCP, connected with your Google account.", BaseURL: googleSheetsRemoteURL, Transport: mcp.TransportHTTP, Env: env, Enabled: true}
	if _, _, _, err := s.upsertAndPersistRemoteMCP(r.Context(), cfg, true); err != nil {
		redirect("failed")
		return
	}
	redirect("connected")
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

func revokeGoogleSheetsToken(ctx context.Context, token string) error {
	form := url.Values{"token": {token}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := googleSheetsOAuthHTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("Google token revocation failed")
	}
	return nil
}
