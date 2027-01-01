package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/go-chi/chi/v5"
)

type workspaceProjectCatalogItem struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	RepoName          string `json:"repo_name,omitempty"`
	RepoURL           string `json:"repo_url,omitempty"`
	DefaultBranch     string `json:"default_branch,omitempty"`
	CloneStatus       string `json:"clone_status"`
	Synced            bool   `json:"synced"`
	OpenedInWorkspace bool   `json:"opened_in_workspace"`
	Slug              string `json:"slug,omitempty"`
	WorkspacePath     string `json:"workspace_path,omitempty"`
	BranchName        string `json:"branch_name,omitempty"`
	HeadCommit        string `json:"head_commit,omitempty"`
}

func (s *Server) taskIsCustomerScoped(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || strings.TrimSpace(d.SourceRoomID) == "" {
		return false
	}
	return s.isCustomerRoom(ctx, d.SourceRoomID)
}

func (s *Server) taskContainerWorkspaceDir(g taskAgentGrant) string {
	if g.ArtifactRoot != nil && strings.TrimSpace(g.ArtifactRoot.Name()) != "" {
		root := strings.TrimSpace(g.ArtifactRoot.Name())
		if !git.HasGitDir(root) {
			return root
		}
		// Legacy single-repo workspace: place sibling cross-project repos in a
		// dedicated container under the same parent directory without nesting
		// inside the root .git checkout.
		return filepath.Join(filepath.Dir(root), g.TaskID+"-repos")
	}
	if s.cfg != nil && strings.TrimSpace(s.cfg.WorkspacesDir) != "" {
		return filepath.Join(s.cfg.WorkspacesDir, g.TaskID)
	}
	if s.cfg != nil && strings.TrimSpace(s.cfg.ProjectsDir) != "" {
		return filepath.Join(s.cfg.ProjectsDir, "task-workspaces", g.TaskID)
	}
	return ""
}

func (s *Server) resolveAnyActiveProject(ctx context.Context, rawRef string) (*project.ProjectResponse, bool) {
	if s.projectSvc == nil {
		return nil, false
	}
	want := strings.TrimSpace(rawRef)
	if decoded, err := url.PathUnescape(want); err == nil && strings.TrimSpace(decoded) != "" {
		want = strings.TrimSpace(decoded)
	}
	if want == "" {
		return nil, false
	}
	if p, err := s.projectSvc.Get(ctx, want); err == nil && p != nil && !p.IsArchived {
		return p, true
	}
	list, err := s.projectSvc.List(ctx)
	if err != nil {
		return nil, false
	}
	for _, p := range list {
		if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) {
			continue
		}
		if strings.EqualFold(p.ID, want) || strings.EqualFold(p.Name, want) || strings.EqualFold(p.RepoName, want) {
			return p, true
		}
	}
	return nil, false
}

func isProjectRepoSynced(p *project.ProjectResponse) bool {
	if p == nil || strings.TrimSpace(p.LocalPath) == "" {
		return false
	}
	if !git.HasGitDir(p.LocalPath) {
		return false
	}
	if info, err := os.Stat(p.LocalPath); err != nil || !info.IsDir() {
		return false
	}
	return true
}

func (s *Server) taskGitClient() *git.Client {
	return git.NewClient()
}

// GET /api/v1/task-agent/{id}/workspace/projects
func (s *Server) handleTaskAgentWorkspaceProjects(w http.ResponseWriter, r *http.Request) {
	g, d, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskIsCustomerScoped(r.Context(), d) {
		respondJSONError(w, http.StatusForbidden, "cross-project repository access is disabled for customer conversations")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project catalog is unavailable")
		return
	}
	list, err := s.projectSvc.List(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not list projects")
		return
	}
	containerDir := s.taskContainerWorkspaceDir(g)
	openedByProject := make(map[string]git.WorkspaceRepo)
	openedBySlug := make(map[string]git.WorkspaceRepo)
	if containerDir != "" {
		if repos, dErr := s.taskGitClient().DiscoverWorkspaceRepos(r.Context(), containerDir); dErr == nil {
			for _, repo := range repos {
				if repo.ProjectID != "" {
					openedByProject[repo.ProjectID] = repo
				}
				if repo.Slug != "" {
					openedBySlug[strings.ToLower(repo.Slug)] = repo
				}
			}
		}
	}
	items := make([]workspaceProjectCatalogItem, 0, len(list))
	for _, p := range list {
		if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) {
			continue
		}
		synced := isProjectRepoSynced(p)
		status := strings.TrimSpace(p.CloneStatus)
		if synced {
			status = "synced"
		} else if status == "" {
			status = "not_synced"
		}
		item := workspaceProjectCatalogItem{
			ID:            p.ID,
			Name:          p.Name,
			RepoName:      p.RepoName,
			RepoURL:       p.RepoURL,
			DefaultBranch: p.DefaultBranch,
			CloneStatus:   status,
			Synced:        synced,
		}
		slug := git.SafeRepoDirName(p.RepoName, p.Name, p.ID)
		if opened, found := openedByProject[p.ID]; found {
			item.OpenedInWorkspace = true
			item.Slug = opened.Slug
			item.WorkspacePath = opened.Path
			item.BranchName = opened.BranchName
			item.HeadCommit = opened.HeadCommit
		} else if opened, found := openedBySlug[slug]; found {
			item.OpenedInWorkspace = true
			item.Slug = opened.Slug
			item.WorkspacePath = opened.Path
			item.BranchName = opened.BranchName
			item.HeadCommit = opened.HeadCommit
		}
		items = append(items, item)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"container_dir": containerDir,
		"projects":      items,
		"total":         len(items),
		"scope":         "internal_team_all_projects",
	})
}

