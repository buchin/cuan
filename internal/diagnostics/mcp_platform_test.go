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

	"github.com/buchin/cuan/internal/task"
)

func TestPlatformMCPToolsList(t *testing.T) {
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n"
	toolsListReq := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"

	input := bytes.NewBufferString(initReq + toolsListReq)
	var out, errOut bytes.Buffer

	code := RunMCP(input, &out, &errOut)
	if code != 0 {
		t.Fatalf("RunMCP returned code %d", code)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 lines, got %d", len(lines))
	}

	var listResp jsonRPCResponse
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	resMap, ok := listResp.Result.(map[string]any)
	if !ok {
		t.Fatalf("expected result map: %+v", listResp.Result)
	}
	toolsSlice, ok := resMap["tools"].([]any)
	if !ok {
		t.Fatalf("expected tools slice: %+v", resMap["tools"])
	}

	expectedTools := []string{
		"get_github_connection",
		"list_github_repositories",
		"create_github_repository",
		"create_github_issue",
		"close_github_issue",
		"close_github_pull_request",
		"inspect_git_status",
		"inspect_git_log",
		"inspect_git_diff",
		"inspect_git_branches",
		"inspect_system_health",
		"inspect_typecheck",
		"list_projects",
		"get_project",
		"create_project",
		"update_project",
		"get_project_deployment_config",
		"update_project_deployment_config",
		"trigger_project_deployment",
		"get_project_server_metrics",
		"get_project_environment",
		"update_project_environment",
		"list_tasks",
		"get_task",
		"update_task_status",
		"reassign_task_project",
		"create_task_draft",
		"list_inbox_conversations",
		"get_inbox_messages",
		"delete_inbox_message",
		"create_inbox_conversation",
		"send_inbox_message",
		"list_contacts",
		"get_contact",
		"create_contact",
		"update_contact",
		"list_scheduled_jobs",
		"get_system_settings",
		"list_team_members",
		"verify_provider_account",
		"update_provider_account",
		"get_brand_memory",
		"update_brand_memory",
		"run_task",
		"inspect_database_query",
		"inspect_database_schema",
		"inspect_app_logs",
		"list_apps",
		"list_skills",
		"toggle_agent_skill",
		"probe_endpoint_health",
		"inspect_deployment_status",
		"web_fetch",
	}

	foundMap := make(map[string]bool)
	for _, raw := range toolsSlice {
		if tm, ok := raw.(map[string]any); ok {
			if name, ok := tm["name"].(string); ok {
				foundMap[name] = true
			}
		}
	}

	for _, expected := range expectedTools {
		if !foundMap[expected] {
			t.Errorf("missing expected MCP tool: %s", expected)
		}
	}
}

func TestMergeTaskChecklistEvidencePreservesApprovedCriteria(t *testing.T) {
	current := []task.DoDItem{
		{ID: "k1", Text: "Verify the result", Completed: false},
		{ID: "k2", Text: "Report the findings", Completed: false},
	}
	proposed := []task.DoDItem{
		{ID: "k1", Text: "Verify the result", Completed: true, Evidence: "Observed the passing local check."},
		{ID: "k2", Text: "Report the findings", Completed: false, Evidence: "The report exists; publication is still pending."},
	}

	got, err := mergeTaskChecklistEvidence(current, proposed)
	if err != nil {
		t.Fatalf("mergeTaskChecklistEvidence returned an error: %v", err)
	}
	if len(got) != 2 || got[0].ID != "k1" || got[0].Text != current[0].Text || !got[0].Completed || got[0].Evidence != proposed[0].Evidence {
		t.Fatalf("first criterion was not updated as expected: %+v", got)
	}
	if got[1].Completed || got[1].Text != current[1].Text || got[1].Evidence != proposed[1].Evidence {
		t.Fatalf("unmet criterion evidence was not preserved honestly: %+v", got)
	}
	if current[0].Completed || current[0].Evidence != "" {
		t.Fatalf("merge mutated the saved original criteria: %+v", current)
	}
}

