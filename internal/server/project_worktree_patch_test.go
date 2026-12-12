package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
)

func TestProjectWorktreePatchKeepsStagedAndUnstagedChanges(t *testing.T) {
	s, token := setupTestChatServer(t)
	root, git := setupTestProjectRepo(t)
	s.projectSvc = project.NewService(project.NewMemoryStore(), nil, "fixture-secret", t.TempDir())
	const id = "project-patch"
	if err := s.projectSvc.Store().CreateProject(context.Background(), &project.Project{ID: id, Name: "Patch", LocalPath: root}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# staged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# unstaged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	status := git("status", "--short")
	request := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/v1/projects/"+id+"/repo/worktree-patch", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}
	if w := request(""); w.Code != 401 {
		t.Fatalf("unauthenticated patch read returned %d", w.Code)
	}
	w := request(token)
	var data struct {
		Base  string `json:"base_commit"`
		Patch []byte `json:"patch_base64"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Base != git("rev-parse", "HEAD") ||
		!strings.Contains(string(data.Patch), "+# unstaged") || git("status", "--short") != status {
		t.Fatalf("worktree export failed: HTTP %d %s", w.Code, w.Body.String())
	}
}
