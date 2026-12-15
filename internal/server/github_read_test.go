package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubPullsEndpointListsWithSavedConnection(t *testing.T) {
	var gotPath, gotAuth string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Write([]byte(`[{"number":5,"title":"Fix queue","labels":[{"name":"bug"}],"head":{"ref":"fix/queue"},"base":{"ref":"dev"},"draft":true,"mergeable":false,"user":{"login":"buchin"},"updated_at":"2026-12-01T00:00:00Z"}]`))
	})
	s, token := setupGitHubIssueServer(t, api)
	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/pulls?owner=o&repo=r", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/repos/o/r/pulls" || gotAuth != "Bearer saved-token" {
		t.Fatalf("wrong upstream request %s %s", gotPath, gotAuth)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"number":5`) || !strings.Contains(body, `"draft":true`) || !strings.Contains(body, `"repository":"o/r"`) {
		t.Fatalf("response missing PR fields: %s", body)
	}
}

func TestGitHubOpenIssuesEndpointListsWithoutPRs(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
			{"number":1,"title":"Real issue","user":{"login":"a"},"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z","comments":2},
			{"number":2,"title":"PR dup","user":{"login":"b"},"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z","comments":0,"pull_request":{"url":"https://api.github.com/repos/o/r/pulls/2"}}
		]`))
	})
	s, token := setupGitHubIssueServer(t, api)
	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/open-issues?owner=o&repo=r", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"number":1`) || strings.Contains(body, `"number":2`) || !strings.Contains(body, `"count":1`) {
		t.Fatalf("issues endpoint must exclude PRs: %s", body)
	}
}

func TestGitHubReadEndpointsGuardsAndGitHubErrors(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"Bad credentials"}`))
	})
	s, token := setupGitHubIssueServer(t, api)

	// No saved connection: explicit 409, never an empty list.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/pulls?owner=o&repo=r", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("missing connection returned %d: %s", rec.Code, rec.Body.String())
	}

	saveOwnerConnection(t, s, "saved-token", []string{"repo"})

	// GitHub 401 surfaces with status and GitHub's own message.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/pulls?owner=o&repo=r", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "401") || !strings.Contains(rec.Body.String(), "Bad credentials") {
		t.Fatalf("GitHub error not surfaced verbatim: %d %s", rec.Code, rec.Body.String())
	}

	// Missing repository params are a client error.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/pulls", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing repo returned %d: %s", rec.Code, rec.Body.String())
	}
}
