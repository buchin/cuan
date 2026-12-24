package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/mcp"
)

func TestEnableGoogleWorkspaceSkillAfterConnectHonorsSavedPreference(t *testing.T) {
	t.Run("auto enables a newly connected service and persists it", func(t *testing.T) {
		s, _ := setupTestChatServer(t)
		s.mcpRegistry = mcp.NewRegistry()
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode MCP request: %v", err)
				return
			}
			if request.Method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			result := map[string]any{"capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
			switch request.Method {
			case "server/discover":
				result = map[string]any{"supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{}}
			case "initialize":
				result["protocolVersion"] = "2026-07-28"
			case "tools/list":
				result["tools"] = []any{map[string]any{
					"name":        "list_spaces",
					"description": "List Google Chat spaces",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				}}
			default:
				t.Errorf("unexpected MCP request %q", request.Method)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		}))
		defer provider.Close()

		appID := mcp.AppGoogleChatID
		if _, _, err := s.MCPRegistry().RestoreRemoteMCP(context.Background(), mcp.ServerConfig{
			ID: appID, Name: "Google Chat", BaseURL: provider.URL + "/mcp", Transport: mcp.TransportHTTP, Enabled: true, AllowPrivateNetwork: true,
		}); err != nil {
			t.Fatalf("connect fixture Google service: %v", err)
		}
		enabled, err := s.enableGoogleWorkspaceSkillForAgent(context.Background(), appID, "agent_cuan")
		if err != nil || !enabled {
			t.Fatalf("new Google connection should enable its skill: enabled=%v err=%v", enabled, err)
		}
		permissions, err := s.agentSkillPermRepo.ListAgentSkillPermissions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, permission := range permissions {
			if permission.AgentID == "agent_cuan" && permission.SkillID == mcp.SkillGoogleChatSyncID && permission.Enabled {
				found = true
			}
		}
		if !found {
			t.Fatal("Google Chat skill enablement was not persisted")
		}
	})

	t.Run("preserves an explicitly disabled skill", func(t *testing.T) {
		s, _ := setupTestChatServer(t)
		s.mcpRegistry = mcp.NewRegistry()
		if err := s.agentSkillPermRepo.SetAgentSkillPermission(context.Background(), "agent_cuan", mcp.SkillGoogleChatSyncID, false); err != nil {
			t.Fatal(err)
		}
		enabled, err := s.enableGoogleWorkspaceSkillForAgent(context.Background(), mcp.AppGoogleChatID, "agent_cuan")
		if err != nil || enabled {
			t.Fatalf("explicitly disabled Google Chat skill should stay off: enabled=%v err=%v", enabled, err)
		}
	})
}

func TestGoogleSheetsOAuthStartIsOwnerBoundAndRequestsMCPScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_SHEETS_CLIENT_ID", "fixture-client")
	t.Setenv("CUAN_GOOGLE_SHEETS_CLIENT_SECRET", "fixture-secret")
	t.Setenv("CUAN_GOOGLE_SHEETS_REDIRECT_URL", "https://cuan.example/api/v1/integrations/google-sheets/oauth/callback")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-sheets/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Google Sheets sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil || authorize.Host != "accounts.google.com" || authorize.Path != "/o/oauth2/v2/auth" {
		t.Fatalf("unexpected authorization URL: %q", response["authorize_url"])
	}
	q := authorize.Query()
	if q.Get("client_id") != "fixture-client" || q.Get("redirect_uri") != "https://cuan.example/api/v1/integrations/google-sheets/oauth/callback" || q.Get("response_type") != "code" || q.Get("access_type") != "offline" || q.Get("code_challenge_method") != "S256" || !hasAllOAuthScopes(q.Get("scope"), googleSheetsScope) || strings.Contains(response["authorize_url"], "fixture-secret") {
		t.Fatal("authorization request omitted OAuth safeguards or exposed a secret")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_sheets_oauth" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatal("Google OAuth browser binding cookie is not private")
	}

	callback := "/api/v1/integrations/google-sheets/oauth/callback?state=" + q.Get("state") + "&error=access_denied"
	wrong := httptest.NewRecorder()
	s.Router().ServeHTTP(wrong, httptest.NewRequest(http.MethodGet, callback, nil))
	if !strings.Contains(wrong.Header().Get("Location"), "google_sheets_status=expired") {
		t.Fatal("callback accepted OAuth state without its browser cookie")
	}
	request := httptest.NewRequest(http.MethodGet, callback, nil)
	request.AddCookie(cookies[0])
	done := httptest.NewRecorder()
	s.Router().ServeHTTP(done, request)
	if done.Code != http.StatusSeeOther || !strings.Contains(done.Header().Get("Location"), "google_sheets_status=cancelled") {
		t.Fatalf("OAuth denial should return a clear cancelled status: %d %s", done.Code, done.Header().Get("Location"))
	}
}

