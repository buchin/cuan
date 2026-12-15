package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/git"
)

func setupGitHubIssueServer(t *testing.T, api http.Handler) (*Server, string) {
	t.Helper()
	previous := githubAPIBase
	githubAPIBase = apiBase(t, api)
	t.Cleanup(func() { githubAPIBase = previous })
	return setupTestChatServer(t)
}

// apiBase starts a fixture GitHub API and returns its URL.
func apiBase(t *testing.T, handler http.Handler) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func saveOwnerConnection(t *testing.T, s *Server, token string, scopes []string) {
	t.Helper()
	owner, err := s.authSvc.OwnerID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	path, err := githubConnectionPath(owner)
	if err != nil {
		t.Fatal(err)
	}
	githubConnectionMu.Lock()
	defer githubConnectionMu.Unlock()
	if err := git.SaveConnectionWithScopes(path, s.cfg.AuthSecret, token, git.Account{Login: "owner"}, scopes); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubIssueEndpointCreatesIssueWithSavedConnection(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"number":7,"html_url":"https://github.com/kakilangit/shokirei/issues/7","title":"Thanks","state":"open"}`))
	})
	s, token := setupGitHubIssueServer(t, api)
	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/issues",
		strings.NewReader(`{"owner":"kakilangit","repo":"shokirei","title":"Thanks","body":"Great app"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/repos/kakilangit/shokirei/issues" || gotAuth != "Bearer saved-token" {
		t.Fatalf("wrong upstream request %s %s", gotPath, gotAuth)
	}
	if gotBody["title"] != "Thanks" || gotBody["body"] != "Great app" {
		t.Fatalf("wrong payload %+v", gotBody)
	}
	if !strings.Contains(rec.Body.String(), `"number":7`) || !strings.Contains(rec.Body.String(), `"issue_scope":"granted"`) {
		t.Fatalf("response missing issue or scope: %s", rec.Body.String())
	}
}

func TestGitHubIssueEndpointPermissionDenied(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	s, token := setupGitHubIssueServer(t, api)
	saveOwnerConnection(t, s, "saved-token", nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/issues",
		strings.NewReader(`{"owner":"someone","repo":"project","title":"Hello"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "cannot create issues") {
		t.Fatalf("permission message unclear: %s", rec.Body.String())
	}
}

func TestGitHubIssueEndpointGuards(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	s, token := setupGitHubIssueServer(t, api)

	// Unauthenticated.
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/issues", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated issue create returned %d", rec.Code)
	}

	// Missing connection.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/issues", strings.NewReader(`{"owner":"o","repo":"r","title":"t"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("missing connection returned %d: %s", rec.Code, rec.Body.String())
	}

	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	// Unknown field rejected.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/issues", strings.NewReader(`{"owner":"o","repo":"r","title":"t","token":"leak"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field accepted: %d", rec.Code)
	}

	// Missing title rejected.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/issues", strings.NewReader(`{"owner":"o","repo":"r"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing title accepted: %d", rec.Code)
	}
}

func TestGitHubConnectionReportsIssueScope(t *testing.T) {
	previous := githubOAuthAPIBase
	githubOAuthAPIBase = apiBase(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo")
		w.Write([]byte(`{"login":"owner","name":"Owner"}`))
	}))
	t.Cleanup(func() { githubOAuthAPIBase = previous })
	s, token := setupTestChatServer(t)

	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"issue_scope":"granted"`) || strings.Contains(rec.Body.String(), "saved-token") {
		t.Fatalf("connection status missing issue scope or leaked token: %d %s", rec.Code, rec.Body.String())
	}
}

func TestGitHubPullRequestCloseEndpoint(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	var gotBody map[string]string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"number":84,"html_url":"https://github.com/buchin/cuan/pull/84","title":"Stale task","state":"closed","head":{"ref":"task/msg_c2f1b95a"},"base":{"ref":"dev"}}`))
	})
	s, token := setupGitHubIssueServer(t, api)
	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/github/pulls/close",
		strings.NewReader(`{"owner":"buchin","repo":"cuan","number":84}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 closing PR, got %d: %s", rec.Code, rec.Body.String())
	}
	if gotMethod != http.MethodPatch || gotPath != "/repos/buchin/cuan/pulls/84" || gotAuth != "Bearer saved-token" || gotBody["state"] != "closed" {
		t.Fatalf("unexpected upstream call: %s %s auth=%s body=%+v", gotMethod, gotPath, gotAuth, gotBody)
	}
	if !strings.Contains(rec.Body.String(), `"state":"closed"`) || strings.Contains(rec.Body.String(), "saved-token") {
		t.Fatalf("unexpected response or token leak: %s", rec.Body.String())
	}
}