func TestMergeTaskChecklistEvidencePreservesNotApplicableReason(t *testing.T) {
	current := []task.DoDItem{{ID: "k1", Text: "Publish code changes"}}
	proposed := []task.DoDItem{{ID: "k1", Text: "Publish code changes", NotApplicable: true, Evidence: "The audit was read-only and produced no code changes."}}
	got, err := mergeTaskChecklistEvidence(current, proposed)
	if err != nil {
		t.Fatalf("mergeTaskChecklistEvidence returned an error: %v", err)
	}
	if len(got) != 1 || !got[0].NotApplicable || got[0].Completed || got[0].Evidence != proposed[0].Evidence {
		t.Fatalf("not-applicable status and reason were not preserved: %+v", got)
	}
}

func TestCompactTaskDetailPreservesNotApplicable(t *testing.T) {
	detail := map[string]any{
		"id":     "t1",
		"status": "doing",
		"dod_checklist": []any{
			map[string]any{
				"id":             "k1",
				"text":           "Deferred criterion",
				"completed":      false,
				"not_applicable": true,
				"evidence":       "Deferred to follow-up task per Owner decision.",
			},
			map[string]any{
				"id":        "k2",
				"text":      "Done criterion",
				"completed": true,
				"evidence":  "Verified.",
			},
		},
	}
	got := compactTaskDetail(detail)
	items, ok := got["dod_checklist"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("expected 2 compacted items, got %#v", got["dod_checklist"])
	}
	first := items[0].(map[string]any)
	if first["not_applicable"] != true {
		t.Fatalf("expected not_applicable=true to be preserved, got %#v", first)
	}
	second := items[1].(map[string]any)
	if _, exists := second["not_applicable"]; exists {
		t.Fatalf("expected unset not_applicable to remain omitted, got %#v", second)
	}
}

