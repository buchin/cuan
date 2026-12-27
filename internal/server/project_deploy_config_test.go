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
)

func newProjectDeploymentConfigRouter(s *Server) chi.Router {
	r := chi.NewRouter()
	r.Get("/api/v1/projects/{id}/deployment-config", s.handleGetProjectDeploymentConfig)
	r.Put("/api/v1/projects/{id}/deployment-config", s.handleUpdateProjectDeploymentConfig)
	return r
}

func TestProjectDeploymentConfig_EmptyProjectID(t *testing.T) {
	s, _ := setupTestDeployServer(t)

	for _, tc := range []struct {
		name    string
		method  string
		body    string
		handler http.HandlerFunc
	}{
		{
			name:    "GET without project id",
			method:  http.MethodGet,
			handler: s.handleGetProjectDeploymentConfig,
		},
		{
			name:    "PUT without project id",
			method:  http.MethodPut,
			body:    `{"auto_deploy":true}`,
			handler: s.handleUpdateProjectDeploymentConfig,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/v1/projects//deployment-config", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()

			tc.handler(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 Bad Request, got %d: %s", rec.Code, rec.Body.String())
			}
			var errResp map[string]string
			if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
				t.Fatalf("failed to decode error response: %v", err)
			}
			if errResp["error"] != "project id is required" {
				t.Errorf("expected error %q, got %q", "project id is required", errResp["error"])
			}
		})
	}
}

func TestProjectDeploymentConfig_ProjectNotFound(t *testing.T) {
	s, _ := setupTestDeployServer(t)
	r := newProjectDeploymentConfigRouter(s)

	for _, tc := range []struct {
		name   string
		method string
		body   string
	}{
		{name: "GET missing project", method: http.MethodGet},
		{name: "PUT missing project", method: http.MethodPut, body: `{"auto_deploy":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/v1/projects/missing-project/deployment-config", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()

			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 Not Found, got %d: %s", rec.Code, rec.Body.String())
			}
			var errResp map[string]string
			if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
				t.Fatalf("failed to decode error response: %v", err)
			}
			if errResp["error"] != "project not found" {
				t.Errorf("expected error %q, got %q", "project not found", errResp["error"])
			}
		})
	}
}

func TestProjectDeploymentConfig_GetValidConfig(t *testing.T) {
	s, projID := setupTestDeployServer(t)
	proj, err := s.projectSvc.Get(context.Background(), projID)
	if err != nil {
		t.Fatalf("failed to get project: %v", err)
	}
	autoDeploy := true
	if _, err := s.projectSvc.UpdateSettings(context.Background(), projID, project.UpdateSettingsRequest{
		Name:              proj.Name,
		RepoURL:           proj.RepoURL,
		DefaultBranch:     proj.DefaultBranch,
		DeployBranch:      "release",
		DeployScript:      "./scripts/deploy.sh",
		AutoDeploy:        &autoDeploy,
		ExpectedUpdatedAt: proj.UpdatedAt,
	}); err != nil {
		t.Fatalf("failed to seed deployment settings: %v", err)
	}

	r := newProjectDeploymentConfigRouter(s)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projID+"/deployment-config", nil)
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		ProjectID             string `json:"project_id"`
		ProjectName           string `json:"project_name"`
		AutoDeploy            bool   `json:"auto_deploy"`
		DeployBranch          string `json:"deploy_branch"`
		DeployScript          string `json:"deploy_script"`
		EffectiveDeployScript string `json:"effective_deploy_script"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.ProjectID != projID {
		t.Errorf("expected project_id %q, got %q", projID, resp.ProjectID)
	}
	if resp.ProjectName != proj.Name {
		t.Errorf("expected project_name %q, got %q", proj.Name, resp.ProjectName)
	}
	if !resp.AutoDeploy {
		t.Errorf("expected auto_deploy true, got false")
	}
	if resp.DeployBranch != "release" {
		t.Errorf("expected deploy_branch %q, got %q", "release", resp.DeployBranch)
	}
	if resp.DeployScript != "./scripts/deploy.sh" {
		t.Errorf("expected deploy_script %q, got %q", "./scripts/deploy.sh", resp.DeployScript)
	}
}

func TestProjectDeploymentConfig_UpdateInvalidJSON(t *testing.T) {
	s, projID := setupTestDeployServer(t)
	r := newProjectDeploymentConfigRouter(s)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/projects/"+projID+"/deployment-config", strings.NewReader(`{invalid-json`))
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request, got %d: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}
	if errResp["error"] != "invalid request body" {
		t.Errorf("expected error %q, got %q", "invalid request body", errResp["error"])
	}
}

func TestProjectDeploymentConfig_UpdateValidConfigAndTrimWhitespace(t *testing.T) {
	s, projID := setupTestDeployServer(t)
	r := newProjectDeploymentConfigRouter(s)

	body := `{"auto_deploy":true,"deploy_branch":"  dev  ","deploy_script":"  ./scripts/deploy.sh --env prod  "}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/projects/"+projID+"/deployment-config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Message      string `json:"message"`
		AutoDeploy   bool   `json:"auto_deploy"`
		DeployBranch string `json:"deploy_branch"`
		DeployScript string `json:"deploy_script"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Message != "Deployment configuration updated successfully" {
		t.Errorf("unexpected message: %q", resp.Message)
	}
	if !resp.AutoDeploy {
		t.Errorf("expected auto_deploy true, got false")
	}
	if resp.DeployBranch != "dev" {
		t.Errorf("expected trimmed deploy_branch %q, got %q", "dev", resp.DeployBranch)
	}
	if resp.DeployScript != "./scripts/deploy.sh --env prod" {
		t.Errorf("expected trimmed deploy_script %q, got %q", "./scripts/deploy.sh --env prod", resp.DeployScript)
	}

	updatedProj, err := s.projectSvc.Get(context.Background(), projID)
	if err != nil {
		t.Fatalf("failed to reload project from service: %v", err)
	}
	savedSettings := project.SettingsFromMetadata(updatedProj.Metadata)
	if !savedSettings.IsAutoDeployEnabled() {
		t.Errorf("expected persisted auto_deploy true, got false")
	}
	if savedSettings.DeployBranch != "dev" {
		t.Errorf("expected persisted deploy_branch %q, got %q", "dev", savedSettings.DeployBranch)
	}
	if savedSettings.DeployScript != "./scripts/deploy.sh --env prod" {
		t.Errorf("expected persisted deploy_script %q, got %q", "./scripts/deploy.sh --env prod", savedSettings.DeployScript)
	}
}
