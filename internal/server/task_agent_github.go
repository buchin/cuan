package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

func (s *Server) resolveTaskAgentOwner(ctx context.Context, latest *task.TaskDetailResponse) (string, error) {
	owner, err := s.taskArtifactOwner(ctx, latest)
	if err != nil && latest != nil && latest.SourceRoomID == "" && s.authSvc != nil {
		owner, err = s.authSvc.OwnerID(ctx)
	}
	return owner, err
}

// handleTaskAgentGitHubRepositoryInspect inspects only this task's bound
// project repository (or candidate repository name under the Owner's saved
// GitHub connection when unbound) without exposing tokens.
func (s *Server) handleTaskAgentGitHubRepositoryInspect(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if s.projectSvc == nil || latest.ProjectID == "" || latest.ProjectID == "default" {
		respondJSONError(w, 409, "A named project is required before inspecting a GitHub repository.")
		return
	}
	p, err := s.projectSvc.Get(r.Context(), latest.ProjectID)
	if err != nil || p == nil {
		respondJSONError(w, 404, "Task project could not be found.")
		return
	}
	requestedName := strings.TrimSpace(r.URL.Query().Get("name"))
	if requestedName != "" && !git.IsValidGitHubRepoName(requestedName) {
		respondJSONError(w, 400, "Enter a valid single GitHub repository name.")
		return
	}
	ownerID, err := s.resolveTaskAgentOwner(r.Context(), latest)
	if err != nil || ownerID == "" {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	var repoOwner, repoName string
	connected := strings.TrimSpace(p.RepoURL) != ""
	if connected {
		var pErr error
		repoOwner, repoName, pErr = git.ParseGitHubURL(p.RepoURL)
		if pErr != nil {
			respondJSONError(w, 409, "This project is not connected to a GitHub repository.")
			return
		}
		if requestedName != "" && !strings.EqualFold(requestedName, repoName) {
			respondJSONError(w, 403, "Bound repository inspection is limited to this project's connected repository.")
			return
		}
	} else {
		repoName = requestedName
		if repoName == "" {
			repoName = strings.TrimSpace(p.Name)
		}
	}
	inspected, account, status, err := s.inspectGitHubRepoFromSavedConnection(r.Context(), ownerID, repoOwner, repoName, p.DefaultBranch)
	if err != nil {
		if status == http.StatusConflict && errors.Is(err, errGitHubNotConnected) {
			if rErr := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, false); rErr != nil {
				log.Printf("[task-agent] record github prereq(false) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, rErr)
			}
			respondJSON(w, 409, map[string]any{"error": err.Error(), "code": "github_connection_required", "connect_url": "/settings/integrations/github?return_to=" + taskWebPath(latest.ProjectID, g.TaskID)})
			return
		}
		respondJSONError(w, status, err.Error())
		return
	}
	if err := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, true); err != nil {
		log.Printf("[task-agent] record github prereq(true) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, err)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"project_id":      p.ID,
		"connected":       connected,
		"repo_url":        p.RepoURL,
		"clone_status":    p.CloneStatus,
		"github_login":    account.Login,
		"exists":          inspected.Exists,
		"empty":           inspected.Empty,
		"private":         inspected.Private,
		"full_name":       inspected.FullName,
		"html_url":        inspected.HTMLURL,
		"default_branch":  inspected.DefaultBranch,
		"visibility":      inspected.Visibility,
		"language":        inspected.Language,
		"size":            inspected.Size,
		"created_at":      inspected.CreatedAt,
		"remote_ref":      inspected.RemoteRef,
		"remote_head_sha": inspected.RemoteHeadSHA,
	})
}

