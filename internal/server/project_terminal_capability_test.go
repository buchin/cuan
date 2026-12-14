package server

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/terminal"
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