func TestGoogleSheetsOAuthRequiresAllMCPScopes(t *testing.T) {
	if got := googleWorkspaceServices["google_sheets"].URL; got != "https://sheetsmcp.googleapis.com/mcp/v1" {
		t.Fatalf("Google Sheets must use the form-enabled MCP endpoint, got %s", got)
	}
	all := strings.Fields(googleSheetsScope)
	if !hasAllOAuthScopes(strings.Join(all, " "), googleSheetsScope) {
		t.Fatal("all Google Sheets MCP scopes should be accepted")
	}
	if hasAllOAuthScopes(strings.Join(all[:len(all)-1], " "), googleSheetsScope) {
		t.Fatal("partial scopes must not be accepted as a complete Google Sheets connection")
	}
	if !hasAllOAuthScopes(strings.Join(append(all, "https://example.test/unrelated"), " "), googleSheetsScope) {
		t.Fatal("additional provider scopes should not invalidate a complete Google Sheets connection")
	}
}

func TestGoogleDriveOAuthUsesOwnerBoundServiceScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-drive/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Google Drive sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || !hasAllOAuthScopes(q.Get("scope"), googleDriveScope) || strings.Contains(response["authorize_url"], "workspace-secret") {
		t.Fatalf("unexpected Google Drive OAuth request: %s", response["authorize_url"])
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_drive_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("Google Drive browser binding cookie is not private: %+v", cookies)
	}
}

func TestGoogleTasksOAuthUsesOwnerBoundTaskScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-tasks/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Google Tasks sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || !hasAllOAuthScopes(q.Get("scope"), googleTasksScope) || strings.Contains(response["authorize_url"], "workspace-secret") {
		t.Fatalf("unexpected Google Tasks OAuth request: %s", response["authorize_url"])
	}
	if got := googleWorkspaceServices["google_tasks"].URL; got != "https://tasksmcp.googleapis.com/mcp/v1" {
		t.Fatalf("Google Tasks must use the form-enabled MCP endpoint, got %s", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_tasks_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("Google Tasks browser binding cookie is not private: %+v", cookies)
	}
}

func TestGoogleGmailOAuthUsesOwnerBoundReadAndDraftScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-gmail/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Gmail sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || !hasAllOAuthScopes(q.Get("scope"), googleGmailScope) || strings.Contains(response["authorize_url"], "workspace-secret") {
		t.Fatalf("unexpected Gmail OAuth request: %s", response["authorize_url"])
	}
	if got := googleWorkspaceServices["google_gmail"].URL; got != "https://gmailmcp.googleapis.com/mcp/v1" {
		t.Fatalf("Gmail must use the form-enabled MCP endpoint, got %s", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_gmail_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("Gmail browser binding cookie is not private: %+v", cookies)
	}
}

func TestGoogleCalendarOAuthUsesOwnerBoundScheduleScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-calendar/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Google Calendar sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || !hasAllOAuthScopes(q.Get("scope"), googleCalendarScope) || strings.Contains(response["authorize_url"], "workspace-secret") {
		t.Fatalf("unexpected Google Calendar OAuth request: %s", response["authorize_url"])
	}
	if got := googleWorkspaceServices["google_calendar"].URL; got != "https://calendarmcp.googleapis.com/mcp/v1" {
		t.Fatalf("Google Calendar must use the form-enabled MCP endpoint, got %s", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_calendar_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("Google Calendar browser binding cookie is not private: %+v", cookies)
	}
}

func TestGoogleDocsOAuthUsesOwnerBoundDocumentScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-docs/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Google Docs sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || !hasAllOAuthScopes(q.Get("scope"), googleDocsScope) || strings.Contains(response["authorize_url"], "workspace-secret") {
		t.Fatalf("unexpected Google Docs OAuth request: %s", response["authorize_url"])
	}
	if got := googleWorkspaceServices[mcp.AppGoogleDocsID].URL; got != "https://docsmcp.googleapis.com/mcp/v1" {
		t.Fatalf("Google Docs must use the form-enabled MCP endpoint, got %s", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_docs_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("Google Docs browser binding cookie is not private: %+v", cookies)
	}
}

