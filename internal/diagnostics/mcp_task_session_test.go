package diagnostics

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/taskcli"
)

func TestTaskSessionMCPUsesOnlyBoundCapability(t *testing.T) {
	for _, format := range []string{"file", "inline"} {
		t.Run(format, func(t *testing.T) {
			t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
			t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
			requests := 0
			reject := false
			var payload map[string]any
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Header.Get("Authorization") != "Bearer bound-capability" || !strings.HasPrefix(r.URL.Path, "/task/bound") {
					t.Error("escaped task identity")
				}
				if r.Method == http.MethodPost && r.URL.Path == "/task/bound" {
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if reject {
					w.WriteHeader(http.StatusConflict)
					w.Write([]byte(`{"error":"attempt ended"}`))
					return
				}
				if r.Method == http.MethodGet {
					w.Write([]byte(`{"id":"bound","latest_attempt":{"id":"attempt"},"dod_checklist":[{"id":"criterion","text":"Original criterion","completed":true,"evidence":"Old claim"}]}`))
					return
				}
				w.Write([]byte(`{"task_id":"bound","accepted_report":true}`))
			}))
			defer api.Close()
			raw, _ := json.Marshal(taskcli.Capability{API: api.URL + "/task/bound", Token: "bound-capability", TaskID: "bound", AttemptID: "attempt"})
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			if format == "inline" {
				t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(raw))
			} else {
				file := filepath.Join(t.TempDir(), "cap.json")
				if err := os.WriteFile(file, raw, 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("CUAN_TASK_CAPABILITY_FILE", file)
			}
			var toolsOut, toolsErr bytes.Buffer
			RunMCP(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &toolsOut, &toolsErr)
			for _, name := range []string{"resource_search", "resource_read", "resource_invoke"} {
				if !strings.Contains(toolsOut.String(), `"name":"`+name+`"`) {
					t.Fatalf("bound task MCP omitted stable broker tool %q: %s", name, toolsOut.String())
				}
			}
			ownerRequests := 0
			owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ownerRequests++ }))
			defer owner.Close()
			old := globalCuanClient
			globalCuanClient = &CuanClient{BaseURL: owner.URL, AuthToken: "ambient-owner", HTTPClient: owner.Client()}
			t.Cleanup(func() { globalCuanClient = old })
			if _, err := callTaskSessionTool("get_current_task", nil); err != nil {
				t.Fatal(err)
			}
			template, err := callTaskSessionTool("prepare_current_task_report", nil)
			if err != nil {
				t.Fatal(err)
			}
			items := template.(map[string]any)["dod_checklist"].([]any)
			item := items[0].(map[string]any)
			if item["id"] != "criterion" || item["completed"] != false || item["evidence"] != "" {
				t.Fatal("template inherited success", template)
			}
			report := map[string]any{"state": "review", "summary": "Actual result", "complete_note": "Observed checks", "deliverables": []string{"Threads: https://threads.com/p/1"}, "artifacts": []string{"output.md"}, "dod_checklist": []any{map[string]any{"id": "criterion", "text": "Original criterion", "completed": true, "evidence": "Observed output"}}}
			if _, err := callTaskSessionTool("report_current_task", report); err != nil {
				t.Fatal(err)
			}
			if payload["state"] != "review" || payload["summary"] != "Actual result" || payload["dod_checklist"] == nil || payload["artifacts"] == nil || payload["deliverables"] == nil {
				t.Fatalf("report lost evidence: %+v", payload)
			}
			if _, err := callTaskSessionTool("push_current_task", nil); err != nil {
				t.Fatal(err)
			}
			if requests != 5 || ownerRequests != 0 {
				t.Fatalf("wrong identity or duplicate calls: bound=%d owner=%d", requests, ownerRequests)
			}
			for _, args := range []map[string]any{{"task_id": "foreign"}, {"api": "https://foreign.invalid"}, {"token": "foreign"}, {"instructions": "replace scope"}, {"state": "accepted"}, {"dod_checklist": []any{map[string]any{"instructions": "replace"}}}} {
				if _, err := callTaskSessionTool("report_current_task", args); err == nil {
					t.Fatal("unsafe report accepted")
				}
			}
			if _, err := callTaskSessionTool("get_current_task", map[string]any{"task_id": "foreign"}); err == nil {
				t.Fatal("cross-task read accepted")
			}
			if _, err := callTaskSessionTool("prepare_current_task_report", map[string]any{"task_id": "foreign"}); err == nil {
				t.Fatal("template accepted cross-task identity")
			}
			if requests != 5 {
				t.Fatal("invalid arguments caused network effects")
			}
			reject = true
			if _, err := callTaskSessionTool("report_current_task", map[string]any{"progress": "late"}); err == nil || !strings.Contains(err.Error(), "409") {
				t.Fatalf("rejected report claimed success: %v", err)
			}
			files, err := os.ReadDir(tmp)
			if err != nil || len(files) != 0 {
				t.Fatal("private report files retained", err)
			}
			var out, errOut bytes.Buffer
			request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_current_task","arguments":{}}}` + "\n"
			RunMCP(strings.NewReader(request), &out, &errOut)
			if !strings.Contains(out.String(), `"isError":true`) || strings.Contains(out.String(), "bound-capability") {
				t.Fatal("MCP response lied or exposed credential")
			}
		})
	}
}
func TestTaskSessionMCPWithoutCapabilityNeverUsesOwner(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	for _, name := range []string{"get_current_task", "list_current_task_contact_credentials", "run_current_task_contact_ssh", "upload_current_task_contact_file", "prepare_current_task_report", "report_current_task", "push_current_task", "create_current_project_repository", "inspect_current_project_repository", "provision_current_project_remote_mcp"} {
		if _, err := callTaskSessionTool(name, map[string]any{"progress": "Checkpoint"}); err == nil {
			t.Fatal("unbound tool accepted")
		}
	}
	// Owner writes remain a different interface, not a fallback in these tools.
	if taskSessionOwnerWriteError() != nil {
		t.Fatal("unbound owner tools unexpectedly disabled")
	}
}