// POST /api/v1/task-agent/{id}/workspace/projects/{projectRef}/open
func (s *Server) handleTaskAgentWorkspaceProjectOpen(w http.ResponseWriter, r *http.Request) {
	g, d, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskIsCustomerScoped(r.Context(), d) {
		respondJSONError(w, http.StatusForbidden, "cross-project repository access is disabled for customer conversations")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project catalog is unavailable")
		return
	}
	p, found := s.resolveAnyActiveProject(r.Context(), chi.URLParam(r, "projectRef"))
	if !found || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found or archived")
		return
	}
	if !isProjectRepoSynced(p) {
		respondJSONError(w, http.StatusConflict, fmt.Sprintf("Project %q does not have a synced git repository yet", p.Name))
		return
	}
	containerDir := s.taskContainerWorkspaceDir(g)
	if containerDir == "" {
		respondJSONError(w, http.StatusServiceUnavailable, "Task workspace container is unavailable")
		return
	}
	branchName := fmt.Sprintf("task/%s", g.TaskID)
	authorName, authorEmail := "", ""
	if s.cfg != nil {
		authorName = s.cfg.GitAuthorName
		authorEmail = s.cfg.GitAuthorEmail
	}
	// Match real-world `git fetch origin` before opening a cached repository so
	// cross-project reads/edits do not silently start from a stale local cache.
	refreshed := false
	refreshWarning := ""
	if p.RepoURL != "" {
		refreshCtx, cancelRefresh := context.WithTimeout(r.Context(), 15*time.Second)
		if refreshErr := s.projectSvc.RefreshExecutionBase(refreshCtx, p); refreshErr != nil {
			refreshWarning = refreshErr.Error()
		} else {
			refreshed = true
		}
		cancelRefresh()
	}
	repo, err := s.taskGitClient().OpenRepoInContainer(r.Context(), containerDir, git.RepoSpec{
		ProjectID:     p.ID,
		Name:          p.Name,
		RepoName:      p.RepoName,
		RepoURL:       p.RepoURL,
		BaseRepoDir:   p.LocalPath,
		DefaultBranch: p.DefaultBranch,
		BranchName:    branchName,
		AuthorName:    authorName,
		AuthorEmail:   authorEmail,
	})
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Could not open project repository: %v", err))
		return
	}
	resp := map[string]any{
		"container_dir":  containerDir,
		"project_id":     repo.ProjectID,
		"name":           repo.Name,
		"repo_name":      repo.RepoName,
		"repo_url":       repo.RepoURL,
		"slug":           repo.Slug,
		"path":           repo.Path,
		"branch_name":    repo.BranchName,
		"default_branch": repo.DefaultBranch,
		"base_commit":    repo.BaseCommit,
		"head_commit":    repo.HeadCommit,
		"reused":         repo.Reused,
		"refreshed":      refreshed,
	}
	if refreshWarning != "" {
		resp["refresh_warning"] = refreshWarning
	}
	respondJSON(w, http.StatusOK, resp)
}

// syncedProjectsCatalogPrompt builds a concise catalog of all active synced
// repositories for internal team task prompts. Returns empty string for
// customer-facing conversations so internal repositories stay isolated.
func (s *Server) syncedProjectsCatalogPrompt(ctx context.Context, d *task.TaskDetailResponse) string {
	if s.projectSvc == nil || s.taskIsCustomerScoped(ctx, d) {
		return ""
	}
	list, err := s.projectSvc.List(ctx)
	if err != nil || len(list) == 0 {
		return ""
	}
	var lines []string
	for _, p := range list {
		if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) || !isProjectRepoSynced(p) {
			continue
		}
		branch := strings.TrimSpace(p.DefaultBranch)
		if branch == "" {
			branch = "main"
		}
		repoLabel := strings.TrimSpace(p.RepoURL)
		if repoLabel == "" {
			repoLabel = strings.TrimSpace(p.RepoName)
		}
		lines = append(lines, fmt.Sprintf("- %s (%s, %s, branch %s)", p.Name, p.ID, repoLabel, branch))
	}
	if len(lines) == 0 {
		return ""
	}
	return "Cross-project workspace access (internal team): all synced project repositories below are available to open and push on demand inside this task workspace (`cuan repo projects`, `cuan repo open <name-or-id>`, `cuan repo push --project <name-or-id> [--allow-default]`). Never claim a registered synced repository is unavailable just because this task started under another project.\n" + strings.Join(lines, "\n")
}

