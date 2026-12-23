package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	cuancrypto "github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/mcp"
)

const (
	googleWorkspaceOAuthConfigProjectID = "default"
	googleWorkspaceOAuthConfigType      = "google_workspace_oauth"
)

type googleWorkspaceOAuthCredentials struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RedirectURL  string `json:"redirect_url"`
}

type googleWorkspaceOAuthConfigView struct {
	Configured      bool   `json:"configured"`
	Source          string `json:"source"`
	ClientID        string `json:"client_id"`
	RedirectURL     string `json:"redirect_url"`
	HasClientSecret bool   `json:"has_client_secret"`
}

// googleWorkspaceEnvironmentConfig treats any explicitly supplied workspace
// variable as authoritative, including an empty value. A partial environment
// configuration must fail closed instead of silently switching to stored keys.
func googleWorkspaceEnvironmentConfig(serviceID string) (googleWorkspaceOAuthCredentials, string, bool) {
	read := func(key string) (string, bool) {
		value, present := os.LookupEnv(key)
		return strings.TrimSpace(value), present
	}
	clientID, hasClientID := read("CUAN_GOOGLE_WORKSPACE_CLIENT_ID")
	clientSecret, hasClientSecret := read("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET")
	redirectURL, hasRedirectURL := read("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL")
	if hasClientID || hasClientSecret || hasRedirectURL {
		return googleWorkspaceOAuthCredentials{ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL}, "environment", true
	}
	if serviceID == mcp.AppGoogleSheetsID {
		clientID, hasClientID = read("CUAN_GOOGLE_SHEETS_CLIENT_ID")
		clientSecret, hasClientSecret = read("CUAN_GOOGLE_SHEETS_CLIENT_SECRET")
		redirectURL, hasRedirectURL = read("CUAN_GOOGLE_SHEETS_REDIRECT_URL")
		if hasClientID || hasClientSecret || hasRedirectURL {
			return googleWorkspaceOAuthCredentials{ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL}, "legacy_environment", true
		}
	}
	return googleWorkspaceOAuthCredentials{}, "", false
}

func googleWorkspaceOAuthConfigValid(credentials googleWorkspaceOAuthCredentials, expectedPath string) bool {
	if strings.TrimSpace(credentials.ClientID) == "" || strings.TrimSpace(credentials.ClientSecret) == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(credentials.RedirectURL))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != expectedPath {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
}

func (s *Server) loadGoogleWorkspaceOAuthCredentials(ctx context.Context, serviceID string) (googleWorkspaceOAuthCredentials, string, error) {
	if _, supported := googleWorkspaceServices[serviceID]; !supported {
		return googleWorkspaceOAuthCredentials{}, "", fmt.Errorf("unsupported Google Workspace service")
	}
	if credentials, source, present := googleWorkspaceEnvironmentConfig(serviceID); present {
		return credentials, source, nil
	}
	if s == nil || s.projectIntegrationRepo == nil {
		return googleWorkspaceOAuthCredentials{}, "unconfigured", nil
	}
	integration, err := s.projectIntegrationRepo.GetIntegrationByProjectAndType(ctx, googleWorkspaceOAuthConfigProjectID, googleWorkspaceOAuthConfigType)
	if errors.Is(err, cuanDB.ErrIntegrationNotFound) {
		return googleWorkspaceOAuthCredentials{}, "unconfigured", nil
	}
	if err != nil {
		return googleWorkspaceOAuthCredentials{}, "", err
	}
	if integration == nil || strings.TrimSpace(integration.ConfigEncrypted) == "" {
		return googleWorkspaceOAuthCredentials{}, "unconfigured", nil
	}
	secret, err := s.remoteMCPSecret()
	if err != nil {
		return googleWorkspaceOAuthCredentials{}, "", err
	}
	clear, err := cuancrypto.DecryptStringAES256GCM(integration.ConfigEncrypted, secret)
	if err != nil {
		return googleWorkspaceOAuthCredentials{}, "", fmt.Errorf("decrypt Google Workspace OAuth configuration: %w", err)
	}
	var credentials googleWorkspaceOAuthCredentials
	if err := json.Unmarshal([]byte(clear), &credentials); err != nil {
		return googleWorkspaceOAuthCredentials{}, "", fmt.Errorf("decode Google Workspace OAuth configuration: %w", err)
	}
	return credentials, "stored", nil
}

func (s *Server) loadGoogleWorkspaceOAuthSetupCredentials(ctx context.Context) (googleWorkspaceOAuthCredentials, string, error) {
	credentials, source, err := s.loadGoogleWorkspaceOAuthCredentials(ctx, mcp.AppGoogleDriveID)
	if err != nil || source != "unconfigured" {
		return credentials, source, err
	}
	// Keep the original Sheets-only environment setup visible and authoritative
	// while owners migrate to the shared Workspace configuration.
	if legacy, legacySource, present := googleWorkspaceEnvironmentConfig(mcp.AppGoogleSheetsID); present {
		return legacy, legacySource, nil
	}
	return credentials, source, nil
}

