package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

type taskAgentDeploymentConfigRequest struct {
	ProjectID    string  `json:"project_id,omitempty"`
	AutoDeploy   *bool   `json:"auto_deploy,omitempty"`
	DeployBranch string  `json:"deploy_branch,omitempty"`
	DeployScript *string `json:"deploy_script,omitempty"`
}

// POST /api/v1/task-agent/{id}/deployment-config
// Allows an authorized non-customer, non-read-only task session whose policy
// permits deployment to configure its bound project's deployment settings
// directly instead of stalling on owner_boundary_denied.
func (s *Server) handleTaskAgentUpdateDeploymentConfig(w http.ResponseWriter, r *http.Request) {
	g, detail, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskIsCustomerScoped(r.Context(), detail) {
		respondJSONError(w, http.StatusForbidden, "customer tasks cannot update project deployment config")
		return
	}
	if detail.ExecutionCategory == task.ExecutionCategoryReadOnly {
		respondJSONError(w, http.StatusForbidden, "read-only tasks cannot update project deployment config")
		return
	}
	limits, policyErr := s.taskSvc.AttemptPublicationPolicy(r.Context(), g.TaskID, g.AttemptID)
	if policyErr != nil {
		respondJSONError(w, http.StatusServiceUnavailable, "task publication limits are unavailable")
		return
	}
	if limits.ReadOnlyRepository || limits.DenyDeploy {
		respondJSONError(w, http.StatusForbidden, "this task scope forbids deployment configuration changes")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service is unavailable")
		return
	}

	var req taskAgentDeploymentConfigRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	boundProjectID := strings.TrimSpace(detail.ProjectID)
	targetRef := strings.TrimSpace(req.ProjectID)
	if targetRef == "" {
		targetRef = boundProjectID
	}
	if targetRef == "" {
		respondJSONError(w, http.StatusBadRequest, "project_id is required")
		return
	}
	proj, found := s.resolveAnyActiveProject(r.Context(), targetRef)
	if !found || proj == nil {
		respondJSONError(w, http.StatusNotFound, "project not found")
		return
	}
	if boundProjectID != "" && proj.ID != boundProjectID {
		respondJSONError(w, http.StatusForbidden, "task session may only update deployment config for its bound project")
		return
	}
	if project.IsSystemProjectID(proj.ID) {
		respondJSONError(w, http.StatusForbidden, "system project deployment config cannot be modified by task sessions")
		return
	}

	settings := project.SettingsFromMetadata(proj.Metadata)
	if req.AutoDeploy != nil {
		settings.AutoDeploy = req.AutoDeploy
	}
	if strings.TrimSpace(req.DeployBranch) != "" {
		settings.DeployBranch = strings.TrimSpace(req.DeployBranch)
	}
	if req.DeployScript != nil {
		settings.DeployScript = strings.TrimSpace(*req.DeployScript)
	}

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
	saved, err := s.projectSvc.UpdateSettings(r.Context(), proj.ID, updateReq)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, project.ErrSettingsConflict) {
			status = http.StatusConflict
		}
		respondJSONError(w, status, fmt.Sprintf("failed to update deployment settings: %v", err))
		return
	}
	savedSettings := project.SettingsFromMetadata(saved.Metadata)
	liveConnected := project.HasLiveDeployChannel(saved.Metadata, saved.LocalPath)
	directPush := savedSettings.IsAutoDeployEnabled()
	scriptSet := strings.TrimSpace(savedSettings.DeployScript) != ""
	_ = s.taskSvc.Store().CreateActivity(r.Context(), &task.TaskActivity{
		ID:           fmt.Sprintf("act_deploycfg_%s_%d", g.AttemptID, time.Now().UnixNano()),
		TaskID:       g.TaskID,
		AttemptID:    &g.AttemptID,
		ActivityType: "deployment_config_updated",
		Author:       "task-agent",
		Message:      fmt.Sprintf("Updated deployment config for %s (auto_deploy=%v, live_deploy_connected=%v, deploy_branch=%s, deploy_script_set=%v)", saved.ID, directPush && liveConnected, liveConnected, savedSettings.DeployBranch, scriptSet),
		CreatedAt:    time.Now().UTC(),
	})

	resp := map[string]any{
		"message":                "Deployment configuration updated successfully",
		"project_id":             saved.ID,
		"auto_deploy":            directPush && liveConnected,
		"direct_push_to_default": directPush,
		"live_deploy_connected":  liveConnected,
		"deploy_branch":          savedSettings.DeployBranch,
		"deploy_script_set":      scriptSet,
		"deploy_script":          savedSettings.DeployScript,
	}
	if directPush && !liveConnected {
		resp["warning"] = "auto_deploy flag saved, but live_deploy_connected is still false because no deploy_script or live deploy channel is configured yet. Set deploy_script (or scripts/deploy.sh) to activate automatic deployment."
	}
	respondJSON(w, http.StatusOK, resp)
}