// handleTaskAgentGitHubRepositoryMetadata reads only public repository facts
// through the Owner's connection, and only for an explicitly read-only task.
func (s *Server) handleTaskAgentGitHubRepositoryMetadata(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	owner, repo := strings.TrimSpace(chi.URLParam(r, "owner")), strings.TrimSpace(chi.URLParam(r, "repo"))
	if !git.IsValidGitHubRepoName(owner) || !git.IsValidGitHubRepoName(repo) || strings.Contains(owner, "..") || strings.Contains(repo, "..") {
		respondJSONError(w, http.StatusBadRequest, "Invalid GitHub owner or repository name.")
		return
	}
	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, http.StatusConflict, "This task has no owner GitHub connection scope.")
		return
	}
	_, token, client, status, err := s.loadSavedGitHubConnection(ownerID)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	repoInfo, err := client.GetRepository(r.Context(), owner, repo, token)
	if err != nil {
		status := mapGitHubRepoHTTPStatus(err)
		respondJSONError(w, status, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"full_name": repoInfo.FullName, "default_branch": repoInfo.DefaultBranch,
		"private": repoInfo.Private, "visibility": repoInfo.Visibility,
		"language": repoInfo.Language, "size": repoInfo.Size, "created_at": repoInfo.CreatedAt,
		"scope": "task_read_only",
	})
}

const taskAgentArchiveTimeout = 10 * time.Minute

func isTaskAgentArchiveRequest(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 8 {
		return false
	}
	return parts[0] == "api" && parts[1] == "v1" && parts[2] == "task-agent" && parts[3] != "" &&
		parts[4] == "github" && parts[5] == "archive" && parts[6] != "" && parts[7] != ""
}

// handleTaskAgentGitHubArchive streams a private GitHub repository archive
// through the Owner's saved connection for any authenticated task session
// (read-only operation, never exposes the GitHub token).
func (s *Server) handleTaskAgentGitHubArchive(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	owner, repo := strings.TrimSpace(chi.URLParam(r, "owner")), strings.TrimSuffix(strings.TrimSpace(chi.URLParam(r, "repo")), ".git")
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format == "" {
		format = "tarball"
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if !git.IsValidGitHubRepoName(owner) || !git.IsValidGitHubRepoName(repo) || (format != "tarball" && format != "zipball") || len(ref) > 255 {
		respondJSONError(w, http.StatusBadRequest, "Invalid GitHub repository archive request.")
		return
	}
	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, http.StatusConflict, "This task has no owner GitHub connection scope.")
		return
	}
	_, token, _, status, err := s.loadSavedGitHubConnection(ownerID)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	client := git.NewArchiveClient()
	client.SetAPIBaseURL(githubAPIBase)
	ctx, cancel := context.WithTimeout(r.Context(), taskAgentArchiveTimeout)
	defer cancel()
	archive, err := client.OpenRepositoryArchive(ctx, owner, repo, format, ref, token)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, git.ErrRepoInvalid) {
			status = http.StatusBadRequest
		} else if errors.Is(err, git.ErrAccessDenied) {
			status = http.StatusForbidden
		} else if errors.Is(err, git.ErrRepoNotFound) {
			status = http.StatusNotFound
		}
		respondJSONError(w, status, err.Error())
		return
	}
	defer archive.Body.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(taskAgentArchiveTimeout))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s-%s.%s", owner, repo, map[string]string{"tarball": "tar.gz", "zipball": "zip"}[format]))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, archive.Body)
}

