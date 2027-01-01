package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func TestTaskAgentUpdateDeploymentConfig(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	store := project.NewMemoryStore()
	for _, p := range []*project.Project{
		{ID: "proj_termapi", Name: "termapi", RepoName: "termapi", RepoURL: "https://github.com/imdojo/termapi", DefaultBranch: "main", CloneStatus: "synced"},
		{ID: "proj_other", Name: "dojo", RepoName: "dojo", RepoURL: "https://github.com/buchin/dojo", DefaultBranch: "main", CloneStatus: "synced"},
	} {
		if err := store.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	s.projectSvc = project.NewService(store, nil, "fixture-secret", t.TempDir())

	internalRoom := s.resolveConversationContext(ctx, "agent_lifecycle", "").RoomID
	customerRoom := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_termapi",
		Title:     "Customer chat",
		Topic:     "customer:visitor-1",
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, customerRoom); err != nil {
		t.Fatal(err)
	}

	router := chi.NewRouter()
	router.Post("/api/v1/task-agent/{id}/deployment-config", s.handleTaskAgentUpdateDeploymentConfig)

	issue := func(msgID, roomID, projectID, category, instructions string) (string, string, func()) {
		t.Helper()
		tk, err := s.taskSvc.CreateTaskFromMessage(ctx, "owner", msgID, task.CreateTaskRequest{
			SourceRoomID:      roomID,
			ProjectID:         projectID,
			Title:             "Deploy config test",
			ExecutionCategory: category,
			Instructions:      instructions,
			AssignedAgent:     "agent_lifecycle",
		})
		if err != nil {
			t.Fatal(err)
		}
		att, err := s.taskSvc.CreateAttempt(ctx, tk.ID, "owner", task.CreateAttemptRequest{RunnerID: "runner-1", AgentName: "agent_lifecycle"})
		if err != nil {
			t.Fatal(err)
		}
		doing := task.TaskStatusDoing
		_, _ = s.taskSvc.UpdateTask(ctx, tk.ID, "owner", task.UpdateTaskRequest{Status: &doing})
		_, _ = s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner-1", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
		_, _, tok, cleanup, err := s.issueTaskAgent(ctx, tk.ID, att.ID, "agent_lifecycle")
		if err != nil {
			t.Fatal(err)
		}
		return tk.ID, tok, cleanup
	}

	post := func(taskID, token string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+taskID+"/deployment-config", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Authorized ops task may update its bound project's deployment config.
	opsID, opsTok, opsCleanup := issue("msg_ops_deploycfg", internalRoom, "proj_termapi", task.ExecutionCategoryOps,
		"Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nConnect Termapi deploy pipeline.")
	defer opsCleanup()
	rec := post(opsID, opsTok, map[string]any{
		"project_id":    "proj_termapi",
		"auto_deploy":   true,
		"deploy_branch": "main",
		"deploy_script": "./scripts/deploy.sh",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized ops task, got %d: %s", rec.Code, rec.Body.String())
	}
	var opsResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &opsResp); err != nil {
		t.Fatal(err)
	}
	if opsResp["live_deploy_connected"] != true || opsResp["auto_deploy"] != true || opsResp["deploy_script_set"] != true {
		t.Fatalf("expected canonical active deploy response fields, got: %+v", opsResp)
	}
	saved, err := s.projectSvc.Get(ctx, "proj_termapi")
	if err != nil {
		t.Fatal(err)
	}
	settings := project.SettingsFromMetadata(saved.Metadata)
	if !settings.IsAutoDeployEnabled() || settings.DeployBranch != "main" || settings.DeployScript != "./scripts/deploy.sh" {
		t.Fatalf("deployment settings not saved properly: %+v", settings)
	}

	// 1b. Setting auto_deploy=true without any deploy_script reports canonical false + warning.
	warnRec := post(opsID, opsTok, map[string]any{
		"project_id":    "proj_termapi",
		"auto_deploy":   true,
		"deploy_branch": "main",
		"deploy_script": "",
	})
	if warnRec.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing deploy script, got %d: %s", warnRec.Code, warnRec.Body.String())
	}
	var warnResp map[string]any
	if err := json.Unmarshal(warnRec.Body.Bytes(), &warnResp); err != nil {
		t.Fatal(err)
	}
	if warnResp["auto_deploy"] != false || warnResp["live_deploy_connected"] != false || warnResp["direct_push_to_default"] != true || warnResp["warning"] == nil {
		t.Fatalf("expected honest inactive auto_deploy + warning without deploy_script, got: %+v", warnResp)
	}

	// 2. Bound task may NOT update another project's deployment config.
	if rec := post(opsID, opsTok, map[string]any{"project_id": "proj_other", "deploy_branch": "main"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-project update, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Task with deny_deploy=true (allow_deploy=false) is strictly denied.
	noDepID, noDepTok, noDepCleanup := issue("msg_nodep", internalRoom, "proj_termapi", task.ExecutionCategoryCode,
		"Publication policy contract: allow_push=true allow_deploy=false read_only_repository=false\nCode only.")
	defer noDepCleanup()
	if rec := post(noDepID, noDepTok, map[string]any{"deploy_script": "./bad.sh"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when allow_deploy=false, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Read-only task is strictly denied.
	roID, roTok, roCleanup := issue("msg_ro", internalRoom, "proj_termapi", task.ExecutionCategoryReadOnly,
		"Publication policy contract: allow_push=false allow_deploy=false read_only_repository=true\nAudit only.")
	defer roCleanup()
	if rec := post(roID, roTok, map[string]any{"deploy_script": "./bad.sh"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only task, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Customer-scoped room task is strictly denied.
	custID, custTok, custCleanup := issue("msg_cust", customerRoom.ID, "proj_termapi", task.ExecutionCategoryOps,
		"Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nCustomer request.")
	defer custCleanup()
	if rec := post(custID, custTok, map[string]any{"deploy_script": "./bad.sh"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for customer task, got %d: %s", rec.Code, rec.Body.String())
	}
}