func TestTaskResourceBrokerToolsAreStableAndTaskBound(t *testing.T) {
	for _, tool := range taskResourceBrokerMCPTools {
		if tool.Name != "resource_search" && tool.Name != "resource_read" && tool.Name != "resource_invoke" {
			t.Fatalf("unexpected broker primitive %q", tool.Name)
		}
		if tool.InputSchema["type"] != "object" || tool.InputSchema["additionalProperties"] != false {
			t.Fatalf("broker tool %q does not have a closed input schema", tool.Name)
		}
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	var out, errOut bytes.Buffer
	RunMCP(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, &errOut)
	if strings.Contains(out.String(), `"name":"resource_search"`) {
		t.Fatal("task broker tool was exposed without a task capability")
	}
}

func TestTaskSessionRemoteMCPPreservesInputContinuation(t *testing.T) {
	var calls int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/task-agent/grant-1/mcp/remote-tools/call" {
			t.Errorf("unexpected task capability request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var payload struct {
			Name           string         `json:"name"`
			Arguments      map[string]any `json:"arguments"`
			RequestState   string         `json:"request_state"`
			InputResponses map[string]any `json:"input_responses"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Name != "send_message" || payload.Arguments["text"] != "hello" {
			t.Errorf("remote tool identity or arguments changed: %+v", payload)
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			if payload.RequestState != "" || len(payload.InputResponses) != 0 {
				t.Errorf("first call unexpectedly had continuation fields: %+v", payload)
			}
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"approval needed"}],"is_error":true,"result_type":"input_required","request_state":"opaque-provider-state","input_requests":{"confirm":{"type":"boolean"}}}`))
			return
		}
		if payload.RequestState != "opaque-provider-state" || payload.InputResponses["confirm"] != true {
			t.Errorf("retry lost provider continuation: %+v", payload)
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"sent"}],"is_error":false,"result_type":"complete"}`))
	}))
	defer api.Close()
	capJSON, _ := json.Marshal(taskcli.Capability{API: api.URL + "/api/v1/task-agent/grant-1", Token: "task-capability", TaskID: "task-1", AttemptID: "attempt-1"})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	var out, errOut bytes.Buffer
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_message","arguments":{"text":"hello"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"send_message","arguments":{"text":"hello"},"requestState":"opaque-provider-state","inputResponses":{"confirm":true}}}`,
	}
	if code := RunMCP(strings.NewReader(strings.Join(requests, "\n")+"\n"), &out, &errOut); code != 0 {
		t.Fatalf("RunMCP failed (%d): %s", code, errOut.String())
	}
	output := out.String()
	if calls != 2 || !strings.Contains(output, `"resultType":"input_required"`) || !strings.Contains(output, `"inputRequests"`) || !strings.Contains(output, `"requestState":"opaque-provider-state"`) || !strings.Contains(output, `"text":"sent"`) || !strings.Contains(output, `"resultType":"complete"`) {
		t.Fatalf("remote MCP continuation was not preserved through task session: calls=%d output=%s", calls, output)
	}
}