func TestMergeTaskChecklistEvidenceRejectsScopeChangesAndMissingEvidence(t *testing.T) {
	current := []task.DoDItem{{ID: "k1", Text: "Verify the result"}}
	cases := []struct {
		name  string
		items []task.DoDItem
	}{
		{name: "missing criterion", items: nil},
		{name: "changed criterion text", items: []task.DoDItem{{ID: "k1", Text: "Skip the verification", Completed: true, Evidence: "Observed"}}},
		{name: "wrong criterion id", items: []task.DoDItem{{ID: "other", Text: "Verify the result", Completed: true, Evidence: "Observed"}}},
		{name: "missing evidence", items: []task.DoDItem{{ID: "k1", Text: "Verify the result", Completed: false}}},
		{name: "not applicable without reason", items: []task.DoDItem{{ID: "k1", Text: "Verify the result", NotApplicable: true}}},
		{name: "conflicting criterion states", items: []task.DoDItem{{ID: "k1", Text: "Verify the result", Completed: true, NotApplicable: true, Evidence: "Observed"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := mergeTaskChecklistEvidence(current, tc.items); err == nil {
				t.Fatal("expected checklist update to be rejected")
			}
		})
	}
}

func TestUpdateTaskStatusSendsEvidenceOnlyChecklistUpdate(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/task-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"task-1","dod_checklist":[{"id":"k1","text":"Verify the result","completed":false}]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/tasks/task-1":
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Errorf("decode update payload: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"task-1","status":"review"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	original := GetCuanConfig()
	SetCuanClientConfig(server.URL, "task-evidence-test")
	defer SetCuanClientConfig(original.BaseURL, original.AuthToken)

	proposed := []task.DoDItem{{ID: "k1", Text: "Verify the result", Completed: true, Evidence: "Observed the actual local result."}}
	if _, err := UpdateTaskStatus(context.Background(), "task-1", "review", "Reviewed", "Evidence checked.", &proposed); err != nil {
		t.Fatalf("UpdateTaskStatus returned an error: %v", err)
	}
	items, ok := received["dod_checklist"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("update payload omitted checklist: %+v", received)
	}
	item, ok := items[0].(map[string]any)
	if !ok || item["id"] != "k1" || item["text"] != "Verify the result" || item["completed"] != true || item["evidence"] != "Observed the actual local result." {
		t.Fatalf("update payload did not preserve criterion identity and evidence: %+v", items)
	}
}

func TestRunTaskToolAdvertisesReviewedRevision(t *testing.T) {
	for _, tool := range nativeMCPTools {
		if tool.Name != "run_task" {
			continue
		}
		properties, ok := tool.InputSchema["properties"].(map[string]any)
		if !ok || properties["revision"] == nil {
			t.Fatal("run_task must expose the revision argument needed to resume reviewed work")
		}
		return
	}
	t.Fatal("run_task MCP tool is missing")
}

func TestUpdateProviderAccountAdvertisesSeparateFailoverPolicy(t *testing.T) {
	for _, tool := range nativeMCPTools {
		if tool.Name != "update_provider_account" {
			continue
		}
		properties, ok := tool.InputSchema["properties"].(map[string]any)
		if !ok || properties["allow_failover"] == nil || properties["allow_model_fallback"] == nil {
			t.Fatal("update_provider_account must expose failover and model-fallback as separate policies")
		}
		return
	}
	t.Fatal("update_provider_account MCP tool is missing")
}

func TestRecoveryMCPDiscoveryAndDispatch(t *testing.T) {
	t.Setenv("CUAN_RECOVERY_MCP", "1")
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "project")
	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	t.Setenv("CUAN_AUTH_TOKEN", "scoped-token")
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"inspect_system_health"}}` + "\n")
	var output, stderr bytes.Buffer
	if code := RunMCP(input, &output, &stderr); code != 0 {
		t.Fatalf("RunMCP exited %d: %s", code, stderr.String())
	}
	decoder := json.NewDecoder(&output)
	var discovery struct {
		Result struct{ Tools []mcpToolDefinition }
	}
	if err := decoder.Decode(&discovery); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"get_project": true, "get_github_connection": true, projectTerminalBranchTool: true,
		projectTerminalCommitTool: true, projectTerminalPushTool: true, projectTerminalFetchTool: true, projectTerminalVisualTool: true}
	for _, tool := range discovery.Result.Tools {
		if !want[tool.Name] {
			t.Errorf("unexpected recovery tool %s", tool.Name)
		}
		delete(want, tool.Name)
	}
	if len(want) > 0 {
		t.Errorf("missing recovery tools: %v", want)
	}
	var denied jsonRPCResponse
	if err := decoder.Decode(&denied); err != nil || denied.Error == nil || denied.Error.Code != -32601 {
		t.Fatalf("unexpected direct call response: %+v (%v)", denied, err)
	}
}

func TestPlatformMCPToolsExecution(t *testing.T) {
	// This test dispatches every mutating MCP tool (create_inbox_conversation,
	// create_project, create_task_draft, ...). The ambient MCP client resolves
	// to the production API from ~/.cuan/config.json (and defaults to
	// https://app.cuan.work), so executing against it minted a new empty
	// "Test Conversation" room in the owner's inbox on every full test run.
	// Pin the client to a local stub: dispatch and result-envelope shape are
	// what this test proves, never production state.
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"id":"stub","name":"stub","title":"stub","rooms":[],"projects":[],"tasks":[],"items":[],"messages":[],"conversations":[],"contacts":[],"team_members":[],"jobs":[],"accounts":[],"apps":[],"skills":[],"settings":{},"result":{},"content":"stub"}`))
	}))
	defer stub.Close()
	orig := GetCuanConfig()
	SetCuanClientConfig(stub.URL, "mcp-platform-test")
	defer SetCuanClientConfig(orig.BaseURL, orig.AuthToken)
	t.Setenv("DATABASE_URL", "")

	testCalls := []struct {
		name string
		args string
	}{
		{"list_projects", `{"limit":5}`},
		{"get_project", `{"project_id":"dojo"}`},
		{"create_project", `{"name":"Test Project"}`},
		{"update_project", `{"project_id":"default","name":"Default"}`},
		{"get_project_deployment_config", `{"project_id":"default"}`},
		{"update_project_deployment_config", `{"project_id":"default","auto_deploy":true,"deploy_branch":"main","deploy_script":"./scripts/deploy.sh"}`},
		{"trigger_project_deployment", `{"project_id":"default","branch":"main","commit_sha":"0ccd778dff7b4145f4d013a218dc17d8684a5e4b"}`},
		{"list_tasks", `{"status":"doing","limit":5}`},
		{"get_task", `{"task_id":"test-task-123"}`},
		{"update_task_status", `{"task_id":"test-task-123","status":"in_progress","summary":"Testing","complete_note":"Verifying"}`},
		{"reassign_task_project", `{"task_id":"test-task-123","project_id":"proj_dojo"}`},
		{"create_task_draft", `{"project_id":"dojo","title":"Test Draft Task","instructions":"Inspect payment flow","priority":"high","dod_checklist":["Verified payment"]}`},
		{"list_inbox_conversations", `{"limit":5}`},
		{"get_inbox_messages", `{"room_id":"test-room-uuid"}`},
		{"delete_inbox_message", `{"message_id":"test-message-uuid"}`},
		{"create_inbox_conversation", `{"agent_id":"@sm","project_id":"default","title":"Test Conversation"}`},
		{"send_inbox_message", `{"room_id":"test-room-uuid","message":"Hello agent","wait_for_reply":false}`},
		{"list_contacts", `{"query":"test"}`},
		{"get_contact", `{"contact_id":"test-contact-id"}`},
		{"create_contact", `{"name":"John Doe","email":"john@example.com"}`},
		{"update_contact", `{"contact_id":"test-contact-id","notes":"VIP client"}`},
		{"list_scheduled_jobs", `{}`},
		{"get_system_settings", `{}`},
		{"list_team_members", `{}`},
		{"verify_provider_account", `{"account_id":"acc_123"}`},
		{"update_provider_account", `{"account_id":"acc_123","label":"Custom Brain"}`},
		{"get_brand_memory", `{}`},
		{"update_brand_memory", `{"guidelines":"Clean minimal tone"}`},
		{"update_brand_memory", `{"guidelines":"Dojo and Nerd share the same prod server","category":"technical","topic":"infra"}`},
		{"update_brand_memory", `{"action":"update","id":"item-123","category":"technical"}`},
		{"update_brand_memory", `{"action":"delete","id":"item-123"}`},
		{"run_task", `{"task_id":"test-task-123","agent_id":"agent_cuan","revision":"Continue with the current approved review."}`},
		{"inspect_database_query", `{"query":"SELECT 1 AS num"}`},
		{"inspect_database_schema", `{}`},
		{"inspect_app_logs", `{"lines":10}`},
		{"list_apps", `{}`},
		{"list_skills", `{}`},
		{"toggle_agent_skill", `{"agent_id":"agent_sm","skill_id":"vision_receipt_extractor","enabled":true}`},
		{"probe_endpoint_health", `{"url":"https://example.com"}`},
		{"inspect_deployment_status", `{"project":"cuan"}`},
		{"web_fetch", `{"url":"https://example.com"}`},
	}

	var reqs strings.Builder
	reqs.WriteString(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{}}` + "\n")
	for i, tc := range testCalls {
		reqs.WriteString(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"%s","arguments":%s}}`+"\n", i+1, tc.name, tc.args))
	}

	input := bytes.NewBufferString(reqs.String())
	var out, errOut bytes.Buffer

	code := RunMCP(input, &out, &errOut)
	if code != 0 {
		t.Fatalf("RunMCP returned non-zero exit code: %d", code)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < len(testCalls)+1 {
		t.Fatalf("expected %d response lines, got %d", len(testCalls)+1, len(lines))
	}

	for i, tc := range testCalls {
		line := lines[i+1]
		var resp jsonRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("[%s] unmarshal response error: %v", tc.name, err)
		}
		if resp.Error != nil {
			t.Errorf("[%s] returned JSON-RPC error: %+v", tc.name, resp.Error)
		}
		resMap, ok := resp.Result.(map[string]any)
		if !ok {
			t.Errorf("[%s] expected result map, got: %+v", tc.name, resp.Result)
			continue
		}
		content, ok := resMap["content"].([]any)
		if !ok || len(content) == 0 {
			t.Errorf("[%s] expected content array in tool result: %+v", tc.name, resMap)
		}
	}
}

