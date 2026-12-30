package diagnostics

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListGitHubRepositoriesMCPContract(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"repositories":[{"full_name":"acme/platform","owner":"acme","name":"platform","html_url":"https://github.com/acme/platform","private":true,"visibility":"private","language":"Go","updated_at":"2026-12-03T00:00:00Z"}],"count":1,"total_matched":1,"page":1,"limit":10,"has_more":false,"organizations":["acme"],"org_access":{"status":"ok","accessible_orgs":["acme"]}}`))
	}))
	defer srv.Close()
	previous := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: srv.URL, AuthToken: "owner_fixture", HTTPClient: srv.Client()}
	t.Cleanup(func() { globalCuanClient = previous })

	var out, errs bytes.Buffer
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_github_repositories","arguments":{"query":"plat","org":"acme","limit":10,"page":1}}}` + "\n"
	if code := RunMCP(strings.NewReader(req), &out, &errs); code != 0 {
		t.Fatalf("RunMCP exited %d: %s", code, errs.String())
	}
	if gotPath != "/api/v1/integrations/github/repositories/search" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if !strings.Contains(gotQuery, "q=plat") || !strings.Contains(gotQuery, "owner=acme") || !strings.Contains(gotQuery, "limit=10") || !strings.Contains(gotQuery, "page=1") {
		t.Fatalf("unexpected query: %s", gotQuery)
	}
	var resp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("invalid MCP response: %v (%s)", err, out.String())
	}
	if resp.Result.IsError || len(resp.Result.Content) == 0 || !strings.Contains(resp.Result.Content[0].Text, "acme/platform") {
		t.Fatalf("unexpected tool result: %+v", resp)
	}

	// Conflicting org and owner must fail.
	out.Reset()
	conflictReq := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_github_repositories","arguments":{"org":"acme","owner":"other"}}}` + "\n"
	if code := RunMCP(strings.NewReader(conflictReq), &out, &errs); code != 0 {
		t.Fatalf("RunMCP exited %d: %s", code, errs.String())
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || !resp.Result.IsError {
		t.Fatalf("expected error on conflicting org/owner, got %s", out.String())
	}

	// Bound task session must be rejected.
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "{}")
	out.Reset()
	if code := RunMCP(strings.NewReader(req), &out, &errs); code != 0 {
		t.Fatalf("RunMCP exited %d: %s", code, errs.String())
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || !resp.Result.IsError || !strings.Contains(resp.Result.Content[0].Text, "Owner session") {
		t.Fatalf("expected Owner-session restriction error, got %s", out.String())
	}
}
