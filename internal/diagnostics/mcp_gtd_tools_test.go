package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
)

func TestGTDToolsListedAndScoped(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	t.Setenv("CUAN_RECOVERY_MCP", "")

	old := globalCuanClient
	globalCuanClient = nil
	t.Cleanup(func() { globalCuanClient = old })

	listTools := func() map[string]bool {
		var out, errOut bytes.Buffer
		req := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
		RunMCP(strings.NewReader(req), &out, &errOut)
		var resp struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("decode tools/list: %v (%s)", err, out.String())
		}
		names := make(map[string]bool, len(resp.Result.Tools))
		for _, tool := range resp.Result.Tools {
			names[tool.Name] = true
		}
		return names
	}

	ownerTools := listTools()
	for _, def := range gtdMCPToolDefinitions {
		if !ownerTools[def.Name] {
			t.Errorf("expected tool %q in owner tools/list", def.Name)
		}
	}

	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "{}")
	boundTools := listTools()
	for _, def := range gtdMCPToolDefinitions {
		if isOwnerOnlyGTDTool(def.Name) && boundTools[def.Name] {
			t.Errorf("owner-only tool %q must not appear in bound task session tools/list", def.Name)
		}
		if !isOwnerOnlyGTDTool(def.Name) && !boundTools[def.Name] {
			t.Errorf("read tool %q should remain visible in bound task session tools/list", def.Name)
		}
	}
}

