package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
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
	if len(payload.Resources) != 2 {
		t.Fatalf("project and shared credential metadata should be discoverable: %+v", payload.Resources)
	}
	item := payload.Resources[0]
	if item.Category != "secret" || item.Name != "PROJECT_TOKEN" || item.AccessMode != "pull" || !item.Authorized {
		t.Fatalf("ordinary project-local credential should default to pull metadata: %+v", item)
	}
	if strings.Contains(response.Body.String(), "encrypted:v1:") || strings.Contains(response.Body.String(), "fixture-secret-value") || strings.Contains(response.Body.String(), "fixture-shared-secret") {
		t.Fatal("resource search returned protected credential material")
	}
	shared := payload.Resources[1]
	if shared.Name != "OWNER_SHARED_SENTINEL" || shared.Scope != "shared" || shared.AccessMode != "pull" || !shared.Authorized {
		t.Fatalf("shared credential stored by Owner should default to pull metadata without leaking value: %+v", shared)
	}
}

func TestResourceSecretLeaseIsServerSideAndRevokedImmediately(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	const key = "LEASE_FIXTURE_KEY"
	const fixtureValue = "fixture-lease-value-never-return"
	if _, err := s.projectSvc.ImportEnvironmentSecret(ctx, "default", key, fixtureValue); err != nil {
		t.Fatal(err)
	}
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "secret:"+key, "approval"); err != nil {
		t.Fatal(err)
	}
	const taskID = "task_resource_lease_fixture"
	if _, _, err := s.projectSvc.GrantResourceAccess(ctx, "default", "secret:"+key, "task", taskID, "owner", 0); err != nil {
		t.Fatal(err)
	}
	projectResponse, err := s.projectSvc.Get(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	settings := project.SettingsFromMetadata(projectResponse.Metadata)
	leases := &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}}
	resolved, err := s.resolveResourceSecretReferences(ctx, settings, "default", taskID, map[string]any{"token": map[string]any{"$cuan_secret": "secret:" + key}}, leases)
	if err != nil {
		t.Fatalf("approved broker invocation could not lease credential: %v", err)
	}
	encoded, _ := json.Marshal(resolved)
	if strings.Contains(string(encoded), fixtureValue) || leases.byKey[key] != fixtureValue || len(leases.byMarker) != 1 {
		t.Fatal("approved credential did not stay behind an opaque server-side lease marker")
	}
	if strings.Contains(redactResourceSecretValues(`{"echo":"`+fixtureValue+`"}`, leases.byKey), fixtureValue) {
		t.Fatal("provider response redaction left leased credential material visible")
	}
	if _, err := s.projectSvc.RevokeResourceAccess(ctx, "default", "secret:"+key, "owner"); err != nil {
		t.Fatal(err)
	}
	latest, err := s.projectSvc.Get(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.resolveResourceSecretReferences(ctx, project.SettingsFromMetadata(latest.Metadata), "default", taskID, map[string]any{"token": map[string]any{"$cuan_secret": "secret:" + key}}, &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}})
	if err == nil {
		t.Fatal("revoked secret grant still allowed a new lease")
	}
	for _, value := range []string{fixtureValue, "secret:" + key} {
		if strings.Contains(err.Error(), value) {
			t.Fatal("lease error exposed credential details")
		}
	}

	const sharedKey = "LEASE_FIXTURE_SHARED_KEY"
	const sharedValue = "fixture-shared-lease-never-return"
	if err := s.projectSvc.UpsertSharedEnvironmentSecrets(ctx, map[string]string{sharedKey: sharedValue}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "secret:"+sharedKey, "approval"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.projectSvc.GrantResourceAccess(ctx, "default", "secret:"+sharedKey, "task", taskID, "owner", 0); err != nil {
		t.Fatal(err)
	}
	latest, err = s.projectSvc.Get(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	sharedLeases := &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}}
	resolved, err = s.resolveResourceSecretReferences(ctx, project.SettingsFromMetadata(latest.Metadata), "default", taskID, map[string]any{"token": map[string]any{"$cuan_secret": "secret:" + sharedKey}}, sharedLeases)
	if err != nil {
		t.Fatalf("approved shared credential could not be leased: %v", err)
	}
	encoded, _ = json.Marshal(resolved)
	if strings.Contains(string(encoded), sharedValue) || sharedLeases.byKey[sharedKey] != sharedValue || len(sharedLeases.byMarker) != 1 {
		t.Fatal("shared credential escaped its server-side lease")
	}
}

