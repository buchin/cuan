package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/observability"
	"github.com/buchin/cuan/internal/task"
)

// Production 2026-12-14: bound workers whose approved scope starts with an
// inventory check (duplicate active goal, previous phase status) reported
// blocked forever because list_tasks/get_task/list_projects/get_project
// hard-rejected bound sessions. The capability grant now doubles as a
// scoped read credential: same-project compact reads allowed, everything
// outside the bound task's projects denied, instructions never exposed.
func TestTaskAgentScopedReadsStayInsideBoundProject(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	projA, err := s.projectSvc.CreateManagedWorkspace(ctx, "proj_aaaa1111bbbb2222cccc3333dddd4444", "Alpha Project")
	if err != nil {
		t.Fatal(err)
	}
	projB, err := s.projectSvc.CreateManagedWorkspace(ctx, "proj_99998888777766665555444433332222", "Beta Project")
	if err != nil {
		t.Fatal(err)
	}
	serverA, serverB := "srv_alpha", "srv_beta"
	s.scriptDeployRepo = cuanDB.NewMemoryScriptDeploymentRepository()
	for _, dep := range []*cuanDB.ScriptDeployment{
		{ID: "script_alpha", ProjectID: projA.ID, ServerID: &serverA},
		{ID: "script_beta", ProjectID: projB.ID, ServerID: &serverB},
	} {
		if err := s.scriptDeployRepo.CreateDeployment(ctx, dep); err != nil {
			t.Fatal(err)
		}
	}
	serverMetrics := cuanDB.NewMemoryObservabilityRepository()
	metricA := &cuanDB.ServerMetric{ID: "metric_alpha", ServerID: &serverA, CPUPercent: 12.5, MemoryUsedMB: 512, MemoryTotalMB: 2048, DiskUsedGB: 10, DiskTotalGB: 40}
	metricB := &cuanDB.ServerMetric{ID: "metric_beta", ServerID: &serverB, CPUPercent: 92, MemoryUsedMB: 1900, MemoryTotalMB: 2048, DiskUsedGB: 39, DiskTotalGB: 40}
	if err := serverMetrics.RecordServerMetric(ctx, metricA); err != nil {
		t.Fatal(err)
	}
	if err := serverMetrics.RecordServerMetric(ctx, metricB); err != nil {
		t.Fatal(err)
	}
	s.obsMetricsCollector = observability.NewMetricsCollector(serverMetrics)
	mkTask := func(projectID, title, instructions string) task.Task {
		t.Helper()
		created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
			ProjectID: projectID, Title: title, Instructions: instructions,
		})
		if err != nil {
			t.Fatal(err)
		}
		return *created
	}
	bound := mkTask(projA.ID, "Bound phase one", "bound-secret-instructions")
	sibling := mkTask(projA.ID, "Sibling phase two", "sibling-secret-instructions")
	longNote := strings.Repeat("evidence-", 200)
	note := longNote
	s.taskSvc.UpdateTask(ctx, sibling.ID, "owner", task.UpdateTaskRequest{CompleteNote: &note, Summary: &note})
	other := mkTask(projB.ID, "Other project task", "other-secret-instructions")

	a, err := s.taskSvc.CreateAttempt(ctx, bound.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	s.taskSvc.UpdateTask(ctx, bound.ID, "owner", task.UpdateTaskRequest{Status: &doing})
	s.taskSvc.UpdateAttemptStatus(ctx, a.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning})
	_, _, token, cleanup, err := s.issueTaskAgent(ctx, bound.ID, a.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	liveSHA := "0123456789abcdef0123456789abcdef01234567"
	s.cfg.CommitSHA = liveSHA
	s.cfg.SourceRepository = "buchin/cuan"
	if storedProjA, err := s.projectSvc.Store().GetProject(ctx, projA.ID); err != nil {
		t.Fatal(err)
	} else {
		storedProjA.RepoURL = "https://github.com/buchin/cuan"
		if err := s.projectSvc.Store().UpdateProject(ctx, storedProjA); err != nil {
			t.Fatal(err)
		}
	}

	get := func(path, credential string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w
	}
	base := "/api/v1/task-agent/" + bound.ID

	// Same-project list works, compact, and never leaks instructions.
	w := get(base+"/reads/tasks", token)
	if w.Code != http.StatusOK {
		t.Fatalf("scoped task list rejected: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, bound.ID) || !strings.Contains(body, sibling.ID) {
		t.Fatal("scoped task list missing bound-project tasks", body)
	}
	if strings.Contains(body, other.ID) || strings.Contains(body, "other-secret-instructions") {
		t.Fatal("scoped task list leaked another project", body)
	}
	if strings.Contains(body, "sibling-secret-instructions") || strings.Contains(body, `"instructions"`) {
		t.Fatal("scoped task list leaked sibling instructions", body)
	}
	var listResp struct {
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
		Scope                string `json:"scope"`
		LiveReleaseCommitSHA string `json:"live_release_commit_sha"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Scope != "bound_project" || len(listResp.Tasks) != 2 || listResp.LiveReleaseCommitSHA != liveSHA {
		t.Fatalf("scoped list lost scope or live SHA: %+v", listResp)
	}

	metricsPath := base + "/reads/server-metrics?project_id=" + url.QueryEscape(projA.ID)
	metricsResp := get(metricsPath, token)
	if metricsResp.Code != http.StatusOK {
		t.Fatalf("bound project server metrics rejected: %d %s", metricsResp.Code, metricsResp.Body.String())
	}
	if !strings.Contains(metricsResp.Body.String(), `"server_id":"srv_alpha"`) || !strings.Contains(metricsResp.Body.String(), `"cpu_percent":12.5`) || strings.Contains(metricsResp.Body.String(), "srv_beta") {
		t.Fatalf("project server metrics leaked or lost its bound server data: %s", metricsResp.Body.String())
	}
	if siblingMetrics := get(base+"/reads/server-metrics?project_id="+url.QueryEscape(projB.ID), token); siblingMetrics.Code != http.StatusOK || !strings.Contains(siblingMetrics.Body.String(), `"server_id":"srv_beta"`) {
		t.Fatalf("workspace sibling server metrics should be readable: %d %s", siblingMetrics.Code, siblingMetrics.Body.String())
	}

	// Cross-project task reads return compact non-secret metadata in the Owner
	// workspace (1 kantor) by ID or name, without leaking sibling instructions.
	if w := get(base+"/reads/tasks?project_id="+projB.ID, token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), other.ID) {
		t.Fatalf("workspace sibling list by ID: %d %s", w.Code, w.Body.String())
	}
	if w := get(base+"/reads/tasks?project_id="+url.QueryEscape(projB.Name), token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), other.ID) {
		t.Fatalf("workspace sibling list by name: %d %s", w.Code, w.Body.String())
	}
	w = get(base+"/reads/tasks?project_id=Alpha+Project", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), sibling.ID) {
		t.Fatalf("bound project by name: %d %s", w.Code, w.Body.String())
	}
	if w := get(base+"/reads/tasks/"+other.ID, token); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "secret-instructions") {
		t.Fatalf("workspace sibling get_task: %d %s", w.Code, w.Body.String())
	}

	// Same-project detail returns a bounded complete-note preview only.
	w = get(base+"/reads/tasks/"+sibling.ID, token)
	if w.Code != http.StatusOK {
		t.Fatalf("same-project get_task: %d %s", w.Code, w.Body.String())
	}
	var detailResp struct {
		CompleteNotePreview string `json:"complete_note_preview"`
		Task                struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detailResp); err != nil {
		t.Fatal(err)
	}
	if detailResp.Task.ID != sibling.ID || len([]rune(detailResp.CompleteNotePreview)) > 601 {
		// 600 runes of preview plus the truncation ellipsis.
		t.Fatalf("detail preview not bounded: %+v", detailResp.Task)
	}
	if strings.Contains(w.Body.String(), "sibling-secret-instructions") {
		t.Fatal("detail leaked sibling instructions", w.Body.String())
	}

	// Projects: compact non-secret metadata across the Owner workspace (1 kantor), by ID or name.
	w = get(base+"/reads/projects", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), projA.ID) || !strings.Contains(w.Body.String(), projB.ID) {
		t.Fatalf("workspace project list: %d %s", w.Code, w.Body.String())
	}
	if w := get(base+"/reads/projects/"+projB.ID, token); w.Code != http.StatusOK {
		t.Fatalf("sibling workspace get_project: %d %s", w.Code, w.Body.String())
	}
	if w := get(base+"/reads/projects/"+projA.ID, token); w.Code != http.StatusOK {
		t.Fatalf("bound get_project: %d %s", w.Code, w.Body.String())
	}
	if w := get(base+"/reads/projects/Alpha%20Project", token); w.Code != http.StatusOK {
		t.Fatalf("bound get_project by name: %d %s", w.Code, w.Body.String())
	}

	// The bound task's own GET carries the running server's release SHA so
	// a worker can prove live state without guessing from its checkout.
	w = get(base, token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"live_release_commit_sha":"`+liveSHA+`"`) {
		t.Fatalf("get_current_task live SHA: %d %s", w.Code, w.Body.String())
	}

	// Deployments: bound-project history only, no step logs, no secrets.
	if s.projectDeploymentRepo == nil {
		s.projectDeploymentRepo = cuanDB.NewMemoryProjectDeploymentRepository()
	}
	depA := &cuanDB.ProjectDeployment{
		ID: "dep_alpha1", ProjectID: projA.ID, CommitSHA: liveSHA,
		Status: cuanDB.DeploymentStatusSuccess, Branch: "dev",
		Steps: []cuanDB.ProjectDeploymentStep{{ID: "step-1", Status: "success", Summary: "Checked out commit", Log: "raw log must not leak"}},
	}
	if err := s.projectDeploymentRepo.Create(ctx, depA); err != nil {
		t.Fatal(err)
	}
	depB := &cuanDB.ProjectDeployment{
		ID: "dep_beta1", ProjectID: projB.ID, CommitSHA: "ffffffffffffffffffffffffffffffffffffffff",
		Status: cuanDB.DeploymentStatusSuccess, Branch: "dev",
	}
	if err := s.projectDeploymentRepo.Create(ctx, depB); err != nil {
		t.Fatal(err)
	}
	w = get(base+"/reads/deployments", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "dep_alpha1") {
		t.Fatalf("scoped deployments list: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "dep_beta1") || strings.Contains(w.Body.String(), "raw log must not leak") || strings.Contains(w.Body.String(), "webhook") {
		t.Fatal("scoped deployments leaked other project, logs, or secrets", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"live_sha":"`+liveSHA+`"`) ||
		!strings.Contains(w.Body.String(), `"recorded_deployment_sha":"`+liveSHA+`"`) ||
		strings.Contains(w.Body.String(), `"live_release_commit_sha"`) {
		t.Fatal("scoped deployment evidence is missing or ambiguous", w.Body.String())
	}
	if w := get(base+"/reads/deployments?project_id="+projB.ID, token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "dep_beta1") {
		t.Fatalf("workspace sibling deployments list: %d %s", w.Code, w.Body.String())
	}
	if w := get(base+"/reads/deployments/dep_beta1?project_id="+projB.ID, token); w.Code != http.StatusOK {
		t.Fatalf("workspace sibling deployment detail: %d %s", w.Code, w.Body.String())
	}
	w = get(base+"/reads/deployments/dep_alpha1", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Checked out commit") || strings.Contains(w.Body.String(), "raw log must not leak") {
		t.Fatalf("scoped deployment detail: %d %s", w.Code, w.Body.String())
	}

	// No grant, no reads.
	if w := get(base+"/reads/tasks", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated scoped read: %d", w.Code)
	}
}
