package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func initServerTestGitRepo(t *testing.T, dir, branch, fileName, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", branch)
	run("config", "user.name", "Test User")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", fileName)
	run("commit", "-m", "initial commit")
	return run("rev-parse", "HEAD")
}

func TestTaskAgentWorkspaceProjects_CrossProjectOpenAndCustomerIsolation(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	root := t.TempDir()

	dracinDir := filepath.Join(root, "repos", "dracin-api")
	termapiDir := filepath.Join(root, "repos", "termapi")
	dojoDir := filepath.Join(root, "repos", "dojo")
	initServerTestGitRepo(t, dracinDir, "main", "README.md", "dracin\n")
	termapiBase := initServerTestGitRepo(t, termapiDir, "main", "routes.php", "old register\n")
	initServerTestGitRepo(t, dojoDir, "main", "magic-link.php", "dojo magic link\n")

	store := project.NewMemoryStore()
	for _, p := range []*project.Project{
		{ID: "proj_dracin", Name: "dracin-api", RepoName: "dracin-api", RepoURL: "file://" + dracinDir, DefaultBranch: "main", LocalPath: dracinDir, CloneStatus: "synced"},
		{ID: "proj_termapi", Name: "termapi", RepoName: "termapi", RepoURL: "file://" + termapiDir, DefaultBranch: "main", LocalPath: termapiDir, CloneStatus: "synced"},
		{ID: "proj_dojo", Name: "dojo", RepoName: "dojo", RepoURL: "file://" + dojoDir, DefaultBranch: "main", LocalPath: dojoDir, CloneStatus: "synced"},
	} {
		if err := store.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	s.projectSvc = project.NewService(store, nil, "", filepath.Join(root, "projects"))
	s.cfg.WorkspacesDir = filepath.Join(root, "task-workspaces")

	// 1. Internal Owner room task bound initially to dracin-api.
	internalRoom := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	internalTask, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", "msg_internal_cross", task.CreateTaskRequest{
		SourceRoomID:  internalRoom,
		ProjectID:     "proj_dracin",
		Title:         "Cross project magic link",
		Instructions:  "Fix Termapi using Dojo contract",
		AssignedAgent: "agent_lifecycle",
	})
	if err != nil {
		t.Fatal(err)
	}
	internalAtt, err := s.taskSvc.CreateAttempt(ctx, internalTask.ID, "owner", task.CreateAttemptRequest{RunnerID: "runner-1", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	_, _ = s.taskSvc.UpdateTask(ctx, internalTask.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	_, _ = s.taskSvc.UpdateAttemptStatus(ctx, internalAtt.ID, "runner-1", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	internalDetail, err := s.taskSvc.GetTaskDetail(ctx, internalTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	catalogPrompt := s.syncedProjectsCatalogPrompt(ctx, internalDetail)
	for _, want := range []string{"termapi", "dojo", "dracin-api", "cuan repo open"} {
		if !strings.Contains(catalogPrompt, want) {
			t.Fatalf("expected catalog prompt to contain %q, got:\n%s", want, catalogPrompt)
		}
	}

	wsContainer := filepath.Join(s.cfg.WorkspacesDir, internalTask.ID)
	if err := os.MkdirAll(wsContainer, 0755); err != nil {
		t.Fatal(err)
	}
	issueCtx := context.WithValue(ctx, taskAgentWorkspaceKey{}, wsContainer)
	_, _, internalToken, cleanup, err := s.issueTaskAgent(issueCtx, internalTask.ID, internalAtt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	router := chi.NewRouter()
	router.Get("/api/v1/task-agent/{id}/workspace/projects", s.handleTaskAgentWorkspaceProjects)
	router.Post("/api/v1/task-agent/{id}/workspace/projects/{projectRef}/open", s.handleTaskAgentWorkspaceProjectOpen)
	router.Post("/api/v1/task-agent/{id}/workspace/projects/{projectRef}/push", s.handleTaskAgentWorkspaceProjectPush)

	// List all synced projects.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects", nil)
	listReq.Header.Set("Authorization", "Bearer "+internalToken)
	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list workspace projects failed: %d %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Total    int `json:"total"`
		Projects []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Synced bool   `json:"synced"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || listResp.Total != 3 {
		t.Fatalf("expected 3 synced projects, got %d (%s) err=%v", listResp.Total, listRec.Body.String(), err)
	}

	// Open termapi on demand by name.
	openReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects/termapi/open", nil)
	openReq.Header.Set("Authorization", "Bearer "+internalToken)
	openRec := httptest.NewRecorder()
	router.ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusOK {
		t.Fatalf("open termapi failed: %d %s", openRec.Code, openRec.Body.String())
	}
	var openResp struct {
		Path       string `json:"path"`
		Slug       string `json:"slug"`
		BaseCommit string `json:"base_commit"`
		Reused     bool   `json:"reused"`
	}
	if err := json.Unmarshal(openRec.Body.Bytes(), &openResp); err != nil || openResp.Slug != "termapi" || openResp.BaseCommit != termapiBase || openResp.Reused {
		t.Fatalf("unexpected open termapi response: %+v (%s) err=%v", openResp, openRec.Body.String(), err)
	}

	// Reopen termapi is idempotent (reused: true).
	reopenReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects/termapi/open", nil)
	reopenReq.Header.Set("Authorization", "Bearer "+internalToken)
	reopenRec := httptest.NewRecorder()
	router.ServeHTTP(reopenRec, reopenReq)
	if reopenRec.Code != http.StatusOK {
		t.Fatalf("reopen termapi failed: %d %s", reopenRec.Code, reopenRec.Body.String())
	}
	if err := json.Unmarshal(reopenRec.Body.Bytes(), &openResp); err != nil || !openResp.Reused {
		t.Fatalf("expected reused=true on reopen, got %+v err=%v", openResp, err)
	}

	// Open dojo on demand and verify readable content inside container.
	dojoReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects/dojo/open", nil)
	dojoReq.Header.Set("Authorization", "Bearer "+internalToken)
	dojoRec := httptest.NewRecorder()
	router.ServeHTTP(dojoRec, dojoReq)
	if dojoRec.Code != http.StatusOK {
		t.Fatalf("open dojo failed: %d %s", dojoRec.Code, dojoRec.Body.String())
	}
	if raw, rErr := os.ReadFile(filepath.Join(wsContainer, "dojo", "magic-link.php")); rErr != nil || !strings.Contains(string(raw), "dojo magic link") {
		t.Fatalf("expected readable dojo contract inside container, got %q err=%v", string(raw), rErr)
	}

	// Edit & commit inside termapi subfolder, then verify cross-project push endpoint succeeds.
	termapiWorkDir := filepath.Join(wsContainer, "termapi")
	if err := os.WriteFile(filepath.Join(termapiWorkDir, "routes.php"), []byte("magic link enabled\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "routes.php"}, {"commit", "-m", "magic link"}} {
		cmd := exec.Command("git", append([]string{"-C", termapiWorkDir}, args...)...)
		if out, cErr := cmd.CombinedOutput(); cErr != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), cErr)
		}
	}
	pushReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects/termapi/push", strings.NewReader(`{"publish":true}`))
	pushReq.Header.Set("Authorization", "Bearer "+internalToken)
	pushRec := httptest.NewRecorder()
	router.ServeHTTP(pushRec, pushReq)
	if pushRec.Code != http.StatusOK {
		t.Fatalf("cross-project push termapi failed: %d %s", pushRec.Code, pushRec.Body.String())
	}

	// Mismatched explicit --path MUST return 409 instead of silently pushing a stale clone.
	wrongPath := filepath.Join(t.TempDir(), "other-checkout")
	badPushBody := `{"publish":true,"path":` + `"` + wrongPath + `"` + `}`
	badPushReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects/termapi/push", strings.NewReader(badPushBody))
	badPushReq.Header.Set("Authorization", "Bearer "+internalToken)
	badPushRec := httptest.NewRecorder()
	router.ServeHTTP(badPushRec, badPushReq)
	if badPushRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for mismatched --path, got %d %s", badPushRec.Code, badPushRec.Body.String())
	}

	// Matching explicit --path succeeds.
	okPathBody := `{"publish":true,"path":` + `"` + termapiWorkDir + `"` + `}`
	okPushReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+internalTask.ID+"/workspace/projects/termapi/push", strings.NewReader(okPathBody))
	okPushReq.Header.Set("Authorization", "Bearer "+internalToken)
	okPushRec := httptest.NewRecorder()
	router.ServeHTTP(okPushRec, okPushReq)
	if okPushRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for matching --path, got %d %s", okPushRec.Code, okPushRec.Body.String())
	}

	// 2. Customer/visitor room MUST be blocked with 403 and receive NO catalog prompt.
	customerRoom := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_dracin",
		Title:     "Customer Support",
		Topic:     "customer:visitor-123",
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, customerRoom); err != nil {
		t.Fatal(err)
	}
	custTask, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", "msg_cust_1", task.CreateTaskRequest{
		SourceRoomID:  customerRoom.ID,
		ProjectID:     "proj_dracin",
		Title:         "Customer issue",
		Instructions:  "Investigate customer report",
		AssignedAgent: "agent_lifecycle",
	})
	if err != nil {
		t.Fatal(err)
	}
	custAtt, err := s.taskSvc.CreateAttempt(ctx, custTask.ID, "owner", task.CreateAttemptRequest{RunnerID: "runner-1", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.taskSvc.UpdateTask(ctx, custTask.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	_, _ = s.taskSvc.UpdateAttemptStatus(ctx, custAtt.ID, "runner-1", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	custDetail, err := s.taskSvc.GetTaskDetail(ctx, custTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.syncedProjectsCatalogPrompt(ctx, custDetail); got != "" {
		t.Fatalf("customer room task must NOT receive cross-project catalog, got: %q", got)
	}
	_, _, custToken, custCleanup, err := s.issueTaskAgent(ctx, custTask.ID, custAtt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer custCleanup()

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/task-agent/" + custTask.ID + "/workspace/projects"},
		{http.MethodPost, "/api/v1/task-agent/" + custTask.ID + "/workspace/projects/termapi/open"},
		{http.MethodPost, "/api/v1/task-agent/" + custTask.ID + "/workspace/projects/termapi/push"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+custToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for customer room %s %s, got %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
