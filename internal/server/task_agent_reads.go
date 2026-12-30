package server

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// Bound-task scoped reads.
//
// A delegated worker previously had no way to read even its own project's
// task board: list_tasks/get_task rejected every bound session, so workers
// whose approved scope legitimately starts with an inventory check (no
// duplicate active goal, previous phase status, project facts) reported
// blocked, were retried, and blocked again — burning brain quota on the same
// denied read forever. The fix is not Owner credentials in the worker: the
// capability grant itself is the credential, and the server forces every
// read to the bound task's own project(s) and returns compact previews
// only (never other tasks' instructions or notes in full).

func boundTaskProjectIDs(detail *task.TaskDetailResponse) []string {
	if detail == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, id := range append([]string{detail.ProjectID}, detail.ProjectIDs...) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func taskInBoundProjects(t *task.Task, bound map[string]bool) bool {
	if t == nil {
		return false
	}
	if bound[strings.TrimSpace(t.ProjectID)] {
		return true
	}
	for _, id := range t.ProjectIDs {
		if bound[strings.TrimSpace(id)] {
			return true
		}
	}
	return false
}

type boundTaskReadAttempt struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	AttemptNumber int    `json:"attempt_number"`
}

type boundTaskReadItem struct {
	ID            string                `json:"id"`
	Title         string                `json:"title"`
	Status        string                `json:"status"`
	Priority      string                `json:"priority"`
	ProjectID     string                `json:"project_id"`
	ProjectIDs    []string              `json:"project_ids,omitempty"`
	Summary       string                `json:"summary,omitempty"`
	BranchName    string                `json:"branch_name,omitempty"`
	CommitSHA     string                `json:"commit_sha,omitempty"`
	SourceRoomID  string                `json:"source_room_id,omitempty"`
	LatestAttempt *boundTaskReadAttempt `json:"latest_attempt,omitempty"`
	CreatedAt     string                `json:"created_at"`
	UpdatedAt     string                `json:"updated_at"`
}

func boundTaskReadItemFrom(item *task.TaskItemResponse) boundTaskReadItem {
	out := boundTaskReadItem{
		ID: item.ID, Title: item.Title, Status: item.Status, Priority: item.Priority,
		ProjectID: item.ProjectID, ProjectIDs: item.ProjectIDs,
		Summary:    truncateRunesHead(strings.TrimSpace(item.Summary), 240),
		BranchName: item.BranchName, CommitSHA: item.CommitSHA,
		SourceRoomID: item.SourceRoomID,
		CreatedAt:    item.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		UpdatedAt:    item.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if item.LatestAttempt != nil {
		out.LatestAttempt = &boundTaskReadAttempt{ID: item.LatestAttempt.ID, Status: item.LatestAttempt.Status, AttemptNumber: item.LatestAttempt.AttemptNumber}
	}
	return out
}

func parseBoundReadPaging(r *http.Request) (limit, offset int) {
	limit = 20
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = v
	}
	if limit > 100 {
		limit = 100
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v > 0 {
		offset = v
	}
	return limit, offset
}

// GET /api/v1/task-agent/{id}/reads/tasks
func (s *Server) handleTaskAgentReadTasks(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Task reads are unavailable")
		return
	}
	boundIDs := boundTaskProjectIDs(latest)
	effectiveIDs := boundIDs
	if requested := strings.TrimSpace(r.URL.Query().Get("project_id")); requested != "" {
		resolved, ok := s.resolveBoundProjectID(r.Context(), boundIDs, requested)
		if !ok {
			respondJSONError(w, http.StatusForbidden, "A bound task session can only read tasks in its own project")
			return
		}
		effectiveIDs = []string{resolved}
	}
	status := task.NormalizeStatus(r.URL.Query().Get("status"))
	search := strings.ToLower(strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("search"), r.URL.Query().Get("q"))))
	limit, offset := parseBoundReadPaging(r)

	var items []boundTaskReadItem
	seenTasks := map[string]bool{}
	for _, pid := range effectiveIDs {
		rows, err := s.taskSvc.ListTasks(r.Context(), task.TaskFilter{ProjectID: pid})
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "Could not list project tasks")
			return
		}
		for _, row := range rows {
			if seenTasks[row.ID] {
				continue
			}
			seenTasks[row.ID] = true
			if status != "" && !strings.EqualFold(row.Status, status) {
				continue
			}
			// Search only the compact preview fields this endpoint returns;
			// sibling instructions are not an oracle for this scope.
			if search != "" && !strings.Contains(strings.ToLower(row.Title+" "+row.ID+" "+row.Summary), search) {
				continue
			}
			items = append(items, boundTaskReadItemFrom(row))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt != items[j].UpdatedAt {
			return items[i].UpdatedAt > items[j].UpdatedAt
		}
		return items[i].ID < items[j].ID
	})
	totalCount := len(items)
	page := []boundTaskReadItem{}
	if offset < totalCount {
		end := min(offset+limit, totalCount)
		page = items[offset:end]
	}
	hasMore := offset+len(page) < totalCount
	resp := map[string]any{
		"tasks": page, "total": len(page), "total_count": totalCount,
		"limit": limit, "offset": offset, "has_more": hasMore,
		"compact": true, "scope": "bound_project", "project_ids": boundIDs,
	}
	if hasMore {
		resp["next_offset"] = offset + len(page)
	}
	if s.cfg != nil && strings.TrimSpace(s.cfg.CommitSHA) != "" {
		resp["live_release_commit_sha"] = strings.TrimSpace(s.cfg.CommitSHA)
	}
	respondJSON(w, http.StatusOK, resp)
}

