package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/taskcli"
)

func unsetAmbientGitHubEnvForCLI(t *testing.T) {
	t.Helper()
	for _, key := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		value, present := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if present {
				_ = os.Setenv(key, value)
			}
		})
	}
}

func TestRepoPrsAndIssuesCLIUseOwnerConnectionWithoutAmbientToken(t *testing.T) {
	unsetAmbientGitHubEnvForCLI(t)
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cuan_owner_fixture" {
			t.Error("wrong owner API authorization")
		}
		switch r.URL.Path {
		case "/api/v1/integrations/github/pulls":
			if r.URL.Query().Get("owner") != "o" || r.URL.Query().Get("repo") != "r" {
				t.Errorf("missing owner/repo query: %s", r.URL.RawQuery)
			}
			w.Write([]byte(`{"repository":"o/r","pull_requests":[{"number":5,"title":"Fix queue","html_url":"https://github.com/o/r/pull/5","labels":["bug"],"head_ref":"fix/queue","base_ref":"dev","draft":true,"mergeable":false,"author":"buchin","updated_at":"2026-12-01T00:00:00Z"}],"count":1}`))
		case "/api/v1/integrations/github/open-issues":
			w.Write([]byte(`{"repository":"o/r","issues":[{"number":1,"title":"Real issue","html_url":"https://github.com/o/r/issues/1","labels":["help wanted"],"author":"a","created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z","comments":3}],"count":1}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "cuan_owner_fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	if code := RunRepoCLI([]string{"prs", "--repo", "o/r"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if !strings.Contains(out.String(), "#5 [bug] Fix queue (fix/queue → dev) draft · mergeable: no") {
		t.Fatalf("human PR summary missing state: %s", out.String())
	}

	out.Reset()
	errs.Reset()
	if code := RunRepoCLI([]string{"issues", "--repo", "o/r", "--json"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["repository"] != "o/r" || payload["count"] != float64(1) {
		t.Fatalf("stable JSON payload changed: %s", out.String())
	}
}

func TestRepoPrsBoundTaskSessionUsesCapabilityNotOwner(t *testing.T) {
	unsetAmbientGitHubEnvForCLI(t)
	ownerReads := 0
	owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ownerReads++
		w.Write([]byte(`{"repository":"WRONG","pull_requests":[],"count":0}`))
	}))
	defer owner.Close()
	taskReads := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taskReads++
		if r.Method != "GET" || r.URL.Path != "/task/bound/github/pulls" || r.Header.Get("Authorization") != "Bearer scoped-fixture" {
			t.Errorf("wrong capability request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Write([]byte(`{"repository":"o/r","pull_requests":[{"number":9,"title":"Bound PR","labels":[],"head_ref":"fix/b","base_ref":"dev","draft":false,"author":"buchin","updated_at":"2026-12-01T00:00:00Z"}],"count":1}`))
	}))
	defer api.Close()
	raw, _ := json.Marshal(taskcli.Capability{API: api.URL + "/task/bound", Token: "scoped-fixture", TaskID: "bound", AttemptID: "attempt"})
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(raw))
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: owner.URL, AuthToken: "ambient-owner", HTTPClient: owner.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	if code := RunRepoCLI([]string{"prs", "--repo", "o/r"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if !strings.Contains(out.String(), "#9 Bound PR") || !strings.Contains(out.String(), "mergeable: unknown") {
		t.Fatalf("capability PR summary wrong: %s", out.String())
	}
	if taskReads != 1 || ownerReads != 0 {
		t.Fatalf("owner fallback used in bound session (task=%d owner=%d)", taskReads, ownerReads)
	}
}

func TestRepoPrsSurfacesServerErrorInsteadOfEmptyList(t *testing.T) {
	unsetAmbientGitHubEnvForCLI(t)
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte(`{"error":"GitHub API rate limit reached (HTTP 403): API rate limit exceeded"}`))
	}))
	defer server.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "cuan_owner_fixture", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	if code := RunRepoCLI([]string{"prs", "--repo", "o/r"}, &out, &errs); code != 1 {
		t.Fatalf("expected failure exit, got %d (%s)", code, out.String())
	}
	if !strings.Contains(errs.String(), "rate limit") {
		t.Fatalf("GitHub error swallowed: %s", errs.String())
	}
}
