package git

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateIssueSuccess(t *testing.T) {
	var received map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/kakilangit/shokirei/issues" {
			t.Errorf("wrong request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing saved connection token")
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &received)
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"number":42,"html_url":"https://github.com/kakilangit/shokirei/issues/42","title":"Thanks","state":"open"}`))
	}))
	defer server.Close()

	client := NewClient()
	client.SetAPIBaseURL(server.URL)
	issue, err := client.CreateIssue(context.Background(), IssueRequest{
		Owner: "kakilangit", Repo: "shokirei", Title: "Thanks", Body: "Nice app", Token: "fixture-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if issue.Number != 42 || issue.HTMLURL == "" || issue.State != "open" {
		t.Fatalf("unexpected issue: %+v", issue)
	}
	if received["title"] != "Thanks" || received["body"] != "Nice app" {
		t.Fatalf("wrong payload: %+v", received)
	}
}

func TestCreateIssuePermissionDeniedIsClear(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
	}))
	defer server.Close()
	client := NewClient()
	client.SetAPIBaseURL(server.URL)
	_, err := client.CreateIssue(context.Background(), IssueRequest{Owner: "o", Repo: "r", Title: "t", Token: "fixture-token"})
	if !errors.Is(err, ErrIssuePermission) {
		t.Fatalf("expected permission error, got %v", err)
	}
	if !strings.Contains(err.Error(), "reconnect GitHub") {
		t.Fatalf("permission message is not actionable: %v", err)
	}
}

func TestCreateIssueFailures(t *testing.T) {
	cases := []struct {
		status int
		want   error
		check  string
	}{
		{http.StatusNotFound, nil, "not found"},
		{http.StatusGone, ErrIssuesDisabled, ""},
		{http.StatusUnauthorized, nil, "rejected"},
	}
	for _, tc := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		client := NewClient()
		client.SetAPIBaseURL(server.URL)
		_, err := client.CreateIssue(context.Background(), IssueRequest{Owner: "o", Repo: "r", Title: "t", Token: "token"})
		if err == nil {
			t.Errorf("status %d accepted", tc.status)
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("status %d: want %v, got %v", tc.status, tc.want, err)
		}
		if tc.check != "" && !strings.Contains(err.Error(), tc.check) {
			t.Errorf("status %d: message %q lacks %q", tc.status, err.Error(), tc.check)
		}
		server.Close()
	}
}

func TestCreateIssueValidation(t *testing.T) {
	client := NewClient()
	client.SetAPIBaseURL("http://127.0.0.1:0")
	for _, req := range []IssueRequest{
		{Owner: "", Repo: "repo", Title: "title", Token: "t"},
		{Owner: "owner", Repo: "", Title: "title", Token: "t"},
		{Owner: "owner", Repo: "repo", Title: "   ", Token: "t"},
		{Owner: "..", Repo: "repo", Title: "title", Token: "t"},
		{Owner: "owner/repo", Repo: "repo", Title: "title", Token: "t"},
	} {
		if _, err := client.CreateIssue(context.Background(), req); !errors.Is(err, ErrIssueInvalid) {
			t.Fatalf("invalid request accepted: %+v -> %v", req, err)
		}
	}
	if _, err := client.CreateIssue(context.Background(), IssueRequest{Owner: "o", Repo: "r", Title: "t", Token: ""}); !errors.Is(err, ErrAccessDenied) {
		t.Fatal("empty token accepted")
	}
	// Credentials must not follow a redirect to a different endpoint.
	reached := false
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, 307) }))
	defer source.Close()
	redirecting := NewClient()
	redirecting.SetAPIBaseURL(source.URL)
	if _, err := redirecting.CreateIssue(context.Background(), IssueRequest{Owner: "o", Repo: "r", Title: "t", Token: "token"}); err == nil || reached {
		t.Fatal("issue request followed redirect")
	}
}

func TestTokenScopesAndIssueStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		w.Write([]byte(`{"login":"owner"}`))
	}))
	defer server.Close()
	client := NewClient()
	client.SetAPIBaseURL(server.URL)
	scopes, err := client.TokenScopes(context.Background(), "fixture")
	if err != nil || len(scopes) != 2 || scopes[0] != "repo" {
		t.Fatalf("scopes: %v %v", scopes, err)
	}
	if IssueScopeStatus(scopes) != "granted" {
		t.Fatal("repo scope not recognized as issue-ready")
	}
	if IssueScopeStatus([]string{"read:user"}) != "missing" {
		t.Fatal("insufficient scope reported granted")
	}
	if IssueScopeStatus(nil) != "unknown" {
		t.Fatal("fine-grained token should be unknown, not missing")
	}
	if IssueScopeStatus([]string{"public_repo"}) != "granted" {
		t.Fatal("public_repo not recognized")
	}
}

func TestConnectionScopesRoundTrip(t *testing.T) {
	path := t.TempDir() + "/github/owner.json"
	if err := SaveConnectionWithScopes(path, "fixture-secret", "fixture-token", Account{Login: "owner"}, []string{"repo"}); err != nil {
		t.Fatal(err)
	}
	_, _, scopes, err := LoadConnectionWithScopes(path, "fixture-secret")
	if err != nil || len(scopes) != 1 || scopes[0] != "repo" {
		t.Fatalf("scopes not persisted: %v %v", scopes, err)
	}
	if _, _, err := LoadConnection(path, "fixture-secret"); err != nil {
		t.Fatal("legacy load broke:", err)
	}
}
