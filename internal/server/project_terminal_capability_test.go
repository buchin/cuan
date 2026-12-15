package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/diagnostics"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/terminal"
	_ "modernc.org/sqlite"
)

func TestProjectTerminalCapabilityRestrictsOwnerAPIAccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	s, login := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	const id = "proof-project"
	scope := terminal.ProjectSessionKey(id, "proof--isolated")
	repo := t.TempDir()
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{ID: id, Name: "Proof project", LocalPath: repo}); err != nil {
		t.Fatal(err)
	}
	token, err := s.issueProjectTerminalCapability(ctx, owner.ID, id, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.authSvc.ValidateToken(ctx, token); err == nil {
		t.Fatal("terminal credential is an Owner login")
	}
	call := func(method, path, body, bearer string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}
	for _, tt := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/projects/" + id, "", 200},
		{"GET", "/api/v1/integrations/github", "", 200},
		{"GET", "/api/v1/projects/other", "", 403},
		{"GET", "/api/v1/chat/conversations", "", 403},
		{"DELETE", "/api/v1/integrations/github", "", 403},
		{"PUT", "/api/v1/integrations/github", `{"token":"ghp_fixture"}`, 403},
		{"POST", "/api/v1/settings/resend", `{"api_key":"re_fixture"}`, 403},
		{"POST", "/api/v1/settings/resend/validate", `{}`, 403},
		{"POST", "/api/v1/settings/instabox", `{"endpoint_url":"https://example.com"}`, 403},
		{"POST", "/api/v1/settings/instabox/validate", `{}`, 403},
		{"POST", "/api/v1/projects/" + id + "/terminal/sync-upstream", "", 403},
		{"POST", "/api/v1/projects/" + id + "/terminal/sync-upstream?mode=connected&project_id=other", "", 403},
		{"GET", "/api/v1/projects/" + id + "/terminal/git-credentials", "", 403},
		{"POST", "/api/v1/projects/" + id + "/repo/push", `{"branch":"dev","terminal_scope":"another","terminal_commit":"1234567890123456789012345678901234567890"}`, 403},
		{"POST", "/api/v1/projects/" + id + "/repo/push", `{"branch":"dev"}`, 403},
	} {
		got := call(tt.method, tt.path, tt.body, token)
		if got.Code != tt.status || strings.Contains(got.Body.String(), repo) {
			t.Errorf("%s %s returned %d: %s", tt.method, tt.path, got.Code, got.Body.String())
		}
	}
	if got := call("GET", "/api/v1/projects/"+id, "", token+"0"); got.Code != 401 {
		t.Fatal("tampered terminal capability accepted", got.Code)
	}
}

