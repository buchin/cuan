package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/task"
)

func TestTaskAgentResourceReadNeverReturnsCredentialValues(t *testing.T) {
	var audit bytes.Buffer
	previousLog := log.Writer()
	log.SetOutput(&audit)
	t.Cleanup(func() { log.SetOutput(previousLog) })
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "default", Title: "Broker read test", Instructions: "Read a resource safely.", AssignedAgent: "agent_cuan"})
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
	request := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"secret:CF_API_TOKEN"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	s.Router().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), "CF_API_TOKEN=") {
		t.Fatalf("credential read status=%d body=%s; want a redacted 403", response.Code, response.Body.String())
	}
	const unknownMarker = "fixture-secret-marker-DO_NOT_LOG"
	unknownRequest := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"`+unknownMarker+`"}`))
	unknownRequest.Header.Set("Authorization", "Bearer "+token)
	unknownResponse := httptest.NewRecorder()
	s.Router().ServeHTTP(unknownResponse, unknownRequest)
	if unknownResponse.Code != http.StatusNotFound {
		t.Fatalf("unknown resource status=%d body=%s; want 404", unknownResponse.Code, unknownResponse.Body.String())
	}
	for _, field := range []string{`"task_id":"` + created.ID + `"`, `"project_id":"default"`, `"category":"secret"`, `"decision":"deny"`} {
		if !strings.Contains(audit.String(), field) {
			t.Fatalf("structured resource audit omitted %s: %s", field, audit.String())
		}
	}
	if strings.Contains(audit.String(), "secret-value") {
		t.Fatal("resource audit included a secret value")
	}
	if strings.Contains(audit.String(), unknownMarker) {
		t.Fatal("resource audit included an untrusted unknown resource ID")
	}
	categoryRequest := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/resources/search?category="+unknownMarker, nil)
	categoryRequest.Header.Set("Authorization", "Bearer "+token)
	categoryResponse := httptest.NewRecorder()
	s.Router().ServeHTTP(categoryResponse, categoryRequest)
	if categoryResponse.Code != http.StatusBadRequest || strings.Contains(audit.String(), unknownMarker) {
		t.Fatalf("unknown category status=%d or untrusted category reached audit: body=%s audit=%s", categoryResponse.Code, categoryResponse.Body.String(), audit.String())
	}
}

func TestTaskAgentResourceSearchReturnsOnlyMetadata(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	if err := s.projectSvc.UpsertSharedEnvironmentSecrets(ctx, map[string]string{"OWNER_SHARED_SENTINEL": "fixture-shared-secret"}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "default", Title: "Broker search test", Instructions: "Find resources.", AssignedAgent: "agent_cuan"})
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
	// Add a credential after the task grant/session already exists. Search must
	// read the current project catalog instead of a start-time snapshot.
	p, err := s.projectSvc.Store().GetProject(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	p.Metadata = json.RawMessage(`{"cuan_settings":{"environment":"PROJECT_TOKEN=fixture-secret-value"}}`)
	if err := s.projectSvc.Store().UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/resources/search?category=secret", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	s.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("resource search status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Resources []taskResource `json:"resources"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Resources) != 1 {
		t.Fatalf("project credential metadata not discoverable: %+v", payload.Resources)
	}
	item := payload.Resources[0]
	if item.Category != "secret" || item.Name != "PROJECT_TOKEN" || item.AccessMode != "approval" || item.Authorized {
		t.Fatalf("credential discovery must remain approval-gated metadata: %+v", item)
	}
	if strings.Contains(response.Body.String(), "encrypted:v1:") || strings.Contains(response.Body.String(), "fixture-secret-value") || strings.Contains(response.Body.String(), "OWNER_SHARED_SENTINEL") || strings.Contains(response.Body.String(), "fixture-shared-secret") {
		t.Fatal("resource search returned protected credential material")
	}
}
