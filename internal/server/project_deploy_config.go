package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/project"
)

// handleGetProjectDeploymentConfig returns deployment settings (auto_deploy, deploy_branch, deploy_script) for a project.
// GET /api/v1/projects/{id}/deployment-config
func (s *Server) handleGetProjectDeploymentConfig(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	proj, _, err := s.resolveProjectDeployRepoDir(r.Context(), projectID)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve project: %v", err))
		return
	}

	settings := project.SettingsFromMetadata(proj.Metadata)
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"project_id":              proj.ID,
		"project_name":            proj.Name,
		"auto_deploy":             settings.IsAutoDeployEnabled(),
		"deploy_branch":           settings.DeployBranch,
		"deploy_script":           settings.DeployScript,
		"effective_deploy_script": project.EffectiveDeployScript(proj.Metadata, proj.LocalPath),
	})
}

// handleUpdateProjectDeploymentConfig updates deployment settings (auto_deploy, deploy_branch, deploy_script) for a project.
// PUT /api/v1/projects/{id}/deployment-config
func (s *Server) handleUpdateProjectDeploymentConfig(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	proj, _, err := s.resolveProjectDeployRepoDir(r.Context(), projectID)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve project: %v", err))
		return
	}

	var reqBody UpdateProjectDeploymentConfigRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&reqBody); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	settings := project.SettingsFromMetadata(proj.Metadata)
	if reqBody.AutoDeploy != nil {
		settings.AutoDeploy = reqBody.AutoDeploy
	}
	if reqBody.DeployBranch != "" {
		settings.DeployBranch = strings.TrimSpace(reqBody.DeployBranch)
	}
	if reqBody.DeployScript != nil {
		settings.DeployScript = strings.TrimSpace(*reqBody.DeployScript)
	}

	if s.projectSvc != nil {
		updateReq := project.UpdateSettingsRequest{
			Name:              proj.Name,
			Goal:              settings.Goal,
			Instructions:      settings.Instructions,
			RepoURL:           proj.RepoURL,
			DefaultBranch:     proj.DefaultBranch,
			DeployBranch:      settings.DeployBranch,
			DeployScript:      settings.DeployScript,
			AutoDeploy:        settings.AutoDeploy,
			Environment:       settings.Environment,
			ExpectedUpdatedAt: proj.UpdatedAt,
		}
		if _, err := s.projectSvc.UpdateSettings(r.Context(), proj.ID, updateReq); err != nil {
			respondJSONError(w, http.StatusBadRequest, fmt.Sprintf("failed to update deployment settings: %v", err))
			return
		}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"message":       "Deployment configuration updated successfully",
		"auto_deploy":   settings.IsAutoDeployEnabled(),
		"deploy_branch": settings.DeployBranch,
		"deploy_script": settings.DeployScript,
	})
}
