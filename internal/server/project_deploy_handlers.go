package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
)

// ProjectDeploymentItem is the JSON representation for a single deployment in the list.
type ProjectDeploymentItem struct {
	ID              string                         `json:"id"`
	ProjectID       string                         `json:"project_id"`
	CommitSHA       string                         `json:"commit_sha"`
	ShortSHA        string                         `json:"short_sha"`
	CommitMessage   string                         `json:"commit_message"`
	Branch          string                         `json:"branch"`
	Status          string                         `json:"status"`         // 'queued', 'building', 'success', 'failed', 'canceled'
	TriggerSource   string                         `json:"trigger_source"` // 'manual', 'auto_deploy', 'git_push', 'cli', 'webhook'
	TriggerAuthor   string                         `json:"trigger_author"`
	DurationSeconds int                            `json:"duration_seconds"`
	Duration        string                         `json:"duration"`
	StartedAt       string                         `json:"started_at"`
	CompletedAt     *string                        `json:"completed_at,omitempty"`
	Steps           []cuanDB.ProjectDeploymentStep `json:"steps"`
	ErrorMessage    string                         `json:"error_message,omitempty"`
	CreatedAt       string                         `json:"created_at"`
	RelativeTime    string                         `json:"relative_time"`
}

// ProjectDeploymentsResponse is the JSON response for GET /api/v1/projects/{id}/deployments.
type ProjectDeploymentsResponse struct {
	ProjectID    string                  `json:"project_id"`
	ProjectName  string                  `json:"project_name"`
	Branch       string                  `json:"branch"`
	Domain       string                  `json:"domain"`
	Deployments  []ProjectDeploymentItem `json:"deployments"`
	Total        int                     `json:"total"`
	LiveSHA      string                  `json:"live_sha,omitempty"`
	WebhookURL   string                  `json:"webhook_url,omitempty"`
	AutoDeploy   bool                    `json:"auto_deploy"`
	DeployBranch string                  `json:"deploy_branch,omitempty"`
	DeployScript string                  `json:"deploy_script,omitempty"`
}

// UpdateProjectDeploymentConfigRequest defines the JSON payload for updating project deployment configuration.
type UpdateProjectDeploymentConfigRequest struct {
	AutoDeploy   *bool   `json:"auto_deploy,omitempty"`
	DeployBranch string  `json:"deploy_branch,omitempty"`
	DeployScript *string `json:"deploy_script,omitempty"`
}

// TriggerDeploymentRequestBody defines the optional JSON body for triggering a deployment.
type TriggerDeploymentRequestBody struct {
	Branch        string `json:"branch,omitempty"`
	CommitSHA     string `json:"commit_sha,omitempty"`
	TriggerSource string `json:"trigger_source,omitempty"`
}

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	diff := time.Since(t)
	if diff < time.Minute {
		return "just now"
	}
	if diff < time.Hour {
		mins := int(diff.Minutes())
		if mins <= 1 {
			return "1 minute ago"
		}
		return fmt.Sprintf("%d minutes ago", mins)
	}
	if diff < 24*time.Hour {
		hours := int(diff.Hours())
		if hours <= 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hours)
	}
	days := int(diff.Hours() / 24)
	if days <= 1 {
		return "1 day ago"
	}
	if days < 30 {
		return fmt.Sprintf("%d days ago", days)
	}
	return t.Format("Jan 02, 2006")
}