func TestInspectDatabaseQuerySafety(t *testing.T) {
	ctx := t.Context()

	// Should reject mutations
	mutations := []string{
		"INSERT INTO users VALUES (1)",
		"UPDATE users SET name = 'evil'",
		"DELETE FROM users",
		"DROP TABLE users",
		"ALTER TABLE users ADD COLUMN foo int",
		"TRUNCATE users",
		"GRANT ALL ON users TO evil",
		"SELECT 1; DROP TABLE users",
	}

	for _, m := range mutations {
		_, err := InspectDatabaseQuery(ctx, m, 10)
		if err == nil {
			t.Errorf("expected error for mutation query %q, got nil", m)
		}
	}
}

func TestManageBrandMemoryClientActions(t *testing.T) {
	var lastMethod, lastPath string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.EscapedPath()
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": "item-123"})
	}))
	defer srv.Close()

	client := &CuanClient{BaseURL: srv.URL, AuthToken: "test-token", HTTPClient: srv.Client()}
	ctx := t.Context()

	// 1. Add (default action)
	if _, err := client.ManageBrandMemory(ctx, "", "", "technical", "Infra", "Dojo and Nerd share prod"); err != nil {
		t.Fatalf("add failed: %v", err)
	}
	if lastMethod != http.MethodPost || lastPath != "/api/v1/taste/items" {
		t.Fatalf("unexpected add request: %s %s", lastMethod, lastPath)
	}
	if lastBody["category"] != "technical" || lastBody["topic"] != "Infra" || lastBody["content"] != "Dojo and Nerd share prod" {
		t.Fatalf("unexpected add payload: %+v", lastBody)
	}

	// 2. Partial update (only category changes, content/topic omitted)
	if _, err := client.ManageBrandMemory(ctx, "update", "item/123", "technical", "", ""); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if lastMethod != http.MethodPut || lastPath != "/api/v1/taste/items/item%2F123" {
		t.Fatalf("unexpected update request: %s %s (raw escaped check)", lastMethod, lastPath)
	}
	if len(lastBody) != 1 || lastBody["category"] != "technical" {
		t.Fatalf("expected partial update payload with only category, got: %+v", lastBody)
	}

	// 3. Delete
	if _, err := client.ManageBrandMemory(ctx, "delete", "item-123", "", "", ""); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if lastMethod != http.MethodDelete || lastPath != "/api/v1/taste/items/item-123" {
		t.Fatalf("unexpected delete request: %s %s", lastMethod, lastPath)
	}

	// 4. Guards
	if _, err := client.ManageBrandMemory(ctx, "update", "", "technical", "", ""); err == nil {
		t.Fatal("expected error for update without id")
	}
	if _, err := client.ManageBrandMemory(ctx, "update", "item-123", "", "", ""); err == nil {
		t.Fatal("expected error for update without any fields")
	}
	if _, err := client.ManageBrandMemory(ctx, "delete", "", "", "", ""); err == nil {
		t.Fatal("expected error for delete without id")
	}
	if _, err := client.ManageBrandMemory(ctx, "bogus", "item-123", "", "", ""); err == nil {
		t.Fatal("expected error for invalid action")
	}
	if _, err := client.ManageBrandMemory(ctx, "add", "", "invalid", "t", "c"); err == nil {
		t.Fatal("expected error for invalid category")
	}
}