// resolveBoundProjectID maps a worker-supplied project reference (ID or
// name, mirroring the Owner surfaces) to one of the bound task's own
// projects. References outside that set never resolve, so a bound session
// cannot probe other projects by name either.
func (s *Server) resolveBoundProjectID(ctx context.Context, boundIDs []string, ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	for _, id := range boundIDs {
		if strings.EqualFold(id, ref) {
			return id, true
		}
	}
	if s.projectSvc == nil {
		return "", false
	}
	for _, id := range boundIDs {
		p, err := s.projectSvc.Get(ctx, id)
		if err != nil || p == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(p.Name), ref) {
			return id, true
		}
	}
	return "", false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// GET /api/v1/task-agent/{id}/reads/tasks/{otherID}
func (s *Server) handleTaskAgentReadTask(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Task reads are unavailable")
		return
	}
	bound := map[string]bool{}
	for _, id := range boundTaskProjectIDs(latest) {
		bound[id] = true
	}
	otherID := strings.TrimSpace(chi.URLParam(r, "otherID"))
	other, err := s.taskSvc.GetTaskDetail(r.Context(), otherID)
	if err != nil || other == nil {
		respondJSONError(w, http.StatusNotFound, "Task not found")
		return
	}
	if !taskInBoundProjects(&other.Task, bound) {
		respondJSONError(w, http.StatusForbidden, "A bound task session can only read tasks in its own project")
		return
	}
	item := boundTaskReadItemFrom(&task.TaskItemResponse{Task: other.Task, LatestAttempt: other.LatestAttempt})
	completeNotePreview := truncateRunesHead(strings.TrimSpace(other.CompleteNote), 600)
	respondJSON(w, http.StatusOK, map[string]any{
		"task": item, "complete_note_preview": completeNotePreview,
		"scope": "bound_project",
	})
}

type boundProjectReadItem struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	RepoURL       string `json:"repo_url,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	LocalPath     string `json:"local_path,omitempty"`
	CloneStatus   string `json:"clone_status,omitempty"`
	// Deployment facts only: the deploy script itself (which may embed
	// credentials) stays an Owner-only read.
	AutoDeploy   bool   `json:"auto_deploy"`
	DeployBranch string `json:"deploy_branch,omitempty"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