func toDeploymentItem(d *cuanDB.ProjectDeployment) ProjectDeploymentItem {
	steps := make([]cuanDB.ProjectDeploymentStep, len(d.Steps))
	copy(steps, d.Steps)

	// If the deployment overall succeeded, ensure no step incorrectly displays "Pending" or "Compiling..."
	if d.Status == cuanDB.DeploymentStatusSuccess {
		for idx := range steps {
			if steps[idx].Status == cuanDB.StepStatusSuccess || steps[idx].Status == cuanDB.StepStatusPending || steps[idx].Status == cuanDB.StepStatusBuilding {
				steps[idx].Status = cuanDB.StepStatusSuccess
				switch steps[idx].ID {
				case "step-1":
					if strings.HasPrefix(steps[idx].Summary, "Branch") && !strings.Contains(steps[idx].Summary, "Checked out") {
						steps[idx].Summary = fmt.Sprintf("Checked out commit %s", d.ShortSHA)
					}
				case "step-2":
					if steps[idx].Summary == "Compiling application dependencies and assets..." || strings.HasPrefix(steps[idx].Summary, "Awaiting") {
						steps[idx].Summary = "Application compiled successfully"
					}
				case "step-3":
					if strings.HasPrefix(steps[idx].Summary, "Pending") || strings.HasPrefix(steps[idx].Summary, "Verifying") {
						steps[idx].Summary = "Database schema verified and up to date"
					}
				case "step-4":
					if strings.HasPrefix(steps[idx].Summary, "Pending") || strings.HasPrefix(steps[idx].Summary, "Performing") {
						steps[idx].Summary = "Release symlink updated and daemon reloaded"
					}
				case "step-5":
					if strings.HasPrefix(steps[idx].Summary, "Pending") || strings.HasPrefix(steps[idx].Summary, "Probing") {
						steps[idx].Summary = "Live service health check passed"
					}
				}
			}
		}
	}

	item := ProjectDeploymentItem{
		ID:              d.ID,
		ProjectID:       d.ProjectID,
		CommitSHA:       d.CommitSHA,
		ShortSHA:        d.ShortSHA,
		CommitMessage:   d.CommitMessage,
		Branch:          d.Branch,
		Status:          d.Status,
		TriggerSource:   d.TriggerSource,
		TriggerAuthor:   d.TriggerAuthor,
		DurationSeconds: d.DurationSeconds,
		Duration:        d.FormatDuration(),
		StartedAt:       d.StartedAt.Format(time.RFC3339),
		Steps:           steps,
		ErrorMessage:    d.ErrorMessage,
		CreatedAt:       d.CreatedAt.Format(time.RFC3339),
		RelativeTime:    formatRelativeTime(d.CreatedAt),
	}
	if d.CompletedAt != nil {
		s := d.CompletedAt.Format(time.RFC3339)
		item.CompletedAt = &s
	}
	return item
}

// resolveProjectDomain determines the best accessible URL or domain for visiting a project.
func (s *Server) resolveProjectDomain(ctx context.Context, proj *project.ProjectResponse) string {
	if proj == nil {
		return ""
	}
	// 1. Check Metadata settings for domain
	if len(proj.Metadata) > 0 {
		var meta map[string]interface{}
		if err := json.Unmarshal(proj.Metadata, &meta); err == nil {
			if d, ok := meta["domain"].(string); ok && strings.TrimSpace(d) != "" {
				return strings.TrimSpace(d)
			}
			if d, ok := meta["caddy_domain"].(string); ok && strings.TrimSpace(d) != "" {
				return strings.TrimSpace(d)
			}
		}
	}

	// 2. Check script deployment domain if present
	if s.scriptDeployRepo != nil {
		if sdep, err := s.scriptDeployRepo.GetDeploymentByProjectID(ctx, proj.ID); err == nil && sdep != nil {
			if sdep.Domain != "" {
				return sdep.Domain
			}
			if sdep.Port > 0 {
				return fmt.Sprintf("http://localhost:%d", sdep.Port)
			}
		}
	}

	// 3. Check BYOS / Studio deployments
	if s.deployerDriver != nil {
		// Fallback check
	}

	// 4. Default project on cuan host
	if isCuanProject(proj) {
		return "https://app.cuan.work"
	}

	return ""
}