func TestProjectTerminalCapabilitySendEmailAndResendStatus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	s, login := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	const id = "mail-project"
	scope := terminal.ProjectSessionKey(id, "mail--isolated")
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{ID: id, Name: "Mail project", LocalPath: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	s.cfg.WorkspacesDir = filepath.Join(t.TempDir(), "workspaces")
	token, err := s.issueProjectTerminalCapability(ctx, owner.ID, id, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveResendSettings(ctx, &ResendSettings{APIKey: "re_test_fixture", FromEmail: "noreply@dojo.cc", FromName: "Cuan", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	mock := &mockBroadcastResendClient{}
	s.SetResendClient(mock)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}

	// Resend status DTO is reachable from the terminal, without the key.
	got := call("GET", "/api/v1/settings/resend", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"has_api_key":true`) || strings.Contains(got.Body.String(), "re_test_fixture") {
		t.Fatalf("resend status via capability returned %d: %s", got.Code, got.Body.String())
	}

	sendPath := "/api/v1/projects/" + id + "/terminal/send-email"
	got = call("POST", sendPath, `{"to":["user@example.com"],"subject":"Halo","text":"Isi pesan"}`)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "re_msg_1") {
		t.Fatalf("capability send returned %d: %s", got.Code, got.Body.String())
	}
	if len(mock.sentRequests) != 1 {
		t.Fatalf("expected 1 sent email, got %d", len(mock.sentRequests))
	}
	sent := mock.sentRequests[0]
	if sent.From != "Cuan <noreply@dojo.cc>" || len(sent.To) != 1 || sent.To[0] != "user@example.com" || sent.Subject != "Halo" {
		t.Fatalf("unexpected sent email: %+v", sent)
	}

	// Resend's own test-email action is part of the usable integration.
	got = call("POST", "/api/v1/settings/resend/test", `{"recipient_email":"user@example.com"}`)
	if got.Code != 200 || len(mock.sentRequests) != 2 {
		t.Fatalf("resend test via capability returned %d with %d sent: %s", got.Code, len(mock.sentRequests), got.Body.String())
	}

	// GitHub reads and issue creation reach the saved-connection handlers.
	// No connection is saved in this fixture, so the handlers themselves
	// answer 409/400 instead of the capability middleware's 403.
	if got := call("GET", "/api/v1/integrations/github/repositories", ""); got.Code != 409 {
		t.Fatalf("repositories via capability returned %d: %s", got.Code, got.Body.String())
	}
	if got := call("GET", "/api/v1/integrations/github/pulls", ""); got.Code != 400 {
		t.Fatalf("pulls via capability returned %d: %s", got.Code, got.Body.String())
	}
	if got := call("GET", "/api/v1/integrations/github/open-issues?owner=o&repo=r", ""); got.Code != 409 {
		t.Fatalf("open issues via capability returned %d: %s", got.Code, got.Body.String())
	}
	if got := call("POST", "/api/v1/integrations/github/issues", `{"owner":"o","repo":"r","title":"Judul"}`); got.Code != 409 {
		t.Fatalf("issue create via capability returned %d: %s", got.Code, got.Body.String())
	}
	if got := call("POST", "/api/v1/integrations/github/issues/close", `{"owner":"o","repo":"r","number":51}`); got.Code != 409 {
		t.Fatalf("issue close via capability returned %d: %s", got.Code, got.Body.String())
	}
	if got := call("POST", "/api/v1/integrations/github/pulls/close", `{"owner":"o","repo":"r","number":84}`); got.Code != 409 {
		t.Fatalf("PR close via capability returned %d: %s", got.Code, got.Body.String())
	}

	// Instabox status DTO is readable.
	got = call("GET", "/api/v1/settings/instabox", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"has_api_key":false`) {
		t.Fatalf("instabox status via capability returned %d: %s", got.Code, got.Body.String())
	}

	// Connected remote MCP integrations: listing works (empty in this
	// fixture) and an unknown tool is answered by the handler, not the gate.
	got = call("GET", "/api/v1/mcp/remote-tools", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"tools":[]`) {
		t.Fatalf("remote tools list via capability returned %d: %s", got.Code, got.Body.String())
	}
	got = call("POST", "/api/v1/mcp/remote-tools/call", `{"name":"missing_tool","arguments":{}}`)
	if got.Code != 404 {
		t.Fatalf("remote tool call via capability returned %d: %s", got.Code, got.Body.String())
	}

	for _, tt := range []struct {
		name, path, body string
		status           int
	}{
		{"other project", "/api/v1/projects/other/terminal/send-email", `{"to":["user@example.com"],"subject":"Halo","text":"Isi"}`, 403},
		{"spoofed sender field", sendPath, `{"to":["user@example.com"],"subject":"Halo","text":"Isi","from":"evil@example.com"}`, 400},
		{"crlf subject", sendPath, `{"to":["user@example.com"],"subject":"Halo\nBcc: victim@example.com","text":"Isi"}`, 400},
		{"display-name recipient", sendPath, `{"to":["Nama <user@example.com>"],"subject":"Halo","text":"Isi"}`, 400},
		{"no content", sendPath, `{"to":["user@example.com"],"subject":"Halo"}`, 400},
		{"no recipients", sendPath, `{"to":[],"subject":"Halo","text":"Isi"}`, 400},
	} {
		got := call("POST", tt.path, tt.body)
		if got.Code != tt.status {
			t.Errorf("%s returned %d, want %d: %s", tt.name, got.Code, tt.status, got.Body.String())
		}
	}
	if len(mock.sentRequests) != 2 {
		t.Fatalf("rejected payloads sent email: %d sent", len(mock.sentRequests))
	}

	// With no Resend key saved, sending stops with a plain explanation.
	if err := s.SaveResendSettings(ctx, &ResendSettings{FromEmail: "noreply@dojo.cc", FromName: "Cuan", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.SetResendClient(mock)
	got = call("POST", sendPath, `{"to":["user@example.com"],"subject":"Halo","text":"Isi pesan"}`)
	if got.Code != 400 || len(mock.sentRequests) != 2 {
		t.Fatalf("unconnected resend send returned %d with %d sent: %s", got.Code, len(mock.sentRequests), got.Body.String())
	}
}

func TestOwnerProjectTerminalSendEmailRouteAndResendLogs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	s, login := setupTestChatServer(t)
	owner, err := s.authSvc.ValidateToken(ctx, login)
	if err != nil {
		t.Fatal(err)
	}

	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	_, err = database.Exec(`CREATE TABLE resend_email_logs (
		id VARCHAR(64) PRIMARY KEY,
		room_id VARCHAR(64) NOT NULL,
		recipient_email VARCHAR(255) NOT NULL,
		subject VARCHAR(255) NOT NULL,
		resend_email_id VARCHAR(128) NOT NULL DEFAULT '',
		message_count INT NOT NULL DEFAULT 1,
		status VARCHAR(32) NOT NULL DEFAULT 'sent',
		error_message TEXT NOT NULL DEFAULT '',
		sent_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatal(err)
	}
	s.db = database

	const projID = "proj_757dd6a3741548c49e0dd073deb4725f"
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projID,
		Name:      "Owner Terminal Project",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	s.cfg.WorkspacesDir = filepath.Join(t.TempDir(), "workspaces")
	if err := s.SaveResendSettings(ctx, &ResendSettings{
		APIKey:    "re_test_fixture",
		FromEmail: "noreply@dojo.cc",
		FromName:  "Cuan",
		Enabled:   true,
	}); err != nil {
		t.Fatal(err)
	}
	mock := &mockBroadcastResendClient{failEmail: "fail@example.com"}
	s.SetResendClient(mock)

	ts := httptest.NewServer(s.Router())
	defer ts.Close()

	// Build exact Owner Project Terminal MCP environment (ephemeral Owner token, not cuan-pt-v1.*).
	termEnv := s.projectTerminalMCPEnv(ctx, owner.ID, t.TempDir(), nil, "")
	var termToken string
	for _, kv := range termEnv {
		if strings.HasPrefix(kv, "CUAN_AUTH_TOKEN=") {
			termToken = strings.TrimPrefix(kv, "CUAN_AUTH_TOKEN=")
		}
	}
	if termToken == "" || strings.HasPrefix(termToken, terminalCapabilityPrefix) {
		t.Fatalf("expected ephemeral Owner token, got %q", termToken)
	}

	t.Setenv("CUAN_API_URL", ts.URL)
	t.Setenv("CUAN_AUTH_TOKEN", termToken)
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", projID)
	t.Setenv("CUAN_PROJECT_TERMINAL_GIT", "1")
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	diagnostics.SetCuanClientConfig(ts.URL, termToken)
	t.Cleanup(func() { diagnostics.SetCuanClientConfig("", "") })

	// 1. Happy path via actual MCP tool send_project_email
	mcpResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{
		"name": "send_project_email",
		"arguments": map[string]any{
			"to":      []string{"user@example.com"},
			"subject": "Halo dari Terminal",
			"text":    "Isi pesan",
		},
	})
	if err != nil {
		t.Fatalf("RunMCP send_project_email failed: %v", err)
	}
	mcpJSON := mustMarshalTestJSON(mcpResp)
	if strings.Contains(mcpJSON, `"isError":true`) || !strings.Contains(mcpJSON, "re_msg_1") {
		t.Fatalf("expected send_project_email to succeed, got: %s", mcpJSON)
	}
	if len(mock.sentRequests) != 1 || mock.sentRequests[0].From != "Cuan <noreply@dojo.cc>" {
		t.Fatalf("unexpected Resend request: %+v", mock.sentRequests)
	}

	// Verify resend_email_logs recorded the sent email
	var logRoom, logRecipient, logSubject, logResendID, logStatus, logErrMsg string
	var logCount int
	err = database.QueryRow(`SELECT room_id, recipient_email, subject, resend_email_id, message_count, status, error_message FROM resend_email_logs ORDER BY sent_at ASC LIMIT 1`).
		Scan(&logRoom, &logRecipient, &logSubject, &logResendID, &logCount, &logStatus, &logErrMsg)
	if err != nil {
		t.Fatalf("expected sent row in resend_email_logs: %v", err)
	}
	if logRoom != "project:"+projID || logRecipient != "user@example.com" || logSubject != "Halo dari Terminal" || logResendID != "re_msg_1" || logCount != 1 || logStatus != "sent" || logErrMsg != "" {
		t.Fatalf("unexpected sent log row: room=%q recipient=%q subject=%q resend_id=%q count=%d status=%q err=%q", logRoom, logRecipient, logSubject, logResendID, logCount, logStatus, logErrMsg)
	}

	// 2. Provider failure via MCP tool returns readable error and logs failed row
	failResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{
		"name": "send_project_email",
		"arguments": map[string]any{
			"to":      []string{"fail@example.com"},
			"subject": "Gagal Kirim",
			"text":    "Isi pesan gagal",
		},
	})
	if err != nil {
		t.Fatalf("RunMCP failure case failed: %v", err)
	}
	failJSON := mustMarshalTestJSON(failResp)
	if !strings.Contains(failJSON, `"isError":true`) || !strings.Contains(failJSON, "simulated provider rejection") || strings.Contains(failJSON, "unreadable send response") {
		t.Fatalf("expected readable Resend error from MCP, got: %s", failJSON)
	}

	err = database.QueryRow(`SELECT room_id, recipient_email, subject, resend_email_id, status, error_message FROM resend_email_logs WHERE status='failed' LIMIT 1`).
		Scan(&logRoom, &logRecipient, &logSubject, &logResendID, &logStatus, &logErrMsg)
	if err != nil {
		t.Fatalf("expected failed row in resend_email_logs: %v", err)
	}
	if logRoom != "project:"+projID || logRecipient != "fail@example.com" || logSubject != "Gagal Kirim" || logResendID != "" || logStatus != "failed" || !strings.Contains(logErrMsg, "simulated provider rejection") {
		t.Fatalf("unexpected failed log row: room=%q recipient=%q subject=%q resend_id=%q status=%q err=%q", logRoom, logRecipient, logSubject, logResendID, logStatus, logErrMsg)
	}

	// 3. Invalid / non-existent project returns readable JSON 404 (not generic chi 404 plain text)
	reqMissing, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/projects/proj_missing/terminal/send-email", strings.NewReader(`{"to":["user@example.com"],"subject":"Halo","text":"Isi"}`))
	reqMissing.Header.Set("Authorization", "Bearer "+termToken)
	reqMissing.Header.Set("Content-Type", "application/json")
	respMissing, err := http.DefaultClient.Do(reqMissing)
	if err != nil {
		t.Fatal(err)
	}
	defer respMissing.Body.Close()
	var errPayload map[string]any
	if respMissing.StatusCode != http.StatusNotFound || json.NewDecoder(respMissing.Body).Decode(&errPayload) != nil || errPayload["error"] != "Project not found" {
		t.Fatalf("expected JSON 404 Project not found, got status=%d payload=%v", respMissing.StatusCode, errPayload)
	}
	// Also verify send_project_email surfaces the JSON 404 error cleanly rather than "unreadable send response".
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", "proj_missing")
	missingMCPResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{
		"name": "send_project_email",
		"arguments": map[string]any{
			"to":      []string{"user@example.com"},
			"subject": "Halo",
			"text":    "Isi",
		},
	})
	if err != nil {
		t.Fatalf("RunMCP missing project failed: %v", err)
	}
	missingMCPJSON := mustMarshalTestJSON(missingMCPResp)
	if !strings.Contains(missingMCPJSON, `"isError":true`) || !strings.Contains(missingMCPJSON, "Project not found") || strings.Contains(missingMCPJSON, "unreadable send response") {
		t.Fatalf("expected readable Project not found error from MCP, got: %s", missingMCPJSON)
	}
	t.Setenv("CUAN_PROJECT_TERMINAL_ID", projID)

	// Bound task sessions remain blocked from send_project_email.
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", filepath.Join(t.TempDir(), "task-cap.json"))
	boundMCPResp, err := runStdioMCPJSONRPC(diagnostics.RunMCP, "tools/call", map[string]any{
		"name": "send_project_email",
		"arguments": map[string]any{
			"to":      []string{"user@example.com"},
			"subject": "Halo",
			"text":    "Isi",
		},
	})
	if err != nil {
		t.Fatalf("RunMCP bound task failed: %v", err)
	}
	boundMCPJSON := mustMarshalTestJSON(boundMCPResp)
	if !strings.Contains(boundMCPJSON, `"isError":true`) {
		t.Fatalf("expected bound task session to be denied send_project_email, got: %s", boundMCPJSON)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")

	// 4. Unauthenticated request returns JSON 401
	reqUnauth, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/projects/"+projID+"/terminal/send-email", strings.NewReader(`{"to":["user@example.com"],"subject":"Halo","text":"Isi"}`))
	reqUnauth.Header.Set("Content-Type", "application/json")
	respUnauth, err := http.DefaultClient.Do(reqUnauth)
	if err != nil {
		t.Fatal(err)
	}
	defer respUnauth.Body.Close()
	if respUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", respUnauth.StatusCode)
	}

	// 5. Member role cannot use Owner terminal send-email route
	inviteResp, err := s.authSvc.CreateInvite(ctx, owner.ID, "member@example.com", auth.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	memberResp, err := s.authSvc.AcceptInvite(ctx, inviteResp.Token, "Member", "memberPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	reqMember, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/projects/"+projID+"/terminal/send-email", strings.NewReader(`{"to":["user@example.com"],"subject":"Halo","text":"Isi"}`))
	reqMember.Header.Set("Authorization", "Bearer "+memberResp.Token)
	reqMember.Header.Set("Content-Type", "application/json")
	respMember, err := http.DefaultClient.Do(reqMember)
	if err != nil {
		t.Fatal(err)
	}
	defer respMember.Body.Close()
	if respMember.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member role, got %d", respMember.StatusCode)
	}
}