func TestTriggerProjectDeploymentClient(t *testing.T) {
	var lastMethod, lastPath string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.EscapedPath()
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "Deployment enqueued", "deployment": map[string]any{"id": "dep_1"}})
	}))
	defer srv.Close()

	client := &CuanClient{BaseURL: srv.URL, AuthToken: "test-token", HTTPClient: srv.Client()}
	res, err := client.TriggerProjectDeployment(t.Context(), "proj_08618ab3c2d3", "main", "0ccd778dff7b4145f4d013a218dc17d8684a5e4b")
	if err != nil {
		t.Fatalf("trigger failed: %v", err)
	}
	if lastMethod != http.MethodPost || lastPath != "/api/v1/projects/proj_08618ab3c2d3/deployments" {
		t.Fatalf("unexpected request: %s %s", lastMethod, lastPath)
	}
	if lastBody["branch"] != "main" || lastBody["commit_sha"] != "0ccd778dff7b4145f4d013a218dc17d8684a5e4b" || lastBody["trigger_source"] != "manual" {
		t.Fatalf("unexpected body: %+v", lastBody)
	}
	if res["message"] != "Deployment enqueued" {
		t.Fatalf("unexpected response: %+v", res)
	}
	if _, err := client.TriggerProjectDeployment(t.Context(), "", "main", ""); err == nil {
		t.Fatal("expected error when project_id is empty")
	}
}