func TestGTDToolsExecutionContracts(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")

	var lastMethod, lastPath, lastQuery string
	var lastBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastQuery = r.URL.RawQuery
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/tasks/task_1":
			fmt.Fprint(w, `{"id":"task_1","title":"Updated"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/task_1/cancel":
			fmt.Fprint(w, `{"status":"cancelled"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/task_1/retry":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"att_2","status":"queued"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/task_1/steer":
			fmt.Fprint(w, `{"ok":true}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/tasks/task_1":
			fmt.Fprint(w, `{"message":"Task deleted","id":"task_1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/task_1/diff":
			fmt.Fprint(w, `{"ok":true,"has_diff":true,"stat":"1 file changed","status":"M a.go"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/task_1":
			fmt.Fprint(w, `{"id":"task_1","latest_attempt":{"id":"att_latest"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/task_1/attempts/att_latest/logs":
			fmt.Fprint(w, `{"logs":[{"id":10,"content":"hello"}],"total":1}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/contacts/c_1/memory":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"mem_1","kind":"fact","body":"Prefers WhatsApp"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/contacts/c_1/memory":
			fmt.Fprint(w, `{"items":[{"id":"mem_1","kind":"fact","body":"Prefers WhatsApp"}],"has_more":false}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/contacts/c_1/memory/mem_1":
			fmt.Fprint(w, `{"deleted":true}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/search":
			fmt.Fprint(w, `{"groups":[{"kind":"tasks","items":[{"id":"task_1","title":"Match"}]}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/chat/canned-responses":
			fmt.Fprint(w, `{"canned_responses":[{"id":"cr_1","title":"Greeting"}],"total":1}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/proj_1/branches":
			fmt.Fprint(w, `{"branches":["main","dev"],"default_branch":"main"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/proj_1/git-log":
			fmt.Fprint(w, `{"project_id":"proj_1","branch":"main","commits":[],"total":0}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/chat/conversations/room_1/requests/req_1/cancel":
			fmt.Fprint(w, `{"status":"cancelled"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/chat/conversations/room_1/requests/req_1/retry":
			fmt.Fprint(w, `{"status":"queued"}`)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/open-issues"):
			fmt.Fprint(w, `{"repository":"acme/app","issues":[{"number":12,"title":"Fix bug"}],"count":1}`)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pulls"):
			fmt.Fprint(w, `{"repository":"acme/app","pull_requests":[{"number":34,"title":"Add tool"}],"count":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":"unexpected route %s %s"}`, r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	old := globalCuanClient
	globalCuanClient = &CuanClient{BaseURL: server.URL, AuthToken: "tok", HTTPClient: server.Client()}
	t.Cleanup(func() { globalCuanClient = old })

	ctx := context.Background()

	if _, err := UpdateTask(ctx, "task_1", map[string]any{"title": "Updated", "priority": "high"}); err != nil {
		t.Fatalf("update_task: %v", err)
	}
	if lastMethod != http.MethodPut || lastPath != "/api/v1/tasks/task_1" || lastBody["title"] != "Updated" || lastBody["priority"] != "high" {
		t.Fatalf("unexpected update_task request: %s %s %v", lastMethod, lastPath, lastBody)
	}
	if _, err := CancelTask(ctx, "task_1"); err != nil {
		t.Fatalf("cancel_task: %v", err)
	}
	if _, err := RetryTask(ctx, "task_1", "agent_dev", "transient error"); err != nil {
		t.Fatalf("retry_task: %v", err)
	}
	if lastBody["agent_name"] != "agent_dev" || lastBody["reason"] != "transient error" {
		t.Fatalf("unexpected retry_task body: %v", lastBody)
	}
	if _, err := SteerTask(ctx, "task_1", "Focus on tests"); err != nil {
		t.Fatalf("steer_task: %v", err)
	}
	if lastBody["prompt"] != "Focus on tests" {
		t.Fatalf("unexpected steer_task body: %v", lastBody)
	}
	if _, err := DeleteTask(ctx, "task_1"); err != nil {
		t.Fatalf("delete_task: %v", err)
	}
	if _, err := GetTaskDiff(ctx, "task_1"); err != nil {
		t.Fatalf("get_task_diff: %v", err)
	}
	if _, err := GetTaskLogs(ctx, "task_1", "", 0, 50, true); err != nil {
		t.Fatalf("get_task_logs: %v", err)
	}
	if lastPath != "/api/v1/tasks/task_1/attempts/att_latest/logs" || !strings.Contains(lastQuery, "tail=true") || !strings.Contains(lastQuery, "limit=50") {
		t.Fatalf("unexpected get_task_logs request: %s?%s", lastPath, lastQuery)
	}
	if _, err := AddContactMemory(ctx, "c_1", "fact", "Prefers WhatsApp"); err != nil {
		t.Fatalf("add_contact_memory: %v", err)
	}
	reqID, _ := lastBody["request_id"].(string)
	if !db.IsValidUUID(reqID) || lastBody["kind"] != "fact" || lastBody["body"] != "Prefers WhatsApp" {
		t.Fatalf("unexpected add_contact_memory body: %v", lastBody)
	}
	if _, err := AddContactMemory(ctx, "c_1", "invalid", "x"); err == nil {
		t.Fatal("expected error for invalid contact memory kind")
	}
	if _, err := ListContactMemory(ctx, "c_1", "WhatsApp", 5); err != nil {
		t.Fatalf("list_contact_memory: %v", err)
	}
	if lastPath != "/api/v1/contacts/c_1/memory" || !strings.Contains(lastQuery, "q=WhatsApp") || !strings.Contains(lastQuery, "offset=5") {
		t.Fatalf("unexpected list_contact_memory request: %s?%s", lastPath, lastQuery)
	}
	if _, err := DeleteContactMemory(ctx, "c_1", "mem_1"); err != nil {
		t.Fatalf("delete_contact_memory: %v", err)
	}
	if lastMethod != http.MethodDelete || lastPath != "/api/v1/contacts/c_1/memory/mem_1" {
		t.Fatalf("unexpected delete_contact_memory request: %s %s", lastMethod, lastPath)
	}
	if _, err := SearchCuan(ctx, "login", 10); err != nil {
		t.Fatalf("search_cuan: %v", err)
	}
	if lastPath != "/api/v1/search" || !strings.Contains(lastQuery, "q=login") || !strings.Contains(lastQuery, "offset=10") {
		t.Fatalf("unexpected search_cuan request: %s?%s", lastPath, lastQuery)
	}
	if _, err := SearchCuan(ctx, "a", 0); err == nil {
		t.Fatal("expected error for 1-char search_cuan query")
	}
	if _, err := ListCannedResponses(ctx, "greet", "sales"); err != nil {
		t.Fatalf("list_canned_responses: %v", err)
	}
	if lastPath != "/api/v1/chat/canned-responses" || !strings.Contains(lastQuery, "q=greet") || !strings.Contains(lastQuery, "category=sales") {
		t.Fatalf("unexpected list_canned_responses request: %s?%s", lastPath, lastQuery)
	}
	if _, err := GetProjectBranches(ctx, "proj_1"); err != nil {
		t.Fatalf("get_project_branches: %v", err)
	}
	if lastPath != "/api/v1/projects/proj_1/branches" {
		t.Fatalf("unexpected get_project_branches request: %s", lastPath)
	}
	if _, err := GetProjectGitLog(ctx, "proj_1", 25); err != nil {
		t.Fatalf("get_project_git_log: %v", err)
	}
	if lastPath != "/api/v1/projects/proj_1/git-log" || !strings.Contains(lastQuery, "limit=25") {
		t.Fatalf("unexpected get_project_git_log request: %s?%s", lastPath, lastQuery)
	}
	if _, err := CancelInboxRequest(ctx, "room_1", "req_1"); err != nil {
		t.Fatalf("cancel_inbox_request: %v", err)
	}
	if lastMethod != http.MethodPost || lastPath != "/api/v1/chat/conversations/room_1/requests/req_1/cancel" {
		t.Fatalf("unexpected cancel_inbox_request request: %s %s", lastMethod, lastPath)
	}
	if _, err := RetryInboxRequest(ctx, "room_1", "req_1"); err != nil {
		t.Fatalf("retry_inbox_request: %v", err)
	}
	if lastMethod != http.MethodPost || lastPath != "/api/v1/chat/conversations/room_1/requests/req_1/retry" {
		t.Fatalf("unexpected retry_inbox_request request: %s %s", lastMethod, lastPath)
	}
	if _, err := ListGitHubIssuesMCP(ctx, "acme/app", ""); err != nil {
		t.Fatalf("list_github_issues: %v", err)
	}
	if _, err := ListGitHubPullRequestsMCP(ctx, "acme/app", ""); err != nil {
		t.Fatalf("list_github_pull_requests: %v", err)
	}
}

func TestOwnerOnlyGTDToolsRejectBoundTaskSession(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "{}")
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"update_task", map[string]any{"task_id": "task_1", "title": "x"}},
		{"cancel_task", map[string]any{"task_id": "task_1"}},
		{"retry_task", map[string]any{"task_id": "task_1"}},
		{"steer_task", map[string]any{"task_id": "task_1", "prompt": "x"}},
		{"delete_task", map[string]any{"task_id": "task_1"}},
		{"get_task_diff", map[string]any{"task_id": "task_1"}},
		{"get_task_logs", map[string]any{"task_id": "task_1"}},
		{"add_contact_memory", map[string]any{"contact_id": "c_1", "body": "x"}},
		{"search_cuan", map[string]any{"q": "login"}},
		{"list_contact_memory", map[string]any{"contact_id": "c_1"}},
		{"delete_contact_memory", map[string]any{"contact_id": "c_1", "memory_id": "mem_1"}},
		{"list_canned_responses", map[string]any{}},
		{"get_project_branches", map[string]any{"project_id": "proj_1"}},
		{"get_project_git_log", map[string]any{"project_id": "proj_1"}},
		{"cancel_inbox_request", map[string]any{"room_id": "room_1", "request_id": "req_1"}},
		{"retry_inbox_request", map[string]any{"room_id": "room_1", "request_id": "req_1"}},
	} {
		_, err, handled := handleGTDMCPTool(ctx, tc.name, tc.args)
		if !handled {
			t.Fatalf("tool %s was not handled", tc.name)
		}
		if err == nil {
			t.Fatalf("owner-only tool %s succeeded inside bound task session", tc.name)
		}
	}
}
