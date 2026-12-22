package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/taskcli"
)

// Production 2026-12-14: bound workers blocked forever on inventory reads
// that list_tasks/get_task/list_projects/get_project hard-rejected. Those
// surfaces now ride the task capability to the server's scoped reads
// endpoints; Owner client and host DB stay untouched.
func TestBoundTaskSessionReadsUseScopedCapabilityEndpoints(t *testing.T) {
	var paths []string
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer task-secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		paths = append(paths, r.URL.Path)
		queries = append(queries, r.URL.RawQuery)
		switch {
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/tasks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tasks": []map[string]any{{"id": "task-123", "title": "Bound phase", "status": "doing"}},
				"total": 1, "scope": "bound_project", "live_release_commit_sha": "abc123",
			})
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/tasks/task-999":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"task":                  map[string]any{"id": "task-999", "title": "Sibling phase"},
				"complete_note_preview": "previous phase evidence",
				"scope":                 "bound_project",
			})
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"projects": []map[string]any{{"id": "proj_a", "name": "Alpha"}},
				"total":    1, "scope": "bound_project",
			})
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/deployments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"deployments": []map[string]any{{"id": "dep_1", "commit_sha": "abc123", "status": "success"}},
				"total":       1, "live_sha": "abc123", "webhook_secret": "do-not-return", "scope": "bound_project",
			})
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/deployments/dep_1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"deployment": map[string]any{"id": "dep_1", "commit_sha": "abc123", "status": "success"},
				"steps":      []map[string]any{{"id": "step-1", "status": "success", "summary": "Checked out"}},
				"scope":      "bound_project",
			})
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/server-metrics":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project_id": "proj_a", "scope": "bound_project",
				"servers": []map[string]any{{"server_id": "srv_1", "latest": map[string]any{"cpu_percent": 12.5}}},
			})
		case r.URL.Path == "/api/v1/task-agent/task-123/reads/projects/proj_a":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project":      map[string]any{"id": "proj_a", "name": "Alpha", "default_branch": "dev"},
				"active_tasks": 2, "scope": "bound_project",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	capJSON, _ := json.Marshal(taskcli.Capability{
		API: srv.URL + "/api/v1/task-agent/task-123", Token: "task-secret-token",
		TaskID: "task-123", AttemptID: "att-123",
	})
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))

	// An ambient Owner client must never be consulted for bound reads.
	ownerHits := 0
	ownerAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ownerHits++
		http.Error(w, "owner must not be consulted", http.StatusInternalServerError)
	}))
	defer ownerAPI.Close()
	oldClient := globalCuanClient
	t.Cleanup(func() { globalCuanClient = oldClient })
	globalCuanClient = &CuanClient{BaseURL: ownerAPI.URL, AuthToken: "ambient-owner", HTTPClient: ownerAPI.Client()}

	ctx := context.Background()
	listed, err := ListTasksWithOptions(ctx, ListTasksOptions{ProjectID: "proj_a", Status: "doing", Limit: 5, Offset: 10})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(listed)
	if !strings.Contains(string(raw), `"id":"task-123"`) || !strings.Contains(string(raw), "abc123") {
		t.Fatalf("scoped list lost payload or live SHA: %s", raw)
	}
	if len(paths) != 1 || paths[0] != "/api/v1/task-agent/task-123/reads/tasks" {
		t.Fatalf("list hit wrong path: %v", paths)
	}
	q := queries[0]
	for _, want := range []string{"limit=5", "offset=10", "status=doing", "project_id=proj_a"} {
		if !strings.Contains(q, want) {
			t.Fatalf("list query %q missing %s", q, want)
		}
	}

	detail, err := GetTaskWithOptions(ctx, "task-999", GetTaskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(detail)
	if !strings.Contains(string(raw), "previous phase evidence") {
		t.Fatalf("scoped detail lost preview: %s", raw)
	}
	if paths[len(paths)-1] != "/api/v1/task-agent/task-123/reads/tasks/task-999" {
		t.Fatalf("detail hit wrong path: %v", paths)
	}

	projects, err := ListProjects(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(projects)
	if !strings.Contains(string(raw), `"id":"proj_a"`) {
		t.Fatalf("scoped projects lost payload: %s", raw)
	}
	if paths[len(paths)-1] != "/api/v1/task-agent/task-123/reads/projects" {
		t.Fatalf("projects hit wrong path: %v", paths)
	}

	project, err := GetProject(ctx, "proj_a")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(project)
	if !strings.Contains(string(raw), `"default_branch":"dev"`) {
		t.Fatalf("scoped project lost payload: %s", raw)
	}
	if paths[len(paths)-1] != "/api/v1/task-agent/task-123/reads/projects/proj_a" {
		t.Fatalf("project hit wrong path: %v", paths)
	}
	deployments, err := globalCuanClient.ListProjectDeployments(ctx, "proj_a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if deployments["live_sha"] != "abc123" {
		t.Fatalf("scoped deployments lost live SHA: %+v", deployments)
	}
	if _, ok := deployments["webhook_secret"]; ok {
		t.Fatalf("scoped deployment read leaked webhook secret: %+v", deployments)
	}
	if paths[len(paths)-1] != "/api/v1/task-agent/task-123/reads/deployments" {
		t.Fatalf("deployments hit wrong path: %v", paths)
	}
	deployment, err := globalCuanClient.GetProjectDeployment(ctx, "proj_a", "dep_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := deployment["deployment"]; !ok {
		t.Fatalf("scoped deployment detail lost payload: %+v", deployment)
	}
	if paths[len(paths)-1] != "/api/v1/task-agent/task-123/reads/deployments/dep_1" {
		t.Fatalf("deployment detail hit wrong path: %v", paths)
	}
	serverMetrics, err := globalCuanClient.GetProjectServerMetrics(ctx, "proj_a", 3)
	if err != nil {
		t.Fatal(err)
	}
	if serverMetrics["scope"] != "bound_project" || paths[len(paths)-1] != "/api/v1/task-agent/task-123/reads/server-metrics" || !strings.Contains(queries[len(queries)-1], "project_id=proj_a") || !strings.Contains(queries[len(queries)-1], "limit=3") {
		t.Fatalf("server metrics did not use the bound project read endpoint: result=%+v paths=%v queries=%v", serverMetrics, paths, queries)
	}
	deployConfig, err := GetProjectDeploymentConfig(ctx, "proj_a")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(deployConfig)
	if !strings.Contains(string(raw), `"id":"proj_a"`) {
		t.Fatalf("scoped deployment config lost payload: %s", raw)
	}
	if ownerHits != 0 {
		t.Fatalf("bound reads consulted ambient Owner client %d times", ownerHits)
	}
}

func TestBoundDeploymentInspectionUsesTheProjectLedger(t *testing.T) {
	const projectSHA = "1234567890abcdef1234567890abcdef12345678"
	const platformSHA = "abcdef1234567890abcdef1234567890abcdef12"
	var calls int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/task-agent/task-123/reads/deployments" || r.Header.Get("Authorization") != "Bearer task-secret-token" {
			http.Error(w, "wrong request scope", http.StatusUnauthorized)
			return
		}
		if requested := r.URL.Query().Get("project_id"); requested != "" && requested != "bound-project" {
			http.Error(w, "wrong project", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project_id": "bound-project", "scope": "bound_project",
			"recorded_deployment_sha": projectSHA, "live_release_commit_sha": platformSHA,
		})
	}))
	defer api.Close()
	capJSON, err := json.Marshal(taskcli.Capability{
		API: api.URL + "/api/v1/task-agent/task-123", Token: "task-secret-token",
		TaskID: "task-123", AttemptID: "att-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", string(capJSON))
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_PROJECT_NAME", "cuan")

	ctx := context.Background()
	status, err := InspectDeploymentStatus(ctx, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if status.Project != "bound-project" || status.RecordedDeploymentSHA != projectSHA ||
		status.LiveCommitSHA != "" || status.EndpointHealth != nil || status.ReleasePath != "" || status.Synced {
		t.Fatalf("bound inspection used evidence outside the deployment ledger: %+v", status)
	}
	if _, err := InspectDeploymentStatus(ctx, "cuan", "", ""); err == nil {
		t.Fatal("bound inspection accepted a different project")
	}
	if _, err := InspectDeploymentStatus(ctx, "", "", api.URL); err == nil || calls != 2 {
		t.Fatal("bound inspection attempted a live endpoint probe")
	}
}