func TestResourceBrokerContextGrantRevokeAndAudit(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	if err := s.projectSvc.UpsertSharedEnvironmentSecrets(ctx, map[string]string{"CF_API_TOKEN": "fixture-cf-never-expose"}); err != nil {
		t.Fatal(err)
	}
	p, err := s.projectSvc.Store().GetProject(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	p.Metadata = json.RawMessage(`{"cuan_settings":{"goal":"Ship clean releases","instructions":"Prefer calm UI.","environment":"PROJECT_API_KEY=fixture-proj-key"}}`)
	if err := s.projectSvc.Store().UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{ProjectID: "default", Title: "Broker grant test", Instructions: "Read context safely.", AssignedAgent: "agent_cuan"})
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

	// An approval-gated document request must be denied before filesystem
	// lookup, so a missing path cannot reveal whether a document exists.
	const gatedDocID = "context:doc:private/missing.md"
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", gatedDocID, "approval"); err != nil {
		t.Fatal(err)
	}
	gatedDocReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"`+gatedDocID+`"}`))
	gatedDocReq.Header.Set("Authorization", "Bearer "+token)
	gatedDocResp := httptest.NewRecorder()
	s.Router().ServeHTTP(gatedDocResp, gatedDocReq)
	if gatedDocResp.Code != http.StatusForbidden {
		t.Fatalf("expected approval-gated document read to be denied before filesystem lookup, got %d body=%s", gatedDocResp.Code, gatedDocResp.Body.String())
	}

	// Project instructions are discoverable and readable on demand.
	readReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"context:project:instructions"}`))
	readReq.Header.Set("Authorization", "Bearer "+token)
	readResp := httptest.NewRecorder()
	s.Router().ServeHTTP(readResp, readReq)
	if readResp.Code != http.StatusOK || !strings.Contains(readResp.Body.String(), "Ship clean releases") {
		t.Fatalf("expected project instructions read 200, got %d body=%s", readResp.Code, readResp.Body.String())
	}

	// Owner sets approval mode on instructions -> read denied until granted.
	if _, err := s.projectSvc.SetResourceAccessMode(ctx, "default", "context:project:instructions", "approval"); err != nil {
		t.Fatal(err)
	}
	deniedReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"context:project:instructions"}`))
	deniedReq.Header.Set("Authorization", "Bearer "+token)
	deniedResp := httptest.NewRecorder()
	s.Router().ServeHTTP(deniedResp, deniedReq)
	if deniedResp.Code != http.StatusForbidden {
		t.Fatalf("expected approval-gated read 403, got %d body=%s", deniedResp.Code, deniedResp.Body.String())
	}

	// Grant scoped to this task -> read allowed, grant status visible.
	if _, _, err := s.projectSvc.GrantResourceAccess(ctx, "default", "context:project:instructions", "task", created.ID, "owner", 0); err != nil {
		t.Fatal(err)
	}
	grantStatusReq := httptest.NewRequest(http.MethodGet, "/api/v1/task-agent/"+created.ID+"/resources/grants", nil)
	grantStatusReq.Header.Set("Authorization", "Bearer "+token)
	grantStatusResp := httptest.NewRecorder()
	s.Router().ServeHTTP(grantStatusResp, grantStatusReq)
	if grantStatusResp.Code != http.StatusOK || !strings.Contains(grantStatusResp.Body.String(), `"status":"approved"`) {
		t.Fatalf("expected approved grant status, got %d body=%s", grantStatusResp.Code, grantStatusResp.Body.String())
	}
	allowedReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"context:project:instructions"}`))
	allowedReq.Header.Set("Authorization", "Bearer "+token)
	allowedResp := httptest.NewRecorder()
	s.Router().ServeHTTP(allowedResp, allowedReq)
	if allowedResp.Code != http.StatusOK {
		t.Fatalf("expected granted read 200, got %d body=%s", allowedResp.Code, allowedResp.Body.String())
	}

	// Revoke takes effect immediately on the very next read.
	if _, err := s.projectSvc.RevokeResourceAccess(ctx, "default", "context:project:instructions", "owner"); err != nil {
		t.Fatal(err)
	}
	revokedReq := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/resources/read", strings.NewReader(`{"id":"context:project:instructions"}`))
	revokedReq.Header.Set("Authorization", "Bearer "+token)
	revokedResp := httptest.NewRecorder()
	s.Router().ServeHTTP(revokedResp, revokedReq)
	if revokedResp.Code != http.StatusForbidden {
		t.Fatalf("expected immediate revoked read 403, got %d body=%s", revokedResp.Code, revokedResp.Body.String())
	}

	// Owner catalog includes shared CF_API_TOKEN metadata flagged high risk,
	// prompt inventory byte counts, and zero secret values.
	latest, err := s.projectSvc.Get(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	catalog, inv := s.projectResourceCatalogWithInventory(ctx, "default", latest.Metadata)
	if inv.InstructionsBytes == 0 {
		t.Fatalf("expected non-zero instructions prompt inventory, got %+v", inv)
	}
	foundCF := false
	for _, item := range catalog {
		if item.ID == "secret:CF_API_TOKEN" {
			foundCF = true
			if item.Scope != "shared" || item.RiskLevel != "high" || item.AccessMode != "pull" {
				t.Fatalf("unexpected CF_API_TOKEN metadata: %+v", item)
			}
		}
	}
	if !foundCF {
		t.Fatalf("expected shared CF_API_TOKEN metadata in owner catalog, got %+v", catalog)
	}
	events := listResourceAuditEvents("default", "context:project:instructions", 10)
	if len(events) == 0 {
		t.Fatal("expected structured audit events for project instructions")
	}
	rawAudit, _ := json.Marshal(events)
	if strings.Contains(string(rawAudit), "fixture-cf-never-expose") || strings.Contains(string(rawAudit), "fixture-proj-key") {
		t.Fatal("audit events leaked secret material")
	}
}

