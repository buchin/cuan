package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

func TestGetTaskRefreshStateReturnsCompactTaskRevision(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	if err := store.CreateTask(ctx, &task.Task{ID: "refresh-task", Status: task.TaskStatusDoing, UpdatedAt: time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: "refresh-attempt", TaskID: "refresh-task", AttemptNumber: 1, Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateActivity(ctx, &task.TaskActivity{ID: "refresh-activity", TaskID: "refresh-task", Message: "A long message that should not be included in the refresh response"}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/v1/tasks/refresh-task/refresh-state", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", "refresh-task")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
	response := httptest.NewRecorder()
	(&Server{taskSvc: task.NewService(store, nil)}).handleGetTaskRefreshState(response, req)

	if response.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", response.Code, response.Body.String())
	}
	var state task.TaskRefreshState
	if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.TaskID != "refresh-task" || state.LatestAttemptID != "refresh-attempt" || state.LatestAttemptStatus != task.AttemptStatusRunning || state.ActivityCount != 1 {
		t.Fatalf("unexpected refresh response: %#v", state)
	}
	if response.Body.Len() >= 300 || response.Body.String() == "" {
		t.Fatalf("refresh response should stay compact, got %d bytes", response.Body.Len())
	}
}

func TestGetTaskRefreshStateReportsMissingTask(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/v1/tasks/missing/refresh-state", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", "missing")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
	response := httptest.NewRecorder()
	(&Server{taskSvc: task.NewService(task.NewMemoryStore(), nil)}).handleGetTaskRefreshState(response, req)
	if response.Code != 404 {
		t.Fatalf("expected 404, got %d: %s", response.Code, response.Body.String())
	}
}