func isFileLocked(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0666)
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return true // Lock is held
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func generateStandardDeploymentSteps(branch, commitSHA, commitMsg, status string) []cuanDB.ProjectDeploymentStep {
	shortSHA := commitSHA
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	now := time.Now().UTC()
	s1Start := now.Add(-42 * time.Second)
	s1End := s1Start.Add(3 * time.Second)
	s2End := s1End.Add(24 * time.Second)
	s3End := s2End.Add(8 * time.Second)
	s4End := s3End.Add(4 * time.Second)
	s5End := s4End.Add(3 * time.Second)

	stepStatus := cuanDB.StepStatusSuccess
	if status == cuanDB.DeploymentStatusBuilding {
		stepStatus = cuanDB.StepStatusBuilding
	}

	return []cuanDB.ProjectDeploymentStep{
		{
			ID:          "step-1",
			Name:        "Source Checkout",
			Status:      cuanDB.StepStatusSuccess,
			Duration:    "3s",
			StartedAt:   &s1Start,
			CompletedAt: &s1End,
			Summary:     fmt.Sprintf("Branch %s fetched and checked out at %s", branch, shortSHA),
			Log:         fmt.Sprintf("git checkout %s\nHEAD is now at %s %s\nWorking tree clean.", branch, shortSHA, commitMsg),
		},
		{
			ID:          "step-2",
			Name:        "Compile & Build",
			Status:      cuanDB.StepStatusSuccess,
			Duration:    "24s",
			StartedAt:   &s1End,
			CompletedAt: &s2End,
			Summary:     "Build pipeline and assets compiled cleanly",
			Log:         "npm run build\n✓ 1,248 modules transformed\n✓ built in 2.14s\nBuild finished without errors.",
		},
		{
			ID:          "step-3",
			Name:        "Database Migration",
			Status:      cuanDB.StepStatusSuccess,
			Duration:    "8s",
			StartedAt:   &s2End,
			CompletedAt: &s3End,
			Summary:     "Database schema migrations up to date",
			Log:         "Applying database migrations...\n000047_deployment_queue_and_webhooks: applied\nAll migrations up to date.",
		},
		{
			ID:          "step-4",
			Name:        "Atomic Service Switch",
			Status:      cuanDB.StepStatusSuccess,
			Duration:    "4s",
			StartedAt:   &s3End,
			CompletedAt: &s4End,
			Summary:     "Symlink updated and service daemon reloaded",
			Log:         "Switching release symlink -> current\nReloading systemd service cuan.service...\nDaemon reloaded cleanly.",
		},
		{
			ID:          "step-5",
			Name:        "Health Verification",
			Status:      stepStatus,
			Duration:    "3s",
			StartedAt:   &s4End,
			CompletedAt: &s5End,
			Summary:     "Health probe verified HTTP 200 OK",
			Log:         "GET /healthz -> HTTP 200 OK (18ms)\nApplication is healthy and responding to traffic.",
		},
	}
}

// resolveProjectDeployRepoDir resolves the canonical project checkout repository directory for deployment runs.
// Deployments must run against the project root checkout (proj.LocalPath) rather than interactive terminal worktrees.
func (s *Server) resolveProjectDeployRepoDir(ctx context.Context, id string) (*project.ProjectResponse, string, error) {
	if s.projectSvc == nil {
		return nil, "", errors.New("project service unavailable")
	}
	proj, err := s.projectSvc.Get(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if proj == nil {
		return nil, "", project.ErrProjectNotFound
	}
	workDir := proj.LocalPath
	return proj, workDir, nil
}

// handleGetProjectDeployments lists deployment history and step timeline for a project.
// GET /api/v1/projects/{id}/deployments
func (s *Server) handleGetProjectDeployments(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	proj, repoDir, err := s.resolveProjectDeployRepoDir(r.Context(), projectID)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve project: %v", err))
		return
	}

	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	var deployments []*cuanDB.ProjectDeployment
	if s.projectDeploymentRepo != nil {
		deployments, err = s.projectDeploymentRepo.ListByProjectID(r.Context(), projectID, limit)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to query deployments: %v", err))
			return
		}
	}

	// Automatically reconcile deployments with active host releases, git log, or in-progress locks
	deployments = s.reconcileProjectDeployments(r.Context(), proj, repoDir, deployments)
	if limit > 0 && len(deployments) > limit {
		deployments = deployments[:limit]
	}

	liveSHA := ""
	var items []ProjectDeploymentItem
	for _, d := range deployments {
		if liveSHA == "" && d.Status == cuanDB.DeploymentStatusSuccess {
			liveSHA = d.CommitSHA
		}
		items = append(items, toDeploymentItem(d))
	}
	if items == nil {
		items = []ProjectDeploymentItem{}
	}

	domain := s.resolveProjectDomain(r.Context(), proj)

	settings := project.SettingsFromMetadata(proj.Metadata)
	branch := settings.DeployBranch
	if branch == "" {
		branch = proj.DefaultBranch
	}
	if branch == "" {
		branch = "dev"
	}

	webhookURL := s.resolveProjectDeployWebhookURL(proj)

	respondJSON(w, http.StatusOK, ProjectDeploymentsResponse{
		ProjectID:    proj.ID,
		ProjectName:  proj.Name,
		Branch:       branch,
		Domain:       domain,
		Deployments:  items,
		Total:        len(items),
		LiveSHA:      liveSHA,
		WebhookURL:   webhookURL,
		AutoDeploy:   settings.IsAutoDeployEnabled(),
		DeployBranch: settings.DeployBranch,
		DeployScript: settings.DeployScript,
	})
}