func TestPhase5TelemetryAndProjectDocsDiscovery(t *testing.T) {
	dir := t.TempDir()
	docsDir := dir + "/docs"
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docsDir+"/guide.md", []byte("# Guide\nOn-demand content"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDocs := filepath.Join(dir, "outside-docs")
	if err := os.MkdirAll(outsideDocs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDocs, "guide.md"), []byte("outside-docs"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDocs, filepath.Join(docsDir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/secret.txt", []byte("outside-docs"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docsDir+"/.hidden.md", []byte("hidden"), 0o600); err != nil {
		t.Fatal(err)
	}

	docs := listProjectDocResources(dir, project.Settings{}, "task_1", time.Now().UTC())
	if len(docs) != 1 || docs[0].ID != "context:doc:guide.md" || docs[0].AccessMode != "pull" {
		t.Fatalf("expected only guide.md doc resource, got %+v", docs)
	}
	if content, ok := readProjectDocResource(dir, "guide.md"); !ok || !strings.Contains(content, "On-demand content") {
		t.Fatalf("expected safe doc read, got ok=%v content=%q", ok, content)
	}
	for _, bad := range []string{"../secret.txt", "/etc/passwd", ".hidden.md", "guide.sh", "linked/guide.md"} {
		if _, ok := readProjectDocResource(dir, bad); ok {
			t.Fatalf("expected traversal/invalid doc path %q to be rejected", bad)
		}
	}

	tel := computePhase5Telemetry([]taskResource{
		{ID: "secret:CF_API_TOKEN", Category: "secret", Scope: "shared", AccessMode: "approval"},
		{ID: "secret:APP_KEY", Category: "secret", Scope: "project", AccessMode: "pull"},
		{ID: "tool:cli:cuan", Category: "tool", Scope: "global", AccessMode: "auto", LegacyCompatibility: true},
		{ID: "context:doc:guide.md", Category: "context", Scope: "project", AccessMode: "pull"},
	}, 4)
	if tel.TotalResources != 4 || tel.PullOrApprovalCount != 3 || tel.LegacyAutoCount != 1 {
		t.Fatalf("unexpected telemetry counts: %+v", tel)
	}
	if tel.SecretKeysTotal != 2 || tel.SecretKeysProtected != 2 || tel.SharedKeysIsolated != 1 || !tel.DecommissionReady {
		t.Fatalf("unexpected secret telemetry: %+v", tel)
	}
	if tel.PullCoveragePercent != 75 || tel.AuditEventsCount != 4 {
		t.Fatalf("unexpected coverage/audit telemetry: %+v", tel)
	}
}
