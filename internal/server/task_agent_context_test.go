package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestBoundTaskReadPreservesGuidanceWithoutEnvironmentSnapshot(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	const privateValue = "private-project-fixture-value"
	raw, _ := json.Marshal(map[string]any{"cuan_settings": project.Settings{Goal: "Original product goal", Instructions: "Preserve original acceptance", Environment: "PASSWORD=" + privateValue}})
	original := project.SnapshotProjectGuidance("Approved task. Do not deploy.", &project.ProjectResponse{ID: "project", Metadata: raw})
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{Title: "Context fixture", Instructions: original})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	s.taskSvc.UpdateAttemptStatus(ctx, a.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, token, cleanup, err := s.issueTaskAgent(ctx, created.ID, a.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	req := httptest.NewRequest("GET", "/api/v1/task-agent/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal("bound task read failed", w.Code)
	}
	for _, forbidden := range []string{privateValue, "PASSWORD=", "cuan-project-context"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatal("bound task response exposed environment snapshot")
		}
	}
	for _, required := range []string{"Approved task.", "Do not deploy.", "Original product goal", "Preserve original acceptance"} {
		if !strings.Contains(w.Body.String(), required) {
			t.Fatal("bound task response lost guidance", required)
		}
	}
	saved, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || saved.Instructions != created.Instructions || strings.Contains(saved.Instructions, privateValue) {
		t.Fatal("canonical task instructions must preserve scope without project secrets")
	}
}

func TestOwnerTaskDetailOmitsProjectGuidanceSnapshot(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	const privateValue = "owner-api-private-fixture-value"
	instructions := "Approved request: inspect the saved task.\n\nProject guidance snapshot:\n```cuan-project-context\n{\"project_id\":\"project\",\"environment\":\"CUAN_VPS_PASSWORD=" + privateValue + "\"}\n```"
	if err := store.CreateTask(ctx, &task.Task{
		ID: "legacy-task-detail", ProjectID: "project", Title: "Legacy task detail",
		Instructions: instructions, Status: task.TaskStatusBacklog, Priority: "normal",
	}); err != nil {
		t.Fatal(err)
	}
	s := &Server{taskSvc: task.NewService(store, nil)}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/legacy-task-detail", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "legacy-task-detail")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	s.handleGetTask(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("GET task detail status = %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	for _, forbidden := range []string{privateValue, "CUAN_VPS_PASSWORD", "cuan-project-context", "Project guidance snapshot"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("Owner task detail exposed private project snapshot marker %q", forbidden)
		}
	}
	if !strings.Contains(body, "Approved request: inspect the saved task.") {
		t.Fatal("Owner task detail omitted the approved request")
	}
	stored, err := store.GetTask(ctx, "legacy-task-detail")
	if err != nil || stored.Instructions != instructions {
		t.Fatal("Owner task read must not mutate canonical task instructions")
	}
}