func boundProjectReadItemFrom(p *project.ProjectResponse) boundProjectReadItem {
	settings := project.SettingsFromMetadata(p.Metadata)
	return boundProjectReadItem{
		ID: p.ID, Name: p.Name, RepoURL: p.RepoURL, DefaultBranch: p.DefaultBranch,
		LocalPath: p.LocalPath, CloneStatus: p.CloneStatus,
		AutoDeploy: settings.IsAutoDeployEnabled(), DeployBranch: settings.DeployBranch,
		CreatedAt: p.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		UpdatedAt: p.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
}

func (s *Server) resolveWorkspaceProjectID(ctx context.Context, requested string) (string, bool) {
	if s.projectSvc == nil {
		return "", false
	}
	want := strings.TrimSpace(requested)
	if want == "" {
		return "", false
	}
	if p, err := s.projectSvc.Get(ctx, want); err == nil && p != nil {
		return p.ID, true
	}
	if list, err := s.projectSvc.List(ctx); err == nil {
		for _, p := range list {
			if strings.EqualFold(want, strings.TrimSpace(p.ID)) || strings.EqualFold(want, strings.TrimSpace(p.Name)) {
				return p.ID, true
			}
		}
	}
	return "", false
}

// GET /api/v1/task-agent/{id}/reads/projects
func (s *Server) handleTaskAgentReadProjects(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project reads are unavailable")
		return
	}
	list, err := s.projectSvc.List(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not list projects")
		return
	}
	projects := make([]boundProjectReadItem, 0, len(list))
	for _, p := range list {
		projects = append(projects, boundProjectReadItemFrom(p))
	}
	resp := map[string]any{"projects": projects, "total": len(projects), "scope": "bound_project"}
	if s.cfg != nil && strings.TrimSpace(s.cfg.CommitSHA) != "" {
		resp["live_release_commit_sha"] = strings.TrimSpace(s.cfg.CommitSHA)
	}
	respondJSON(w, http.StatusOK, resp)
}

// GET /api/v1/task-agent/{id}/reads/projects/{projectID}
func (s *Server) handleTaskAgentReadProject(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.projectSvc == nil || s.taskSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project reads are unavailable")
		return
	}
	projectID, ok := s.resolveWorkspaceProjectID(r.Context(), chi.URLParam(r, "projectID"))
	if !ok {
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}
	p, err := s.projectSvc.Get(r.Context(), projectID)
	if err != nil || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found")
		return
	}
	item := boundProjectReadItemFrom(p)
	activeTasks := 0
	if rows, err := s.taskSvc.ListTasks(r.Context(), task.TaskFilter{ProjectID: projectID}); err == nil {
		for _, row := range rows {
			switch row.Status {
			case task.TaskStatusBacklog, task.TaskStatusDoing, task.TaskStatusReview, task.TaskStatusQueued:
				activeTasks++
			}
		}
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"project": item, "active_tasks": activeTasks, "scope": "bound_project",
	})
}

// Bound deployment reads: compact history for the bound project only. The
// Owner list payload (webhook secret, reconcile side effects, step logs)
// never crosses into a worker session; workers need to know what is live
// and what shipped recently, not how to redeploy.
type boundDeploymentReadItem struct {
	ID             string `json:"id"`
	ProjectID      string `json:"project_id"`
	CommitSHA      string `json:"commit_sha"`
	ShortSHA       string `json:"short_sha,omitempty"`
	Branch         string `json:"branch,omitempty"`
	Status         string `json:"status"`
	TriggerSource  string `json:"trigger_source,omitempty"`
	ErrorMessage   string `json:"error_message,omitempty"`
	CreatedAt      string `json:"created_at"`
	StartedAt      string `json:"started_at,omitempty"`
	CompletedAt    string `json:"completed_at,omitempty"`
	DurationSecond int    `json:"duration_seconds"`
}

