package diagnostics

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateGitHubIssueMCPUsesSavedConnection(t *testing.T) {
	var calls int
	var received map[string]string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/integrations/github/issues" || r.Header.Get("Authorization") != "Bearer owner_fixture" {
			t.Error("wrong issue request")
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &received)
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"issue":{"number":9,"html_url":"https://github.com/kakilangit/shokirei/issues/9"},"issue_scope":"granted"}`))
	}))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_github_issue","arguments":{"owner":"kakilangit","repo":"shokirei","title":"Thanks for the app","body":"Two notes"}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if calls != 1 {
		t.Fatalf("unexpected request count %d", calls)
	}
	if received["owner"] != "kakilangit" || received["repo"] != "shokirei" || received["title"] != "Thanks for the app" || received["body"] != "Two notes" {
		t.Fatalf("wrong forwarded arguments %+v", received)
	}
	if !strings.Contains(out.String(), "issues/9") || strings.Contains(out.String()+errs.String(), "owner_fixture") {
		t.Fatal("issue result missing or owner token leaked")
	}
}

func TestCreateGitHubIssueMCPPermissionError(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":"the saved GitHub connection cannot create issues on this repository; reconnect GitHub with repo (or public_repo) scope"}`))
	}))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_github_issue","arguments":{"owner":"someone","repo":"project","title":"Hello"}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if !strings.Contains(out.String(), `"isError":true`) || !strings.Contains(out.String(), "cannot create issues") {
		t.Fatal("permission failure did not surface a clear message")
	}
}

func TestCreateGitHubIssueMCPRequiresTarget(t *testing.T) {
	var calls int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_github_issue","arguments":{"owner":"owner","repo":"repo"}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if calls != 0 || !strings.Contains(out.String(), `"isError":true`) {
		t.Fatal("missing title should be rejected before any request")
	}
}

func TestCreateGitHubIssueRejectedForBoundTaskSession(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/tmp/not-read-by-this-test")
	var calls int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	if _, err := globalCuanClient.CreateGitHubIssue(t.Context(), "owner", "repo", "title", ""); err == nil {
		t.Fatal("bound task session created an issue as Owner")
	}
	if calls != 0 {
		t.Fatal("bound task session reached the owner API")
	}
}

func TestCreateGitHubRepositoryMCPUsesSavedConnection(t *testing.T) {
	var payload map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/integrations/github/repositories" || r.Header.Get("Authorization") != "Bearer owner_fixture" {
			t.Errorf("wrong repository request: %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"repository":{"full_name":"buchin/hypeshift","html_url":"https://github.com/buchin/hypeshift","private":true}}`))
	}))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_github_repository","arguments":{"name":"hypeshift"}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if payload["name"] != "hypeshift" || payload["private"] != true {
		t.Fatalf("unexpected repository payload: %+v", payload)
	}
	if !strings.Contains(out.String(), "buchin/hypeshift") || strings.Contains(out.String()+errs.String(), "owner_fixture") {
		t.Fatal("repository result missing or owner token leaked")
	}
}

func TestCreateGitHubRepositoryRejectedForBoundTaskSession(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/tmp/not-read-by-this-test")
	var calls int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	if _, err := globalCuanClient.CreateGitHubRepository(t.Context(), "hypeshift", "", true, false); err == nil {
		t.Fatal("bound task session created a repository as Owner")
	}
	if calls != 0 {
		t.Fatal("bound task session reached the owner API")
	}
}

func TestCloseGitHubPullRequestMCPUsesSavedConnectionAndRejectsBoundSession(t *testing.T) {
	var payload map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/integrations/github/pulls/close" || r.Header.Get("Authorization") != "Bearer owner_fixture" {
			t.Errorf("wrong close PR request: %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"pull_request":{"number":84,"state":"closed","html_url":"https://github.com/buchin/cuan/pull/84"}}`))
	}))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"close_github_pull_request","arguments":{"owner":"buchin","repo":"cuan","number":84}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if payload["owner"] != "buchin" || payload["repo"] != "cuan" || payload["number"] != float64(84) {
		t.Fatalf("unexpected close PR payload: %+v", payload)
	}
	if !strings.Contains(out.String(), "closed") || !strings.Contains(out.String(), "https://github.com/buchin/cuan/pull/84") || strings.Contains(out.String()+errs.String(), "owner_fixture") {
		t.Fatalf("close PR result missing or owner token leaked: out=%s errs=%s", out.String(), errs.String())
	}

	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/tmp/not-read-by-this-test")
	if _, err := globalCuanClient.CloseGitHubPullRequest(t.Context(), "buchin", "cuan", 84); err == nil {
		t.Fatal("bound task session closed PR as Owner")
	}
}

func TestCloseGitHubIssueMCPAndCLIUsesSavedConnectionAndRejectsBoundSession(t *testing.T) {
	var payload map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/integrations/github/issues/close" || r.Header.Get("Authorization") != "Bearer owner_fixture" {
			t.Errorf("wrong close issue request: %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &payload)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"issue":{"number":51,"state":"closed","html_url":"https://github.com/buchin/cuan/issues/51"}}`))
	}))
	defer api.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: api.URL, AuthToken: "owner_fixture", HTTPClient: api.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"close_github_issue","arguments":{"owner":"buchin","repo":"cuan","number":51,"comment":"Implemented in v0.10.0-alpha."}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	if payload["owner"] != "buchin" || payload["repo"] != "cuan" || payload["number"] != float64(51) || payload["comment"] != "Implemented in v0.10.0-alpha." {
		t.Fatalf("unexpected close issue payload: %+v", payload)
	}
	if !strings.Contains(out.String(), "closed") || !strings.Contains(out.String(), "https://github.com/buchin/cuan/issues/51") || strings.Contains(out.String()+errs.String(), "owner_fixture") {
		t.Fatalf("close issue result missing or owner token leaked: out=%s errs=%s", out.String(), errs.String())
	}

	out.Reset()
	errs.Reset()
	payload = nil
	if code := runRepoGitHubCloseIssue([]string{"--repo", "buchin/cuan", "--number", "51", "--comment", "Done via CLI", "--json"}, &out, &errs); code != 0 {
		t.Fatalf("CLI close-issue failed (%d): out=%s err=%s", code, out.String(), errs.String())
	}
	if payload["comment"] != "Done via CLI" || !strings.Contains(out.String(), `"state": "closed"`) {
		t.Fatalf("unexpected CLI close-issue output: payload=%+v out=%s", payload, out.String())
	}

	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "/tmp/not-read-by-this-test")
	if _, err := globalCuanClient.CloseGitHubIssue(t.Context(), "buchin", "cuan", 51, ""); err == nil {
		t.Fatal("bound task session closed issue as Owner")
	}
	out.Reset()
	errs.Reset()
	if code := runRepoGitHubCloseIssue([]string{"--repo", "buchin/cuan", "--number", "51"}, &out, &errs); code == 0 {
		t.Fatal("bound task session succeeded CLI close-issue")
	}
}
