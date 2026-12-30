package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestListRepositoriesIncludesOrgsAndPaginates(t *testing.T) {
	unsetAmbientGitHubEnv(t)
	const secretToken = "ghp_super_secret_fixture_token_123"
	var gotAffiliation string
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken {
			t.Errorf("expected saved token header, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/user/repos" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		gotAffiliation = r.URL.Query().Get("affiliation")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("Link", fmt.Sprintf(`<%s/user/repos?per_page=100&page=2&sort=updated&affiliation=owner,collaborator,organization_member>; rel="next"`, "http://"+r.Host))
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"name": "cuan", "full_name": "buchin/cuan", "html_url": "https://github.com/buchin/cuan",
					"private": false, "visibility": "public", "description": "Personal assistant",
					"language": "Go", "default_branch": "dev", "updated_at": "2026-12-03T00:00:00Z",
					"owner": map[string]any{"login": "buchin", "type": "User"},
				},
				{
					"name": "platform", "full_name": "acme-org/platform", "html_url": "https://github.com/acme-org/platform",
					"private": true, "visibility": "private", "description": "Core org platform",
					"language": "TypeScript", "default_branch": "main", "updated_at": "2026-12-02T00:00:00Z",
					"owner": map[string]any{"login": "acme-org", "type": "Organization"},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"name": "docs", "full_name": "acme-org/docs", "html_url": "https://github.com/acme-org/docs",
				"private": false, "description": strings.Repeat("d", 300),
				"language": "Markdown", "default_branch": "main", "updated_at": "2026-12-01T00:00:00Z",
				"fork": true, "owner": map[string]any{"login": "acme-org", "type": "Organization"},
			},
		})
	})

	res, err := client.ListRepositories(context.Background(), secretToken, ListRepositoriesOptions{Limit: 2, Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotAffiliation, "organization_member") || !strings.Contains(gotAffiliation, "collaborator") || !strings.Contains(gotAffiliation, "owner") {
		t.Fatalf("missing required affiliation params: %q", gotAffiliation)
	}
	if res.Count != 2 || res.TotalMatched != 3 || !res.HasMore || res.Page != 1 || res.Limit != 2 {
		t.Fatalf("unexpected pagination result: %+v", res)
	}
	if len(res.Organizations) != 1 || res.Organizations[0] != "acme-org" || res.OrgAccess.Status != "ok" {
		t.Fatalf("expected acme-org access ok, got orgs=%v access=%+v", res.Organizations, res.OrgAccess)
	}
	if res.Repositories[0].FullName != "buchin/cuan" || res.Repositories[0].Visibility != "public" || res.Repositories[0].Language != "Go" {
		t.Fatalf("unexpected first repo: %+v", res.Repositories[0])
	}
	if res.Repositories[1].FullName != "acme-org/platform" || !res.Repositories[1].Private || res.Repositories[1].Visibility != "private" {
		t.Fatalf("unexpected second repo: %+v", res.Repositories[1])
	}

	page2, err := client.ListRepositories(context.Background(), secretToken, ListRepositoriesOptions{Limit: 2, Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page2.Count != 1 || page2.HasMore || page2.Repositories[0].FullName != "acme-org/docs" || !page2.Repositories[0].Fork {
		t.Fatalf("unexpected page 2: %+v", page2)
	}
	if len([]rune(page2.Repositories[0].Description)) > maxRepoDescRunes {
		t.Fatalf("description not truncated: %d runes", len([]rune(page2.Repositories[0].Description)))
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), secretToken) {
		t.Fatalf("token leaked in serialized result")
	}
}

func TestListRepositoriesFiltersByQueryAndOwner(t *testing.T) {
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"name": "api", "full_name": "acme-org/api", "html_url": "https://github.com/acme-org/api", "description": "Billing service", "language": "Go", "owner": map[string]any{"login": "acme-org", "type": "Organization"}, "updated_at": "2026-12-03T00:00:00Z"},
			{"name": "web", "full_name": "acme-org/web", "html_url": "https://github.com/acme-org/web", "description": "Frontend app", "language": "TypeScript", "owner": map[string]any{"login": "acme-org", "type": "Organization"}, "updated_at": "2026-12-02T00:00:00Z"},
			{"name": "billing-cli", "full_name": "buchin/billing-cli", "html_url": "https://github.com/buchin/billing-cli", "description": "CLI tool", "language": "Go", "owner": map[string]any{"login": "buchin", "type": "User"}, "updated_at": "2026-12-01T00:00:00Z"},
		})
	})

	res, err := client.ListRepositories(context.Background(), "tok", ListRepositoriesOptions{Query: "billing", Owner: "ACME-ORG"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 1 || res.TotalMatched != 1 || res.Repositories[0].FullName != "acme-org/api" {
		t.Fatalf("filter mismatch: %+v", res)
	}
}

func TestListRepositoriesOwnerFallbackFollowsNextPage(t *testing.T) {
	unsetAmbientGitHubEnv(t)
	orgRepos := make([]map[string]any, 100)
	for i := range orgRepos {
		name := fmt.Sprintf("repo-%03d", i+1)
		orgRepos[i] = map[string]any{
			"name": name, "full_name": "acme/" + name,
			"html_url": "https://github.com/acme/" + name,
			"owner":    map[string]any{"login": "acme", "type": "Organization"},
		}
	}
	orgPageRequests := 0
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/repos":
			w.Header().Set("X-OAuth-Scopes", "repo, read:org")
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case "/orgs/acme/repos":
			orgPageRequests++
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/orgs/acme/repos?per_page=100&page=2&sort=updated>; rel="next"`, "http://"+r.Host))
				_ = json.NewEncoder(w).Encode(orgRepos)
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"name": "repo-101", "full_name": "acme/repo-101",
				"html_url": "https://github.com/acme/repo-101",
				"owner":    map[string]any{"login": "acme", "type": "Organization"},
			}})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	res, err := client.ListRepositories(context.Background(), "saved-token", ListRepositoriesOptions{Owner: "acme", Limit: 100, Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	if orgPageRequests != 2 {
		t.Fatalf("expected fallback to fetch both pages, got %d requests", orgPageRequests)
	}
	if res.TotalMatched != 101 || res.Count != 1 || len(res.Repositories) != 1 || res.Repositories[0].FullName != "acme/repo-101" {
		t.Fatalf("expected second page to contain repo 101 of 101, got %+v", res)
	}
}

func TestListRepositoriesOrgAccessErrorsAndEmptyDistinction(t *testing.T) {
	const secretToken = "ghp_leak_guard_456"
	cases := []struct {
		name       string
		orgStatus  int
		orgHeaders map[string]string
		orgBody    string
		wantStatus string
		wantCode   int
	}{
		{"empty org accessible", 200, nil, `[]`, "ok", 0},
		{"org oauth not authorized", 403, nil, `{"message":"Resource protected by organization SAML enforcement. Token ` + secretToken + `"}`, "org_not_authorized", 403},
		{"org generic forbidden", 403, nil, `{"message":"Must have push access"}`, "forbidden", 403},
		{"org not found", 404, nil, `{"message":"Not Found"}`, "not_found", 404},
		{"org rate limited 403", 403, map[string]string{"X-RateLimit-Remaining": "0"}, `{"message":"API rate limit exceeded"}`, "rate_limited", 403},
		{"org rate limited 429", 429, nil, `{"message":"You have exceeded a secondary rate limit"}`, "rate_limited", 429},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/user/repos" {
					w.Header().Set("X-OAuth-Scopes", "repo, read:org")
					w.Write([]byte(`[]`))
					return
				}
				if r.URL.Path == "/orgs/hidden-org/repos" {
					for k, v := range tc.orgHeaders {
						w.Header().Set(k, v)
					}
					w.WriteHeader(tc.orgStatus)
					w.Write([]byte(tc.orgBody))
					return
				}
				t.Errorf("unexpected path: %s", r.URL.Path)
			})
			res, err := client.ListRepositories(context.Background(), secretToken, ListRepositoriesOptions{Owner: "hidden-org"})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.OrgAccess.Status != tc.wantStatus || res.OrgAccess.HTTPStatus != tc.wantCode {
				t.Fatalf("got org_access=%+v, want status=%s code=%d", res.OrgAccess, tc.wantStatus, tc.wantCode)
			}
			raw, _ := json.Marshal(res)
			if strings.Contains(string(raw), secretToken) {
				t.Fatalf("token leaked in org_access: %s", string(raw))
			}
		})
	}
}

func TestListRepositoriesOrgProbeWithoutFilter(t *testing.T) {
	t.Run("orgs visible but no org repos", func(t *testing.T) {
		client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/user/repos" {
				w.Header().Set("X-OAuth-Scopes", "repo, read:org")
				w.Write([]byte(`[{"name":"me","full_name":"buchin/me","html_url":"https://github.com/buchin/me","owner":{"login":"buchin","type":"User"},"updated_at":"2026-12-01T00:00:00Z"}]`))
				return
			}
			w.Write([]byte(`[{"login":"secret-org"}]`))
		})
		res, err := client.ListRepositories(context.Background(), "tok", ListRepositoriesOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.OrgAccess.Status != "org_not_authorized" || len(res.OrgAccess.AccessibleOrgs) != 1 || res.OrgAccess.AccessibleOrgs[0] != "secret-org" {
			t.Fatalf("unexpected org_access: %+v", res.OrgAccess)
		}
	})

	t.Run("missing org scope", func(t *testing.T) {
		client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/user/repos" {
				w.Header().Set("X-OAuth-Scopes", "read:user")
				w.Write([]byte(`[]`))
				return
			}
			w.Write([]byte(`[]`))
		})
		res, err := client.ListRepositories(context.Background(), "tok", ListRepositoriesOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if res.OrgAccess.Status != "limited_scope" || res.OrgAccess.OrgScopePresent == nil || *res.OrgAccess.OrgScopePresent {
			t.Fatalf("expected limited_scope, got %+v", res.OrgAccess)
		}
	})

	t.Run("user repos rate limit surfaces sanitized error", func(t *testing.T) {
		const secretToken = "ghp_rate_limit_secret_789"
		client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"API rate limit exceeded for ` + secretToken + `"}`))
		})
		_, err := client.ListRepositories(context.Background(), secretToken, ListRepositoriesOptions{})
		var apiErr *GitHubAPIError
		if !errors.As(err, &apiErr) || !apiErr.RateLimited || apiErr.StatusCode != 403 {
			t.Fatalf("expected rate-limited GitHubAPIError, got %v", err)
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("token leaked in error: %v", err)
		}
	})
}

func TestListRepositoriesRequiresTokenAndValidOwner(t *testing.T) {
	unsetAmbientGitHubEnv(t)
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not call GitHub")
	})
	if _, err := client.ListRepositories(context.Background(), "", ListRepositoriesOptions{}); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied, got %v", err)
	}
	if _, err := client.ListRepositories(context.Background(), "tok", ListRepositoriesOptions{Owner: "../bad"}); !errors.Is(err, ErrRepoInvalid) {
		t.Fatalf("expected ErrRepoInvalid, got %v", err)
	}
}