// POST /api/v1/task-agent/{id}/workspace/projects/{projectRef}/push
func (s *Server) handleTaskAgentWorkspaceProjectPush(w http.ResponseWriter, r *http.Request) {
	g, d, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	if s.taskIsCustomerScoped(r.Context(), d) {
		respondJSONError(w, http.StatusForbidden, "cross-project repository access is disabled for customer conversations")
		return
	}
	if executionpolicy.FromInstructions(d.Instructions).DenyPush {
		respondJSONError(w, http.StatusForbidden, "This task scope forbids pushing. Local work is preserved")
		return
	}
	if s.projectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "Project catalog is unavailable")
		return
	}
	p, found := s.resolveAnyActiveProject(r.Context(), chi.URLParam(r, "projectRef"))
	if !found || p == nil {
		respondJSONError(w, http.StatusNotFound, "Project not found or archived")
		return
	}
	containerDir := s.taskContainerWorkspaceDir(g)
	if containerDir == "" {
		respondJSONError(w, http.StatusServiceUnavailable, "Task workspace container is unavailable")
		return
	}
	var req struct {
		Branch  string `json:"branch"`
		Publish bool   `json:"publish"`
		Slug    string `json:"slug"`
		Path    string `json:"path"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = git.SafeRepoDirName(p.RepoName, p.Name, p.ID)
	}
	absContainer, err := filepath.Abs(containerDir)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not resolve container workspace")
		return
	}
	repoDir := filepath.Join(absContainer, filepath.Base(slug))
	hasCrossRepo := strings.HasPrefix(repoDir, absContainer+string(os.PathSeparator)) && git.HasGitDir(repoDir)
	cleanCanonical := func(dir string) string {
		cleaned := filepath.Clean(dir)
		if resolved, symErr := filepath.EvalSymlinks(cleaned); symErr == nil {
			cleaned = resolved
		}
		return cleaned
	}
	var taskRootDir string
	if d.ProjectID == p.ID && g.ArtifactRoot != nil && strings.TrimSpace(g.ArtifactRoot.Name()) != "" {
		root := strings.TrimSpace(g.ArtifactRoot.Name())
		if git.HasGitDir(root) {
			taskRootDir = root
		}
	}
	if reqPath := strings.TrimSpace(req.Path); reqPath != "" {
		absReq, absErr := filepath.Abs(reqPath)
		if absErr != nil {
			respondJSONError(w, http.StatusBadRequest, "Invalid --path value")
			return
		}
		cleanReq := cleanCanonical(absReq)
		switch {
		case hasCrossRepo && cleanReq == cleanCanonical(repoDir):
			// Explicit path matches the opened cross-project checkout.
		case taskRootDir != "" && cleanReq == cleanCanonical(taskRootDir):
			repoDir = taskRootDir
		default:
			respondJSONError(w, http.StatusConflict, fmt.Sprintf("Requested path %q does not match the active checkout for project %q; refusing to push a different directory", reqPath, p.Name))
			return
		}
	} else if !hasCrossRepo {
		if taskRootDir != "" {
			repoDir = taskRootDir
		} else {
			respondJSONError(w, http.StatusNotFound, fmt.Sprintf("Project %q is not opened in this task workspace", p.Name))
			return
		}
	}
	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		branch = fmt.Sprintf("task/%s", g.TaskID)
	}
	commit, pr, pushErr := s.projectSvc.PushNativeTaskBranch(r.Context(), d.ID, p.ID, d.Instructions, repoDir, branch, req.Publish, d.Title)
	if pushErr != nil {
		respondJSONError(w, http.StatusConflict, pushErr.Error())
		return
	}
	resp := map[string]any{
		"project_id": p.ID,
		"name":       p.Name,
		"repo_name":  p.RepoName,
		"branch":     branch,
		"commit_sha": commit,
		"published":  true,
	}
	if pr != nil && pr.HTMLURL != "" {
		resp["pull_request_url"] = pr.HTMLURL
	}
	respondJSON(w, http.StatusOK, resp)
}
