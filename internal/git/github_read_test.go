package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The saved-connection tests must prove no ambient GitHub credential leaks in:
// unset both env names the runner must never inherit, then assert the fixture
// only ever sees the explicit saved-token argument.
func unsetAmbientGitHubEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		value, present := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
		t.Cleanup(func() {
			if present {
				_ = os.Setenv(key, value)
			}
		})
		if _, still := os.LookupEnv(key); still {
			t.Fatalf("%s must be unset for saved-connection proof", key)
		}
	}
}

func listClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := NewClient()
	client.SetAPIBaseURL(server.URL)
	return client
}

func TestListOpenPullRequestsPaginatesBeyondOnePage(t *testing.T) {
	unsetAmbientGitHubEnv(t)
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer saved-connection-token" {
			t.Errorf("expected saved connection token, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("state") != "open" {
			t.Errorf("unexpected list query: %s", r.URL.RawQuery)
		}
		page := r.URL.Query().Get("page")
		w.Header().Set("Content-Type", "application/json")
		if page == "1" {
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/pulls?state=open&per_page=100&page=2>; rel="next", <%s/repos/o/r/pulls?state=open&per_page=100&page=2>; rel="last"`, "http://"+r.Host, "http://"+r.Host))
			items := make([]map[string]any, 0, 100)
			for i := 1; i <= 100; i++ {
				items = append(items, map[string]any{
					"number": i, "title": fmt.Sprintf("PR %d", i),
					"labels": []map[string]any{{"name": "bug"}},
					"head":   map[string]any{"ref": fmt.Sprintf("fix/%d", i)},
					"base":   map[string]any{"ref": "dev"},
					"user":   map[string]any{"login": "buchin"},
				})
			}
			_ = json.NewEncoder(w).Encode(items)
			return
		}
		w.Write([]byte(`[{"number":101,"title":"PR 101","labels":[{"name":"docs"}],"head":{"ref":"docs/x"},"base":{"ref":"dev"},"draft":true,"mergeable":true,"user":{"login":"someone"},"updated_at":"2026-12-01T00:00:00Z"}]`))
	})

	prs, err := client.ListOpenPullRequests(context.Background(), "o", "r", "saved-connection-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 101 {
		t.Fatalf("expected 101 paginated PRs, got %d", len(prs))
	}
	last := prs[100]
	if last.Number != 101 || !last.Draft || last.Mergeable == nil || !*last.Mergeable || last.HeadRef != "docs/x" || last.BaseRef != "dev" || last.Author != "someone" {
		t.Fatalf("unexpected last PR: %+v", last)
	}
	if len(prs[0].Labels) != 1 || prs[0].Labels[0] != "bug" {
		t.Fatalf("labels not flattened: %+v", prs[0].Labels)
	}
}

func TestListOpenIssuesExcludesPullRequests(t *testing.T) {
	unsetAmbientGitHubEnv(t)
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
			{"number":1,"title":"Real issue","labels":[{"name":"help wanted"}],"user":{"login":"a"},"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z","comments":3},
			{"number":2,"title":"A PR in the issues stream","labels":[],"user":{"login":"b"},"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z","comments":0,"pull_request":{"url":"https://api.github.com/repos/o/r/pulls/2"}}
		]`))
	})

	issues, err := client.ListOpenIssues(context.Background(), "o", "r", "saved-connection-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].Number != 1 || issues[0].Comments != 3 || issues[0].Labels[0] != "help wanted" {
		t.Fatalf("PR leaked into issues or fields lost: %+v", issues)
	}
}

func TestListOpenEmptyRepositoryReturnsEmptyNotError(t *testing.T) {
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	})
	prs, err := client.ListOpenPullRequests(context.Background(), "o", "r", "token")
	if err != nil || prs == nil || len(prs) != 0 {
		t.Fatalf("empty repo must be an explicit empty list, got %v %v", prs, err)
	}
	issues, err := client.ListOpenIssues(context.Background(), "o", "r", "token")
	if err != nil || issues == nil || len(issues) != 0 {
		t.Fatalf("empty repo must be an explicit empty list, got %v %v", issues, err)
	}
}

func TestListOpenPullRequestsSurfacesGitHubErrorsVerbatim(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		headers     map[string]string
		wantStatus  int
		wantMessage string
		wantRate    bool
	}{
		{"unauthorized", 401, `{"message":"Bad credentials"}`, nil, 401, "Bad credentials", false},
		{"forbidden scope", 403, `{"message":"Resource not accessible by integration"}`, nil, 403, "Resource not accessible by integration", false},
		{"rate limited", 403, `{"message":"API rate limit exceeded for user ID 1."}`, map[string]string{"X-RateLimit-Remaining": "0"}, 403, "API rate limit exceeded for user ID 1.", true},
		{"too many requests", 429, `{"message":"You have exceeded a secondary rate limit"}`, nil, 429, "You have exceeded a secondary rate limit", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			})
			prs, err := client.ListOpenPullRequests(context.Background(), "o", "r", "token")
			if prs != nil {
				t.Fatalf("error path must not return a list, got %v", prs)
			}
			var apiErr *GitHubAPIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected GitHubAPIError, got %T %v", err, err)
			}
			if apiErr.StatusCode != tc.wantStatus || apiErr.Message != tc.wantMessage || apiErr.RateLimited != tc.wantRate {
				t.Fatalf("unexpected typed error: %+v", apiErr)
			}
			if !strings.Contains(err.Error(), tc.wantMessage) {
				t.Fatalf("GitHub message lost in error: %v", err)
			}
		})
	}
}

func TestListOpenRequiresSavedToken(t *testing.T) {
	client := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not call GitHub without a saved token")
	})
	if _, err := client.ListOpenPullRequests(context.Background(), "o", "r", ""); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected explicit access error without token, got %v", err)
	}
	if _, err := client.ListOpenIssues(context.Background(), "o", "r", "  "); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected explicit access error without token, got %v", err)
	}
}
