package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestTaskAgentEnvironmentImportIsWriteOnlyAndScoped(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{ID: "proj_env_bound", Name: "Bound", DefaultBranch: "main", Metadata: json.RawMessage(`{"cuan_settings":{"environment":""}}`), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{ID: "proj_env_foreign", Name: "Foreign", DefaultBranch: "main", Metadata: json.RawMessage(`{"cuan_settings":{"environment":""}}`), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	makeTask := func(id, projectID, category, instructions string) string {
		t.Helper()
		item := &task.Task{ID: id, ProjectID: projectID, Title: id, Status: task.TaskStatusDoing, ExecutionCategory: category, Instructions: instructions, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
		if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		attempt := &task.TaskAttempt{ID: "att_" + id, TaskID: id, AttemptNumber: 1, Status: task.AttemptStatusRunning, CreatedAt: time.Now().UTC()}
		if err := s.taskSvc.Store().CreateAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
		_, _, token, cleanup, err := s.issueTaskAgent(ctx, id, attempt.ID, "agent_test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cleanup)
		return token
	}
	writableToken := makeTask("task_env_write", "proj_env_bound", task.ExecutionCategoryCode, "Import one project environment secret.")
	readonlyToken := makeTask("task_env_readonly", "proj_env_bound", task.ExecutionCategoryReadOnly, "Inspect only.")
	_ = makeTask("task_env_foreign", "proj_env_foreign", task.ExecutionCategoryCode, "Import into the foreign project's environment.")
	call := func(taskID, token, key, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+taskID+"/project-environment/import", strings.NewReader(value))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Cuan-Environment-Key", key)
		rec := httptest.NewRecorder()
		s.Router().ServeHTTP(rec, req)
		return rec
	}
	const raw = "server-fixture-secret-never-echo"
	rec := call("task_env_write", writableToken, "NEW_VPS_SSH_PRIVATE_KEY", raw)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), raw) || !strings.Contains(rec.Body.String(), `"status":"stored"`) || !strings.Contains(rec.Body.String(), "••••") {
		t.Fatalf("write-only response contract failed: code=%d body=%q", rec.Code, rec.Body.String())
	}
	stored, err := s.projectSvc.Store().GetProject(ctx, "proj_env_bound")
	if err != nil || strings.Contains(string(stored.Metadata), raw) {
		t.Fatal("project metadata contains secret plaintext")
	}
	var metadata map[string]json.RawMessage
	_ = json.Unmarshal(stored.Metadata, &metadata)
	var encrypted map[string]string
	_ = json.Unmarshal(metadata["cuan_encrypted_environment"], &encrypted)
	plain, err := crypto.Decrypt(encrypted["NEW_VPS_SSH_PRIVATE_KEY"], s.cfg.AuthSecret)
	if err != nil || plain != raw {
		t.Fatal("stored project value is not decryptable with configured project key")
	}
	if denied := call("task_env_readonly", readonlyToken, "READONLY_SECRET", "must-not-save"); denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), "must-not-save") {
		t.Fatalf("read-only task was not safely rejected: %d %q", denied.Code, denied.Body.String())
	}
	if conflict := call("task_env_write", writableToken, "NEW_VPS_SSH_PRIVATE_KEY", "replacement-must-not-save"); conflict.Code != http.StatusConflict || strings.Contains(conflict.Body.String(), "replacement-must-not-save") {
		t.Fatalf("overwrite was not safely rejected: %d %q", conflict.Code, conflict.Body.String())
	}
	foreign := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/task_env_foreign/project-environment/import", strings.NewReader("foreign-value"))
	foreign.Header.Set("Authorization", "Bearer "+writableToken)
	foreign.Header.Set("X-Cuan-Environment-Key", "FOREIGN")
	foreignRec := httptest.NewRecorder()
	s.Router().ServeHTTP(foreignRec, foreign)
	if foreignRec.Code != http.StatusForbidden || strings.Contains(foreignRec.Body.String(), "foreign-value") {
		t.Fatalf("cross-task scope was not rejected: %d %q", foreignRec.Code, foreignRec.Body.String())
	}
}
