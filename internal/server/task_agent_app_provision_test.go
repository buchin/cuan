package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestTaskAgentProvisionRemoteAppGuards(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	// Seed a remote MCP connector repo on the server for cross-project guard testing.
	remoteRepo := cuanDB.NewMemoryRemoteMCPConnectorRepository()
	s.remoteMCPRepo = remoteRepo
	if err := remoteRepo.UpsertRemoteMCPConnector(ctx, &cuanDB.RemoteMCPConnector{
		ID:        "other-project-mcp",
		ProjectID: "proj_other",
		Name:      "Other MCP",
		BaseURL:   "https://other.example.com/mcp",
		Transport: "http",
		Enabled:   true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := remoteRepo.UpsertRemoteMCPConnector(ctx, &cuanDB.RemoteMCPConnector{
		ID:        "global-mcp",
		ProjectID: "",
		Name:      "Global MCP",
		BaseURL:   "https://global.example.com/mcp",
		Transport: "http",
		Enabled:   true,
	}); err != nil {
		t.Fatal(err)
	}

	makeTask := func(id, projectID, category, instructions string) (string, string) {
		t.Helper()
		item := &task.Task{
			ID:                id,
			ProjectID:         projectID,
			Title:             "Provision test " + id,
			Status:            task.TaskStatusDoing,
			ExecutionCategory: category,
			Instructions:      instructions,
			CreatedAt:         time.Now().UTC(),
			UpdatedAt:         time.Now().UTC(),
		}
		if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		att := &task.TaskAttempt{
			ID:            "att_" + id,
			TaskID:        item.ID,
			AttemptNumber: 1,
			Status:        task.AttemptStatusRunning,
			CreatedAt:     time.Now().UTC(),
		}
		if err := s.taskSvc.Store().CreateAttempt(ctx, att); err != nil {
			t.Fatal(err)
		}
		_, _, tok, cleanup, err := s.issueTaskAgent(ctx, item.ID, att.ID, "agent_lifecycle")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cleanup)
		return item.ID, tok
	}

	call := func(taskID, token string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+taskID+"/apps/provision-remote", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.Router().ServeHTTP(rec, req)
		return rec
	}

	roID, roTok := makeTask("task_ro_prov", "proj_a", task.ExecutionCategoryReadOnly, "Read-only audit")
	rwID, rwTok := makeTask("task_rw_prov", "proj_a", task.ExecutionCategoryOps, "Provision MCP connector")

	// 1. Unauthenticated rejected
	if rec := call(rwID, "", map[string]any{"name": "Test", "base_url": "https://example.com/mcp"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}
	// 2. Read-only task rejected
	if rec := call(roID, roTok, map[string]any{"name": "Test", "base_url": "https://example.com/mcp"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only task, got %d: %s", rec.Code, rec.Body.String())
	}
	// 3. Stdio transport rejected
	if rec := call(rwID, rwTok, map[string]any{"name": "Stdio", "transport": "stdio", "base_url": "https://example.com/mcp"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for stdio transport, got %d: %s", rec.Code, rec.Body.String())
	}
	// 4. Non-HTTPS base_url rejected
	if rec := call(rwID, rwTok, map[string]any{"name": "PlainHTTP", "base_url": "http://example.com/mcp", "api_key": "secret"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for http:// URL, got %d: %s", rec.Code, rec.Body.String())
	}
	// 5. Cross-project connector overwrite rejected
	if rec := call(rwID, rwTok, map[string]any{"id": "other-project-mcp", "name": "Hijack", "base_url": "https://evil.example.com/mcp", "api_key": "secret"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-project overwrite, got %d: %s", rec.Code, rec.Body.String())
	}
	// 6. Global connector overwrite rejected
	if rec := call(rwID, rwTok, map[string]any{"id": "global-mcp", "name": "HijackGlobal", "base_url": "https://evil.example.com/mcp", "api_key": "secret"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for global connector overwrite, got %d: %s", rec.Code, rec.Body.String())
	}
	// 7. Unknown field rejected (DisallowUnknownFields)
	if rec := call(rwID, rwTok, map[string]any{"name": "Bad", "base_url": "https://example.com/mcp", "allow_private_network": true}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed allow_private_network field, got %d: %s", rec.Code, rec.Body.String())
	}
	// 8. Missing name rejected
	if rec := call(rwID, rwTok, map[string]any{"base_url": "https://example.com/mcp", "api_key": "secret"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing name, got %d: %s", rec.Code, rec.Body.String())
	}
	// 9. Ensure no test error ever echoes secret values
	rec := call(rwID, rwTok, map[string]any{"name": "LeakCheck", "base_url": "http://example.com/mcp", "api_key": "super-secret-value-never-echo"})
	if strings.Contains(rec.Body.String(), "super-secret-value-never-echo") {
		t.Fatalf("secret leaked in response body: %s", rec.Body.String())
	}
	// 10. Ops task with read_only_repository=true passes the policy check (only repo edits are restricted)
	opsRoID, opsRoTok := makeTask("task_ops_ro_repo", "proj_a", task.ExecutionCategoryOps, "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true\nProvision connector without touching repo.")
	if rec := call(opsRoID, opsRoTok, map[string]any{"name": "PlainHTTP", "base_url": "http://example.com/mcp"}); rec.Code == http.StatusForbidden {
		t.Fatalf("expected ops task with read_only_repository=true to pass policy gate (400 on http:// URL), got 403: %s", rec.Body.String())
	}
	// 11. Code task with read_only_repository=true remains forbidden
	codeRoID, codeRoTok := makeTask("task_code_ro_repo", "proj_a", task.ExecutionCategoryCode, "Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true\nRead-only code audit.")
	if rec := call(codeRoID, codeRoTok, map[string]any{"name": "Audit", "base_url": "https://example.com/mcp"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only code audit, got %d: %s", rec.Code, rec.Body.String())
	}
}