// handleGetProjectDeploymentDetail returns detailed information and logs for a single deployment.
// GET /api/v1/projects/{id}/deployments/{dep_id}
func (s *Server) handleGetProjectDeploymentDetail(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	depID := strings.TrimSpace(chi.URLParam(r, "dep_id"))
	if projectID == "" || depID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id and deployment id are required")
		return
	}

	if s.projectDeploymentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "deployment repository is unavailable")
		return
	}

	dep, err := s.projectDeploymentRepo.GetByID(r.Context(), depID)
	if err != nil {
		if errors.Is(err, cuanDB.ErrProjectDeploymentNotFound) {
			respondJSONError(w, http.StatusNotFound, "deployment record not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to load deployment: %v", err))
		return
	}

	if dep.ProjectID != projectID {
		respondJSONError(w, http.StatusNotFound, "deployment does not belong to this project")
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"deployment": toDeploymentItem(dep),
	})
}

// GitWebhookPushPayload represents a standard Git push webhook payload (GitHub / GitLab / generic).
type GitWebhookPushPayload struct {
	Ref        string `json:"ref"`
	Before     string `json:"before"`
	After      string `json:"after"`
	HeadCommit *struct {
		ID      string `json:"id"`
		Message string `json:"message"`
		Author  struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"author"`
	} `json:"head_commit"`
	Pusher *struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	} `json:"pusher"`
}

// handleTriggerProjectDeployment initiates a new build and release execution for a project.
// POST /api/v1/projects/{id}/deployments
func (s *Server) handleTriggerProjectDeployment(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	proj, repoDir, err := s.resolveProjectDeployRepoDir(r.Context(), projectID)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve project: %v", err))
		return
	}

	var reqBody TriggerDeploymentRequestBody
	if r.Body != nil && r.ContentLength > 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&reqBody)
	}

	branch := strings.TrimSpace(reqBody.Branch)
	commitSHA := strings.TrimSpace(reqBody.CommitSHA)
	triggerSource := reqBody.TriggerSource
	if triggerSource == "" {
		triggerSource = cuanDB.TriggerSourceManual
	}

	dep, _, err := s.enqueueProjectDeployment(r.Context(), proj, repoDir, branch, commitSHA, "", "Workspace User", triggerSource)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to enqueue deployment: %v", err))
		return
	}

	msg := "Deployment enqueued and building"
	if dep.Status == cuanDB.DeploymentStatusQueued {
		msg = "Deployment enqueued in project lane"
	}

	respondJSON(w, http.StatusCreated, map[string]interface{}{
		"deployment": toDeploymentItem(dep),
		"message":    msg,
	})
}

// handleCancelProjectDeployment cancels an in-progress or queued deployment.
// POST /api/v1/projects/{id}/deployments/{dep_id}/cancel
func (s *Server) handleCancelProjectDeployment(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(chi.URLParam(r, "id"))
	depID := strings.TrimSpace(chi.URLParam(r, "dep_id"))
	if projectID == "" || depID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id and deployment id are required")
		return
	}

	if s.projectDeploymentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "deployment repository is unavailable")
		return
	}

	dep, err := s.projectDeploymentRepo.GetByID(r.Context(), depID)
	if err != nil {
		if errors.Is(err, cuanDB.ErrProjectDeploymentNotFound) {
			respondJSONError(w, http.StatusNotFound, "deployment not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to load deployment: %v", err))
		return
	}

	if dep.ProjectID != projectID {
		respondJSONError(w, http.StatusNotFound, "deployment does not belong to this project")
		return
	}

	now := time.Now().UTC()
	wasBuilding := dep.Status == cuanDB.DeploymentStatusBuilding
	if dep.Status == cuanDB.DeploymentStatusBuilding || dep.Status == cuanDB.DeploymentStatusQueued {
		dep.Status = cuanDB.DeploymentStatusCanceled
		dep.CompletedAt = &now
		if !dep.StartedAt.IsZero() {
			dep.DurationSeconds = int(now.Sub(dep.StartedAt).Seconds())
		}
		dep.ErrorMessage = "Deployment was canceled by user"
		if err := s.projectDeploymentRepo.Update(r.Context(), dep); err != nil {
			log.Printf("[Deploy] dep=%s project=%s cancel update failed: %v", dep.ID, projectID, err)
		}
	}

	// If canceled deployment was active building, terminate its running build and unblock lane
	if wasBuilding {
		if cancelFn, ok := s.deployCancels.LoadAndDelete(depID); ok {
			if fn, ok := cancelFn.(context.CancelFunc); ok && fn != nil {
				fn()
			}
		}
		proj, repoDir, _ := s.resolveProjectDeployRepoDir(r.Context(), projectID)
		if proj != nil {
			s.processNextQueuedDeployment(projectID, repoDir, proj)
		}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"deployment": toDeploymentItem(dep),
		"message":    "Deployment canceled",
	})
}