func boundDeploymentReadItemFrom(d *cuanDB.ProjectDeployment) boundDeploymentReadItem {
	item := boundDeploymentReadItem{
		ID: d.ID, ProjectID: d.ProjectID, CommitSHA: d.CommitSHA, ShortSHA: d.ShortSHA,
		Branch: d.Branch, Status: d.Status, TriggerSource: d.TriggerSource,
		DurationSecond: d.DurationSeconds,
		CreatedAt:      d.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if !d.StartedAt.IsZero() {
		item.StartedAt = d.StartedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	if d.CompletedAt != nil && !d.CompletedAt.IsZero() {
		item.CompletedAt = d.CompletedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	item.ErrorMessage = truncateRunesHead(strings.TrimSpace(d.ErrorMessage), 300)
	return item
}

func (s *Server) boundDeploymentProjectID(w http.ResponseWriter, r *http.Request, boundIDs []string) (string, bool) {
	if requested := strings.TrimSpace(r.URL.Query().Get("project_id")); requested != "" {
		resolved, ok := s.resolveWorkspaceProjectID(r.Context(), requested)
		if !ok {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return "", false
		}
		return resolved, true
	}
	if len(boundIDs) == 0 {
		respondJSONError(w, http.StatusBadRequest, "project_id is required")
		return "", false
	}
	return boundIDs[0], true
}

// GET /api/v1/task-agent/{id}/reads/deployments?project_id=<bound project>
func (s *Server) handleTaskAgentReadDeployments(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	projectID, ok := s.boundDeploymentProjectID(w, r, boundTaskProjectIDs(latest))
	if !ok {
		return
	}
	limit, _ := parseBoundReadPaging(r)
	items := []boundDeploymentReadItem{}
	recordedSHA := ""
	if s.projectDeploymentRepo != nil {
		deployments, err := s.projectDeploymentRepo.ListByProjectID(r.Context(), projectID, limit)
		if err != nil {
			respondJSONError(w, http.StatusInternalServerError, "Could not list project deployments")
			return
		}
		for _, d := range deployments {
			if recordedSHA == "" && d.Status == cuanDB.DeploymentStatusSuccess {
				recordedSHA = d.CommitSHA
			}
			items = append(items, boundDeploymentReadItemFrom(d))
		}
	}
	resp := map[string]any{
		"deployments": items, "total": len(items), "project_id": projectID,
		"live_sha": recordedSHA, "recorded_deployment_sha": recordedSHA, "scope": "bound_project",
	}
	respondJSON(w, http.StatusOK, resp)
}

type boundDeploymentStep struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
}

// GET /api/v1/task-agent/{id}/reads/deployments/{depID}?project_id=<bound project>
func (s *Server) handleTaskAgentReadDeployment(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.projectDeploymentRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Deployment reads are unavailable")
		return
	}
	projectID, ok := s.boundDeploymentProjectID(w, r, boundTaskProjectIDs(latest))
	if !ok {
		return
	}
	dep, err := s.projectDeploymentRepo.GetByID(r.Context(), strings.TrimSpace(chi.URLParam(r, "depID")))
	if err != nil || dep == nil {
		respondJSONError(w, http.StatusNotFound, "Deployment not found")
		return
	}
	if dep.ProjectID != projectID {
		respondJSONError(w, http.StatusNotFound, "Deployment does not belong to this project")
		return
	}
	steps := []boundDeploymentStep{}
	for _, step := range dep.Steps {
		steps = append(steps, boundDeploymentStep{
			ID: step.ID, Status: step.Status,
			Summary: truncateRunesHead(strings.TrimSpace(step.Summary), 240),
		})
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"deployment": boundDeploymentReadItemFrom(dep),
		"steps":      steps, "scope": "bound_project",
	})
}
