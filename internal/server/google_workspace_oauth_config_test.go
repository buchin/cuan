package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	cuancrypto "github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
)

func isolateGoogleWorkspaceOAuthEnvironment(t *testing.T) {
	t.Helper()
	keys := []string{
		"CUAN_GOOGLE_WORKSPACE_CLIENT_ID",
		"CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET",
		"CUAN_GOOGLE_WORKSPACE_REDIRECT_URL",
		"CUAN_GOOGLE_SHEETS_CLIENT_ID",
		"CUAN_GOOGLE_SHEETS_CLIENT_SECRET",
		"CUAN_GOOGLE_SHEETS_REDIRECT_URL",
	}
	previous := make(map[string]string, len(keys))
	present := make(map[string]bool, len(keys))
	for _, key := range keys {
		previous[key], present[key] = os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("clear %s for fixture: %v", key, err)
		}
	}
	t.Cleanup(func() {
		for _, key := range keys {
			if present[key] {
				_ = os.Setenv(key, previous[key])
			} else {
				_ = os.Unsetenv(key)
			}
		}
	})
}

func TestGoogleWorkspaceOAuthConfigIsOwnerOnlyEncryptedAndSecretSafe(t *testing.T) {
	isolateGoogleWorkspaceOAuthEnvironment(t)
	s, token := setupTestChatServer(t)
	s.projectIntegrationRepo = cuanDB.NewMemoryProjectIntegrationRepository()
	callback := "https://cuan.example" + googleWorkspaceCallbackPath
	clientSecret := "fixture-google-client-secret"

	unauthorized := httptest.NewRecorder()
	s.Router().ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/v1/integrations/google-workspace/oauth/config", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated setup read: got %d, want 401", unauthorized.Code)
	}

	putConfig := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/google-workspace/oauth/config", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Router().ServeHTTP(rec, req)
		return rec
	}
	first := putConfig(`{"client_id":"fixture-client.apps.googleusercontent.com","client_secret":"` + clientSecret + `","redirect_url":"` + callback + `"}`)
	if first.Code != http.StatusOK {
		t.Fatalf("save Google setup: got %d %s", first.Code, first.Body.String())
	}
	if strings.Contains(first.Body.String(), clientSecret) {
		t.Fatal("save response exposed the Google client secret")
	}
	var view googleWorkspaceOAuthConfigView
	if err := json.Unmarshal(first.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Configured || view.Source != "stored" || !view.HasClientSecret || view.ClientID != "fixture-client.apps.googleusercontent.com" || view.RedirectURL != callback {
		t.Fatalf("unexpected saved configuration view: %+v", view)
	}

	stored, err := s.projectIntegrationRepo.GetIntegrationByProjectAndType(context.Background(), googleWorkspaceOAuthConfigProjectID, googleWorkspaceOAuthConfigType)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored.ConfigEncrypted, clientSecret) {
		t.Fatal("Google client secret was stored without encryption")
	}
	serverSecret, err := s.remoteMCPSecret()
	if err != nil {
		t.Fatal(err)
	}
	clear, err := cuancrypto.DecryptStringAES256GCM(stored.ConfigEncrypted, serverSecret)
	if err != nil {
		t.Fatalf("decrypt stored setup: %v", err)
	}
	var credentials googleWorkspaceOAuthCredentials
	if err := json.Unmarshal([]byte(clear), &credentials); err != nil {
		t.Fatal(err)
	}
	if credentials.ClientSecret != clientSecret {
		t.Fatal("encrypted setup did not preserve the client secret")
	}

	second := putConfig(`{"client_id":"updated-client.apps.googleusercontent.com","client_secret":"","redirect_url":"` + callback + `"}`)
	if second.Code != http.StatusOK || strings.Contains(second.Body.String(), clientSecret) {
		t.Fatalf("update must preserve the secret without returning it: %d %s", second.Code, second.Body.String())
	}
	stored, err = s.projectIntegrationRepo.GetIntegrationByProjectAndType(context.Background(), googleWorkspaceOAuthConfigProjectID, googleWorkspaceOAuthConfigType)
	if err != nil {
		t.Fatal(err)
	}
	clear, err = cuancrypto.DecryptStringAES256GCM(stored.ConfigEncrypted, serverSecret)
	if err != nil {
		t.Fatalf("decrypt updated setup: %v", err)
	}
	if err := json.Unmarshal([]byte(clear), &credentials); err != nil {
		t.Fatal(err)
	}
	if credentials.ClientID != "updated-client.apps.googleusercontent.com" || credentials.ClientSecret != clientSecret {
		t.Fatal("updating the client ID without a new secret did not preserve the existing secret")
	}

	get := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/google-workspace/oauth/config", nil)
	get.Header.Set("Authorization", "Bearer "+token)
	getRecorder := httptest.NewRecorder()
	s.Router().ServeHTTP(getRecorder, get)
	if getRecorder.Code != http.StatusOK || strings.Contains(getRecorder.Body.String(), clientSecret) {
		t.Fatalf("safe setup read failed or exposed the secret: %d %s", getRecorder.Code, getRecorder.Body.String())
	}
}

func TestGoogleWorkspaceOAuthConfigRejectsEnvironmentManagedWritesAndInvalidCallback(t *testing.T) {
	isolateGoogleWorkspaceOAuthEnvironment(t)
	s, token := setupTestChatServer(t)
	s.projectIntegrationRepo = cuanDB.NewMemoryProjectIntegrationRepository()
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "environment-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "environment-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)

	request := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/google-workspace/oauth/config", strings.NewReader(`{"client_id":"other-client","client_secret":"other-secret","redirect_url":"https://cuan.example`+googleWorkspaceCallbackPath+`"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	s.Router().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusConflict || strings.Contains(recorder.Body.String(), "environment-secret") {
		t.Fatalf("environment-managed setup should be read-only: %d %s", recorder.Code, recorder.Body.String())
	}

	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "")
	badCallback := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/google-workspace/oauth/config", strings.NewReader(`{"client_id":"fixture-client","client_secret":"fixture-secret","redirect_url":"https://cuan.example/api/v1/integrations/google-workspace/oauth/callback?next=evil"}`))
	badCallback.Header.Set("Authorization", "Bearer "+token)
	badRecorder := httptest.NewRecorder()
	s.Router().ServeHTTP(badRecorder, badCallback)
	if badRecorder.Code != http.StatusBadRequest || strings.Contains(badRecorder.Body.String(), "fixture-secret") {
		t.Fatalf("invalid callback must be rejected without echoing credentials: %d %s", badRecorder.Code, badRecorder.Body.String())
	}
}

func TestGoogleWorkspaceOAuthSetupRecognizesLegacySheetsEnvironment(t *testing.T) {
	isolateGoogleWorkspaceOAuthEnvironment(t)
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_SHEETS_CLIENT_ID", "legacy-client")
	t.Setenv("CUAN_GOOGLE_SHEETS_CLIENT_SECRET", "legacy-secret")
	t.Setenv("CUAN_GOOGLE_SHEETS_REDIRECT_URL", "https://cuan.example"+googleSheetsLegacyCallback)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/google-workspace/oauth/config", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	s.Router().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "legacy-secret") {
		t.Fatalf("legacy setup status should be safe and readable: %d %s", recorder.Code, recorder.Body.String())
	}
	var view googleWorkspaceOAuthConfigView
	if err := json.Unmarshal(recorder.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Configured || view.Source != "legacy_environment" || !view.HasClientSecret {
		t.Fatalf("legacy Sheets setup was not recognized as environment-managed: %+v", view)
	}
}