// handleTaskAgentGitHubRepositoryCreate creates a repository under the Owner's
// saved GitHub connection and connects it to this task's currently unbound
// project when the task's publication policy allows pushing.
func (s *Server) handleTaskAgentGitHubRepositoryCreate(w http.ResponseWriter, r *http.Request) {
	g, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	limits, policyErr := s.taskSvc.AttemptPublicationPolicy(r.Context(), g.TaskID, g.AttemptID)
	if policyErr != nil {
		respondJSONError(w, 503, "Task publication limits are unavailable")
		return
	}
	if limits.DenyPush || limits.ReadOnlyRepository {
		respondJSONError(w, 403, "This task scope forbids creating or pushing repositories.")
		return
	}
	if s.projectSvc == nil || latest.ProjectID == "" || latest.ProjectID == "default" {
		respondJSONError(w, 409, "A named project is required before connecting a GitHub repository.")
		return
	}
	var request struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Private     *bool  `json:"private"`
	}
	if r.Body != nil {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
			respondJSONError(w, 400, "Enter valid repository details (name, description, private).")
			return
		}
	}
	p, err := s.projectSvc.Get(r.Context(), latest.ProjectID)
	if err != nil || p == nil {
		respondJSONError(w, 404, "Task project could not be found.")
		return
	}
	if existing := strings.TrimSpace(p.RepoURL); existing != "" {
		respondJSONError(w, 409, "This project is already connected to "+existing)
		return
	}
	repoName := strings.TrimSpace(request.Name)
	if repoName == "" {
		repoName = strings.TrimSpace(p.Name)
	}
	isPrivate := true
	if request.Private != nil {
		isPrivate = *request.Private
	}
	owner, err := s.resolveTaskAgentOwner(r.Context(), latest)
	if err != nil || owner == "" {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	repo, status, err := s.createGitHubRepoFromSavedConnection(r.Context(), owner, repoName, request.Description, isPrivate, false, true)
	if err != nil {
		if status == http.StatusConflict && errors.Is(err, errGitHubNotConnected) {
			if rErr := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, false); rErr != nil {
				log.Printf("[task-agent] record github prereq(false) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, rErr)
			}
			respondJSON(w, 409, map[string]any{"error": err.Error(), "code": "github_connection_required", "connect_url": "/settings/integrations/github?return_to=" + taskWebPath(latest.ProjectID, g.TaskID)})
			return
		}
		respondJSONError(w, status, err.Error())
		return
	}
	updated, err := s.projectSvc.ConnectEmptyRepository(r.Context(), latest.ProjectID, repo.HTMLURL, repo.DefaultBranch)
	if err != nil {
		respondJSONError(w, 409, err.Error())
		return
	}
	if err := s.taskSvc.RecordGitHubPrerequisite(r.Context(), g.TaskID, g.AttemptID, true); err != nil {
		log.Printf("[task-agent] record github prereq(true) failed task=%s attempt=%s: %v", g.TaskID, g.AttemptID, err)
	}
	respondJSON(w, 201, map[string]any{"repository": repo, "project_id": updated.ID, "repo_url": updated.RepoURL, "default_branch": updated.DefaultBranch})
}

// seedRemoteBundleWorkspace creates a clean local task workspace cloned from the
// project's repository so remote runners (e.g. instabox) can publish an
// incremental git bundle even on a task's very first attempt.
func (s *Server) seedRemoteBundleWorkspace(ctx context.Context, taskID, projectID string) (*os.Root, error) {
	if s.projectSvc == nil || s.cfg.WorkspacesDir == "" {
		return nil, errors.New("workspaces directory or project service unavailable")
	}
	if taskID == "" || strings.ContainsAny(taskID, "/\\") || taskID == "." || taskID == ".." {
		return nil, errors.New("invalid task id")
	}
	p, err := s.projectSvc.Get(ctx, projectID)
	if err != nil || p == nil || strings.TrimSpace(p.LocalPath) == "" {
		return nil, errors.New("project local repository is unavailable")
	}
	base, err := filepath.EvalSymlinks(s.cfg.WorkspacesDir)
	if err != nil {
		if mkErr := os.MkdirAll(s.cfg.WorkspacesDir, 0o755); mkErr != nil {
			return nil, fmt.Errorf("create workspaces dir: %w", mkErr)
		}
		base, err = filepath.EvalSymlinks(s.cfg.WorkspacesDir)
		if err != nil {
			return nil, err
		}
	}
	dest := filepath.Join(base, taskID)
	if info, statErr := os.Lstat(dest); statErr == nil && info.IsDir() {
		return os.OpenRoot(dest)
	}
	cmd := exec.CommandContext(ctx, "git", "clone", "--shared", "--no-tags", p.LocalPath, dest)
	if out, cloneErr := cmd.CombinedOutput(); cloneErr != nil {
		_ = os.RemoveAll(dest)
		return nil, fmt.Errorf("seed clone failed: %s (%w)", strings.TrimSpace(string(out)), cloneErr)
	}
	return os.OpenRoot(dest)
}
