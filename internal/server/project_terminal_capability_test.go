package server

import (
	"context"
	"net/http/httptest"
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
