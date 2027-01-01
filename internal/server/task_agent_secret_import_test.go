package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestParseEnvKeyValue(t *testing.T) {
	raw := "# comment\nFOO=bar\nexport NERD_API_SECRET=\"super-secret-123\"\nEMPTY=\nSINGLE='abc=def'\n"
	if v, ok := parseEnvKeyValue(raw, "NERD_API_SECRET"); !ok || v != "super-secret-123" {
		t.Fatalf("expected super-secret-123, got %q ok=%v", v, ok)
	}
	if v, ok := parseEnvKeyValue(raw, "SINGLE"); !ok || v != "abc=def" {
		t.Fatalf("expected abc=def, got %q ok=%v", v, ok)
	}
	if _, ok := parseEnvKeyValue(raw, "EMPTY"); ok {
		t.Fatal("expected empty value rejected")
	}
	if _, ok := parseEnvKeyValue(raw, "MISSING"); ok {
		t.Fatal("expected missing key rejected")
	}
}

func TestImportEnvSecretGuards(t *testing.T) {
	ctx := context.Background()
	s, _, _, _ := inboxFixture(t)
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:         "default",
		ExecutionCategory: task.ExecutionCategoryOps,
		Title:             "Import secret test",
		Instructions:      "Test guards",
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	_, _ = s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, tok, cleanup, err := s.issueTaskAgent(ctx, created.ID, att.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	invoke := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/invoke", bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		return w
	}

	if w := invoke(`{"name":"cuan__import_env_secret","invocation_id":"i1","arguments":{"host":"127.0.0.1","env_path":"/var/www/dojo/.env","key":"NERD_API_SECRET"}}`); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 loopback, got %d: %s", w.Code, w.Body.String())
	}
	if w := invoke(`{"name":"cuan__import_env_secret","invocation_id":"i2","arguments":{"host":"149.41.192.227","env_path":"relative/.env","key":"NERD_API_SECRET"}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 relative path, got %d: %s", w.Code, w.Body.String())
	}
	if w := invoke(`{"name":"cuan__import_env_secret","invocation_id":"i3","arguments":{"host":"149.41.192.227","env_path":"/var/www/dojo/.env","key":"bad-key!"}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid key, got %d: %s", w.Code, w.Body.String())
	}
	// Read schema works.
	rr := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", bytes.NewBufferString(`{"id":"tool:cuan__import_env_secret"}`))
	rr.Header.Set("Authorization", "Bearer "+tok)
	rw := httptest.NewRecorder()
	s.Router().ServeHTTP(rw, rr)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), "cuan__import_env_secret") {
		t.Fatalf("expected schema 200, got %d: %s", rw.Code, rw.Body.String())
	}
}