func TestGoogleChatOAuthUsesOwnerBoundReadOnlyScopes(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
	t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-chat/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start Google Chat sign-in: %d %s", w.Code, w.Body.String())
	}
	var response map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	authorize, err := url.Parse(response["authorize_url"])
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || !hasAllOAuthScopes(q.Get("scope"), googleChatScope) || strings.Contains(response["authorize_url"], "workspace-secret") {
		t.Fatalf("unexpected Google Chat OAuth request: %s", response["authorize_url"])
	}
	if strings.Contains(q.Get("scope"), "chat.messages.create") || strings.Contains(q.Get("scope"), "chat.memberships ") {
		t.Fatalf("Google Chat read-only connector requested write scopes: %s", q.Get("scope"))
	}
	if got := googleWorkspaceServices[mcp.AppGoogleChatID].URL; got != "https://chatmcp.googleapis.com/mcp/v1" {
		t.Fatalf("Google Chat must use the form-enabled MCP endpoint, got %s", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "cuan_google_chat_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("Google Chat browser binding cookie is not private: %+v", cookies)
	}
}

func TestGoogleSlidesAndPeopleOAuthUseOfficialEndpointsAndScopes(t *testing.T) {
	tests := []struct {
		name, slug, appID, scope, endpoint string
	}{
		{name: "slides", slug: "google-slides", appID: mcp.AppGoogleSlidesID, scope: googleSlidesScope, endpoint: "https://slidesmcp.googleapis.com/mcp/v1"},
		{name: "people", slug: "google-people", appID: mcp.AppGooglePeopleID, scope: googlePeopleScope, endpoint: "https://people.googleapis.com/mcp/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, token := setupTestChatServer(t)
			t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_ID", "workspace-client")
			t.Setenv("CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET", "workspace-secret")
			t.Setenv("CUAN_GOOGLE_WORKSPACE_REDIRECT_URL", "https://cuan.example"+googleWorkspaceCallbackPath)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/"+tt.slug+"/oauth", strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			s.Router().ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("start %s sign-in: %d %s", tt.name, w.Code, w.Body.String())
			}
			var response map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			authorize, err := url.Parse(response["authorize_url"])
			if err != nil {
				t.Fatal(err)
			}
			q := authorize.Query()
			if authorize.Host != "accounts.google.com" || q.Get("client_id") != "workspace-client" || q.Get("redirect_uri") != "https://cuan.example"+googleWorkspaceCallbackPath || q.Get("access_type") != "offline" || !hasAllOAuthScopes(q.Get("scope"), tt.scope) || strings.Contains(response["authorize_url"], "workspace-secret") {
				t.Fatalf("unexpected %s OAuth request: %s", tt.name, response["authorize_url"])
			}
			if tt.name == "people" {
				for _, scope := range strings.Fields(q.Get("scope")) {
					if scope != "openid" && scope != "email" && scope != "https://www.googleapis.com/auth/userinfo.profile" && !strings.HasSuffix(scope, ".readonly") {
						t.Fatalf("Google Contacts must request read-only scopes, got %s", q.Get("scope"))
					}
				}
			}
			if got := googleWorkspaceServices[tt.appID].URL; got != tt.endpoint {
				t.Fatalf("%s must use its official MCP endpoint, got %s", tt.name, got)
			}
			cookies := w.Result().Cookies()
			if len(cookies) != 1 || cookies[0].Name != "cuan_"+tt.appID+"_oauth" || cookies[0].Path != googleWorkspaceCallbackPath || !cookies[0].HttpOnly || !cookies[0].Secure {
				t.Fatalf("%s browser binding cookie is not private: %+v", tt.name, cookies)
			}
		})
	}
}

func TestGoogleSheetsOAuthReportsMissingApplicationSetup(t *testing.T) {
	s, token := setupTestChatServer(t)
	t.Setenv("CUAN_GOOGLE_SHEETS_CLIENT_ID", "")
	t.Setenv("CUAN_GOOGLE_SHEETS_CLIENT_SECRET", "")
	t.Setenv("CUAN_GOOGLE_SHEETS_REDIRECT_URL", "")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apps/google-sheets/oauth", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "not configured") {
		t.Fatalf("missing provider setup should be explicit: %d %s", w.Code, w.Body.String())
	}
}
