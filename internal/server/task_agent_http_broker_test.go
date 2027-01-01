package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestIsDisallowedBrokerHTTPTarget(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:8080/healthz",
		"http://localhost/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://192.168.1.5/",
		"http://172.16.0.10/",
		"http://[::1]/",
		"file:///etc/passwd",
	} {
		if _, err := isDisallowedBrokerHTTPTarget(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}
	for _, raw := range []string{
		"https://api.cloudflare.com/client/v4/zones",
		"https://example.com/api",
	} {
		if _, err := isDisallowedBrokerHTTPTarget(raw); err != nil {
			t.Fatalf("expected %q to be allowed, got %v", raw, err)
		}
	}
}

func TestDoBrokerHTTPRequestRedactsSecrets(t *testing.T) {
	const fakeToken = "cf_super_secret_token_value_12345"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+fakeToken {
			t.Errorf("expected bearer header, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-echo-"+fakeToken)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"echo":"` + fakeToken + `"}`))
	}))
	defer ts.Close()

	resp, err := doBrokerHTTPRequest(
		context.Background(),
		&http.Client{Timeout: 5 * time.Second},
		http.MethodGet,
		ts.URL,
		map[string]string{"Authorization": "Bearer " + fakeToken},
		nil,
		map[string]string{"ARACIN_CF_API_TOKEN": fakeToken},
	)
	if err != nil {
		t.Fatal(err)
	}
	if okVal, _ := resp["ok"].(bool); !okVal {
		t.Fatalf("expected ok=true, got %#v", resp)
	}
	body, _ := resp["body"].(string)
	if strings.Contains(body, fakeToken) {
		t.Fatalf("secret leaked in body: %s", body)
	}
	headers, _ := resp["headers"].(map[string]string)
	if strings.Contains(headers["x-request-id"], fakeToken) {
		t.Fatalf("secret leaked in headers: %#v", headers)
	}
}

func TestBuiltinHTTPRequestDiscoveryReadAndSafetyGuards(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "default",
		Title:     "HTTP broker test",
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

	// 1. Discoverable via resource_search
	for _, q := range []string{"", "cloudflare+dns", "http+api"} {
		searchReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/resources/search?q="+q, nil)
		searchReq.Header.Set("Authorization", "Bearer "+token)
		sw := httptest.NewRecorder()
		s.Router().ServeHTTP(sw, searchReq)
		if sw.Code != http.StatusOK || !strings.Contains(sw.Body.String(), builtinHTTPRequestToolName) {
			t.Fatalf("expected %s in search result for q=%q, got %d: %s", builtinHTTPRequestToolName, q, sw.Code, sw.Body.String())
		}
	}

	// 2. Schema readable via resource_read
	readReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", bytes.NewBufferString(`{"id":"tool:cuan__http_request"}`))
	readReq.Header.Set("Authorization", "Bearer "+token)
	rw := httptest.NewRecorder()
	s.Router().ServeHTTP(rw, readReq)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"inputSchema"`) {
		t.Fatalf("expected schema for %s, got %d: %s", builtinHTTPRequestToolName, rw.Code, rw.Body.String())
	}

	// 3. Loopback / metadata targets rejected
	for _, target := range []string{"http://127.0.0.1/secret", "http://169.254.169.254/latest/meta-data/"} {
		lw := invoke(`{"name":"cuan__http_request","invocation_id":"inv-loop","arguments":{"url":"` + target + `"}}`)
		if lw.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for %s, got %d: %s", target, lw.Code, lw.Body.String())
		}
	}

	// 4. Missing/ungranted bearer_secret_ref fails closed
	kw := invoke(`{"name":"cuan__http_request","invocation_id":"inv-missing","arguments":{"url":"https://api.cloudflare.com/client/v4/zones","bearer_secret_ref":"secret:ARACIN_CF_API_TOKEN"}}`)
	if kw.Code != http.StatusForbidden || !strings.Contains(kw.Body.String(), "HTTP credential") {
		t.Fatalf("expected 403 for missing bearer secret, got %d: %s", kw.Code, kw.Body.String())
	}
}