func googleWorkspaceOAuthConfigResponse(credentials googleWorkspaceOAuthCredentials, source string) googleWorkspaceOAuthConfigView {
	expectedPath := googleWorkspaceCallbackPath
	if source == "legacy_environment" {
		expectedPath = googleSheetsLegacyCallback
	}
	return googleWorkspaceOAuthConfigView{
		Configured:      googleWorkspaceOAuthConfigValid(credentials, expectedPath),
		Source:          source,
		ClientID:        credentials.ClientID,
		RedirectURL:     credentials.RedirectURL,
		HasClientSecret: credentials.ClientSecret != "",
	}
}

func (s *Server) handleGoogleWorkspaceOAuthConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		credentials, source, err := s.loadGoogleWorkspaceOAuthSetupCredentials(r.Context())
		if err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "Google Workspace setup could not be read.")
			return
		}
		respondJSON(w, http.StatusOK, googleWorkspaceOAuthConfigResponse(credentials, source))
		return
	}
	if r.Method != http.MethodPut {
		respondJSONError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	var request googleWorkspaceOAuthCredentials
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondJSONError(w, http.StatusBadRequest, "Enter a valid Google Workspace setup.")
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		respondJSONError(w, http.StatusBadRequest, "Enter a valid Google Workspace setup.")
		return
	}
	request.ClientID = strings.TrimSpace(request.ClientID)
	request.RedirectURL = strings.TrimSpace(request.RedirectURL)
	request.ClientSecret = strings.TrimSpace(request.ClientSecret)
	if len(request.ClientID) > 4096 || len(request.ClientSecret) > 8192 || request.ClientID == "" {
		respondJSONError(w, http.StatusBadRequest, "Enter a valid Google OAuth client ID and secret.")
		return
	}
	if !googleWorkspaceOAuthConfigValid(googleWorkspaceOAuthCredentials{
		ClientID: request.ClientID, ClientSecret: "present", RedirectURL: request.RedirectURL,
	}, googleWorkspaceCallbackPath) {
		respondJSONError(w, http.StatusBadRequest, "Use the exact HTTPS Google Workspace callback URL shown in this setup.")
		return
	}
	if s == nil || s.projectIntegrationRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Secure settings storage is unavailable.")
		return
	}
	previous, source, err := s.loadGoogleWorkspaceOAuthSetupCredentials(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Google Workspace setup could not be read.")
		return
	}
	if source == "environment" || source == "legacy_environment" {
		respondJSONError(w, http.StatusConflict, "Google Workspace setup is managed by the server environment.")
		return
	}
	if request.ClientSecret == "" {
		request.ClientSecret = previous.ClientSecret
	}
	if request.ClientSecret == "" {
		respondJSONError(w, http.StatusBadRequest, "Enter the Google OAuth client secret for the first setup.")
		return
	}
	secret, err := s.remoteMCPSecret()
	if err != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Secure settings storage is not configured.")
		return
	}
	clear, err := json.Marshal(request)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Google Workspace setup could not be saved.")
		return
	}
	encrypted, err := cuancrypto.EncryptStringAES256GCM(string(clear), secret)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Google Workspace setup could not be saved.")
		return
	}

	integration, err := s.projectIntegrationRepo.GetIntegrationByProjectAndType(r.Context(), googleWorkspaceOAuthConfigProjectID, googleWorkspaceOAuthConfigType)
	if errors.Is(err, cuanDB.ErrIntegrationNotFound) {
		integration = &cuanDB.ProjectIntegration{
			ID:              cuanDB.GenerateUUID(),
			ProjectID:       googleWorkspaceOAuthConfigProjectID,
			IntegrationType: googleWorkspaceOAuthConfigType,
			ConfigEncrypted: encrypted,
			Status:          "active",
		}
		err = s.projectIntegrationRepo.CreateIntegration(r.Context(), integration)
		if errors.Is(err, cuanDB.ErrIntegrationAlreadyExists) {
			integration, err = s.projectIntegrationRepo.GetIntegrationByProjectAndType(r.Context(), googleWorkspaceOAuthConfigProjectID, googleWorkspaceOAuthConfigType)
			if err == nil {
				integration.ConfigEncrypted = encrypted
				err = s.projectIntegrationRepo.UpdateIntegration(r.Context(), integration)
			}
		}
	} else if err == nil && integration != nil {
		integration.ConfigEncrypted = encrypted
		integration.Status = "active"
		err = s.projectIntegrationRepo.UpdateIntegration(r.Context(), integration)
	}
	if err != nil || integration == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Google Workspace setup could not be saved.")
		return
	}
	respondJSON(w, http.StatusOK, googleWorkspaceOAuthConfigResponse(request, "stored"))
}
