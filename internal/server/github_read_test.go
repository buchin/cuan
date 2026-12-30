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

func TestGitHubRepositoriesSearchEndpoint(t *testing.T) {
	const savedToken = "saved-secret-token-xyz"
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+savedToken {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path == "/user/repos" {
			w.Header().Set("X-OAuth-Scopes", "repo, read:org")
			w.Write([]byte(`[
				{"name":"cuan","full_name":"buchin/cuan","html_url":"https://github.com/buchin/cuan","private":false,"visibility":"public","description":"Assistant","language":"Go","owner":{"login":"buchin","type":"User"},"updated_at":"2026-12-03T00:00:00Z"},
				{"name":"billing","full_name":"acme/billing","html_url":"https://github.com/acme/billing","private":true,"visibility":"private","description":"Org billing","language":"Go","owner":{"login":"acme","type":"Organization"},"updated_at":"2026-12-02T00:00:00Z"}
			]`))
			return
		}
		w.Write([]byte(`[]`))
	})
	s, token := setupGitHubIssueServer(t, api)

	// Missing connection returns 409.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/repositories/search", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 without connection, got %d: %s", rec.Code, rec.Body.String())
	}

	saveOwnerConnection(t, s, savedToken, []string{"repo", "read:org"})

	// Conflicting org and owner returns 400.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/repositories/search?org=acme&owner=other", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for conflicting org/owner, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid org + query filter.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/integrations/github/repositories/search?org=acme&q=billing&limit=10&page=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	s.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"full_name":"acme/billing"`) || strings.Contains(body, `"buchin/cuan"`) || !strings.Contains(body, `"org_access"`) {
		t.Fatalf("unexpected response: %s", body)
	}
	if strings.Contains(body, savedToken) {
		t.Fatalf("token leaked in response body")
	}
}