func TestBoundTaskSessionInspectsConnectorThroughCapability(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/task-agent/grant-1/mcp/remote-tools" ||
			r.Header.Get("Authorization") != "Bearer task-capability" || r.URL.RawQuery != "" {
			t.Errorf("unexpected connector inventory request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"tools":[{"name":"dojo__check_access","app_id":"dojo-http","app_name":"Dojo"}]}`))
	}))
	defer api.Close()
	capJSON, _ := json.Marshal(taskcli.Capability{API: api.URL + "/api/v1/task-agent/grant-1", Token: "task-capability", TaskID: "task-1", AttemptID: "attempt-1"})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	var out, errOut bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inspect_connector_tools","arguments":{"connector":"Dojo"}}}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "dojo__check_access") || strings.Contains(out.String(), "task-capability") {
		t.Fatalf("bound session did not return scoped tools: %s %s", out.String(), errOut.String())
	}
}

func TestBoundTaskSessionListsOnlyRequestedRemoteContext(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/task-agent/grant-1/mcp/remote-context" ||
			r.Header.Get("Authorization") != "Bearer task-capability" || r.URL.RawQuery != "kind=resourceTemplates" {
			t.Errorf("unexpected task MCP context request: %s %s", r.Method, r.URL.RequestURI())
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"resourceTemplates":[{"uriTemplate":"cuan-remote-mcp://6e6f746573/notes://{id}","name":"Notes"}]}`))
	}))
	defer api.Close()
	capJSON, _ := json.Marshal(taskcli.Capability{API: api.URL + "/api/v1/task-agent/grant-1", Token: "task-capability", TaskID: "task-1", AttemptID: "attempt-1"})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	var out, errOut bytes.Buffer
	request := `{"jsonrpc":"2.0","id":1,"method":"resources/templates/list"}` + "\n"
	if code := RunMCP(strings.NewReader(request), &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "notes://{id}") || strings.Contains(out.String(), "task-capability") {
		t.Fatalf("bound session did not return selected context: %s %s", out.String(), errOut.String())
	}
}

func TestCreateCurrentProjectRepositoryMCP(t *testing.T) {
	var calledPath string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledPath = r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"project_id":"proj_1","repo_url":"https://github.com/buchin/hypeshift","repository":{"full_name":"buchin/hypeshift","html_url":"https://github.com/buchin/hypeshift","private":true}}`))
	}))
	defer server.Close()

	capJSON, _ := json.Marshal(map[string]string{
		"api":        server.URL + "/api/v1/task-agent/grant-1",
		"token":      "bound-cap-secret",
		"task_id":    "task-1",
		"attempt_id": "att-1",
	})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	res, err := callTaskSessionTool("create_current_project_repository", map[string]any{"name": "hypeshift"})
	if err != nil {
		t.Fatal(err)
	}
	if calledPath != "POST /api/v1/task-agent/grant-1/github/repository" || body["name"] != "hypeshift" || body["private"] != true {
		t.Fatalf("unexpected create-repo call: %s body=%+v", calledPath, body)
	}
	out, _ := json.Marshal(res)
	if !strings.Contains(string(out), "https://github.com/buchin/hypeshift") || strings.Contains(string(out), "bound-cap-secret") {
		t.Fatalf("unexpected response or secret leak: %s", string(out))
	}

	// Verify MCP JSON-RPC dispatch routes create_current_project_repository and inspect_current_project_repository cleanly.
	calledPath = ""
	var stdout, stderr bytes.Buffer
	req := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"create_current_project_repository","arguments":{"name":"hypeshift"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"inspect_current_project_repository","arguments":{"name":"hypeshift"}}}` + "\n"
	if code := RunMCP(strings.NewReader(req), &stdout, &stderr); code != 0 {
		t.Fatalf("RunMCP failed (%d): stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "Unknown tool") || strings.Contains(stdout.String(), "bound-cap-secret") {
		t.Fatalf("bound repo MCP dispatch failed or leaked secret: out=%s", stdout.String())
	}
	if calledPath != "GET /api/v1/task-agent/grant-1/github/repository" {
		t.Fatalf("inspect_current_project_repository did not dispatch via RunMCP: lastPath=%s out=%s", calledPath, stdout.String())
	}
}

func TestCurrentTaskContactCredentialsMCP(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/task-agent/grant-1/contact-credentials" {
			_, _ = w.Write([]byte(`{"contact_id":"c1","items":[{"id":"cred-1","label":"VPS Dracin","host":"10.0.0.1","username":"root","has_secret":true}]}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/task-agent/grant-1/contact-credentials/cred-1/reveal" {
			_, _ = w.Write([]byte(`{"id":"cred-1","label":"VPS Dracin","host":"10.0.0.1","username":"root","secret":"RevealedSecret!1"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	capJSON, _ := json.Marshal(map[string]string{
		"api":        server.URL + "/api/v1/task-agent/grant-1",
		"token":      "bound-cap-secret",
		"task_id":    "task-1",
		"attempt_id": "att-1",
	})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	var stdout, stderr bytes.Buffer
	req := `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"list_current_task_contact_credentials","arguments":{}}}` + "\n"
	if code := RunMCP(strings.NewReader(req), &stdout, &stderr); code != 0 {
		t.Fatalf("RunMCP failed (%d): stderr=%s", code, stderr.String())
	}
	if len(seen) != 1 || seen[0] != "GET /api/v1/task-agent/grant-1/contact-credentials" {
		t.Fatalf("unexpected requests: %v", seen)
	}
	out := stdout.String()
	if !strings.Contains(out, "VPS Dracin") || strings.Contains(out, "RevealedSecret!1") || strings.Contains(out, "bound-cap-secret") {
		t.Fatalf("unexpected MCP output: %s", out)
	}
	// Ensure plaintext reveal tool is NOT exposed to the LLM MCP surface.
	stdout.Reset()
	reqList := `{"jsonrpc":"2.0","id":22,"method":"tools/list"}` + "\n"
	if code := RunMCP(strings.NewReader(reqList), &stdout, &stderr); code != 0 {
		t.Fatalf("tools/list failed (%d)", code)
	}
	if strings.Contains(stdout.String(), "reveal_current_task_contact_credential") {
		t.Fatal("plaintext reveal tool must not be exposed in MCP tools/list")
	}
	if !strings.Contains(stdout.String(), "run_current_task_contact_ssh") {
		t.Fatal("missing run_current_task_contact_ssh in MCP tools/list")
	}
	if !strings.Contains(stdout.String(), "upload_current_task_contact_file") {
		t.Fatal("missing upload_current_task_contact_file in MCP tools/list")
	}
}

func TestProvisionCurrentProjectRemoteMCP(t *testing.T) {
	const secretKey = "mcp-secret-token-never-echo"
	var calledPath string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calledPath = r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"connected","app_id":"custom-remote-1","project_id":"proj_1","name":"Remote MCP","base_url":"https://mcp.example.com/v1","transport":"http","tool_count":1,"tools":["ping"],"api_key_stored":true}`))
	}))
	defer server.Close()

	capJSON, _ := json.Marshal(map[string]string{
		"api":        server.URL + "/api/v1/task-agent/grant-1",
		"token":      "bound-cap-secret",
		"task_id":    "task-1",
		"attempt_id": "att-1",
	})
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	var stdout, stderr bytes.Buffer
	req := `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"provision_current_project_remote_mcp","arguments":{"name":"Remote MCP","base_url":"https://mcp.example.com/v1","transport":"http","api_key":"` + secretKey + `"}}}` + "\n"
	if code := RunMCP(strings.NewReader(req), &stdout, &stderr); code != 0 {
		t.Fatalf("RunMCP failed (%d): stderr=%s", code, stderr.String())
	}
	if calledPath != "POST /api/v1/task-agent/grant-1/apps/provision-remote" || gotBody["api_key"] != secretKey {
		t.Fatalf("unexpected provision call: %s body=%+v", calledPath, gotBody)
	}
	combined := stdout.String() + stderr.String()
	if strings.Contains(combined, secretKey) || strings.Contains(combined, "bound-cap-secret") {
		t.Fatalf("secret leaked in MCP output: %s", combined)
	}
	if !strings.Contains(stdout.String(), "api_key_stored") {
		t.Fatalf("expected non-secret metadata in MCP output: %s", stdout.String())
	}

	// Non-HTTPS URL must be rejected without calling server.
	calledPath = ""
	if _, err := callTaskSessionTool("provision_current_project_remote_mcp", map[string]any{
		"name":     "Plain HTTP",
		"base_url": "http://mcp.example.com/v1",
		"api_key":  secretKey,
	}); err == nil || strings.Contains(err.Error(), secretKey) {
		t.Fatalf("expected non-HTTPS rejection without secret leak, got err=%v", err)
	}
	if calledPath != "" {
		t.Fatalf("non-HTTPS MCP request must not reach server, got %s", calledPath)
	}
}

func TestLoadTaskSessionCapabilityAcceptsHTTPSAndRejectsUnsafeURLs(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	cases := []struct {
		name    string
		api     string
		wantErr bool
	}{
		{"loopback http", "http://127.0.0.1:8080/api/v1/task-agent/grant-1", false},
		{"localhost http", "http://localhost:8080/api/v1/task-agent/grant-1", false},
		{"production https task-agent", "https://app.cuan.work/api/v1/task-agent/grant-1", false},
		{"remote plain http rejected", "http://app.cuan.work/api/v1/task-agent/grant-1", true},
		{"https outside task-agent rejected", "https://app.cuan.work/api/v1/projects", true},
		{"query string rejected", "https://app.cuan.work/api/v1/task-agent/grant-1?x=1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(taskcli.Capability{API: tc.api, Token: "cap-token", TaskID: "t1", AttemptID: "a1"})
			t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(raw))
			_, err := loadTaskSessionCapability()
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %q, got nil", tc.api)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.api, err)
			}
		})
	}
}
