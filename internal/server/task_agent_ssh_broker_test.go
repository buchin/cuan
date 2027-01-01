package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestIsLoopbackSSHHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "localhost", "::1", "[::1]", "127.0.0.2"} {
		if !isLoopbackSSHHost(host) {
			t.Fatalf("expected %q to be rejected as loopback", host)
		}
	}
	for _, host := range []string{"43.173.6.55", "example.com"} {
		if isLoopbackSSHHost(host) {
			t.Fatalf("expected %q to be allowed", host)
		}
	}
}

func TestBuiltinSSHExecDiscoveryReadAndSafetyGuards(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "default",
		Title:     "SSH broker test",
		Status:    task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	_, _, token, cleanup, err := s.issueTaskAgent(ctx, created.ID, attempt.ID, "agent_cuan")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	invoke := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/invoke", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}

	// 1. Discoverable via resource_search with multi-word & slash-separated synonym queries
	for _, q := range []string{"ssh+command", "SSH/project+remote+execution"} {
		searchReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/resources/search?q="+q, nil)
		searchReq.Header.Set("Authorization", "Bearer "+token)
		sw := httptest.NewRecorder()
		s.Router().ServeHTTP(sw, searchReq)
		if sw.Code != http.StatusOK || !strings.Contains(sw.Body.String(), builtinSSHExecToolName) {
			t.Fatalf("expected %s in search result for q=%q, got %d: %s", builtinSSHExecToolName, q, sw.Code, sw.Body.String())
		}
	}

	// 2. Schema readable via resource_read
	readReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", bytes.NewBufferString(`{"id":"tool:cuan__ssh_exec"}`))
	readReq.Header.Set("Authorization", "Bearer "+token)
	rw := httptest.NewRecorder()
	s.Router().ServeHTTP(rw, readReq)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"inputSchema"`) {
		t.Fatalf("expected schema for %s, got %d: %s", builtinSSHExecToolName, rw.Code, rw.Body.String())
	}

	// 3. Loopback target is rejected
	lw := invoke(`{"name":"cuan__ssh_exec","invocation_id":"inv-1","arguments":{"host":"127.0.0.1","command":"id"}}`)
	if lw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for loopback target, got %d: %s", lw.Code, lw.Body.String())
	}

	// 4. Missing/ungranted SSH key fails closed
	kw := invoke(`{"name":"cuan__ssh_exec","invocation_id":"inv-2","arguments":{"host":"43.173.6.55","command":"id"}}`)
	if kw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing/ungranted SSH key, got %d: %s", kw.Code, kw.Body.String())
	}
	var errResp map[string]any
	_ = json.Unmarshal(kw.Body.Bytes(), &errResp)
	if !strings.Contains(kw.Body.String(), "SSH credential") {
		t.Fatalf("expected SSH credential denial message, got %s", kw.Body.String())
	}
}
