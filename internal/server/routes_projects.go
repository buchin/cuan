package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// registerProjectRoutes mounts all project CRUD and configuration endpoints on the protected router.
func (s *Server) registerProjectRoutes(pr chi.Router) {
	// Projects endpoints (T3)
	pr.Get("/projects", s.handleListProjects)
	pr.Post("/projects", s.handleConnectProject)
	pr.Get("/projects/{id}", s.handleGetProject)
	pr.Patch("/projects/{id}/settings", s.handleProjectSettings)
	pr.Get("/projects/{id}/resources", s.handleProjectResourceCatalog)
	pr.Put("/projects/{id}/resource-access", s.handleProjectResourceAccessMode)
	pr.Post("/projects/{id}/resource-grants", s.handleProjectResourceGrant)
	pr.Post("/projects/{id}/resource-revoke", s.handleProjectResourceRevoke)
	pr.Get("/projects/{id}/resource-audit", s.handleProjectResourceAudit)
	pr.Post("/projects/{id}/resources/migrate", s.handleProjectResourceMigrate)
	pr.Post("/projects/{id}/resources/rollback", s.handleProjectResourceRollback)
	pr.Post("/projects/{id}/ssh-keys/generate", s.handleProjectGenerateSSHKey)
	pr.Post("/ssh-keys/generate", s.handleProjectGenerateSSHKey)
	pr.Post("/projects/{id}/sync", s.handleSyncProject)
	pr.Get("/projects/{id}/export", s.handleExportProject)
	pr.Delete("/projects/{id}", s.handleDeleteProject)
	pr.Get("/projects/{id}/branches", s.handleGetProjectBranches)
	pr.Get("/projects/{id}/git-log", s.handleGetProjectGitLog)
	pr.Get("/projects/{id}/activity", s.handleGetProjectGitLog)
	pr.Get("/projects/{id}/commits/{sha}", s.handleGetProjectCommitDetail)
	pr.Post("/projects/{id}/repo/push", s.handlePushProjectRepo)
	pr.Post("/projects/{id}/terminal/send-email", s.handleProjectTerminalSendEmail)
	pr.Get("/projects/{id}/repo/worktree-patch", s.handleProjectWorktreePatch)
	pr.Get("/projects/{id}/deployments", s.handleGetProjectDeployments)
	pr.Get("/projects/{id}/server-metrics", s.handleGetProjectServerMetrics)
	pr.Post("/projects/{id}/deployments", s.handleTriggerProjectDeployment)
	pr.Get("/projects/{id}/deployments/{dep_id}", s.handleGetProjectDeploymentDetail)
	pr.Post("/projects/{id}/deployments/{dep_id}/cancel", s.handleCancelProjectDeployment)
	pr.Get("/projects/{id}/deployment-config", s.handleGetProjectDeploymentConfig)
	pr.Put("/projects/{id}/deployment-config", s.handleUpdateProjectDeploymentConfig)
	pr.Patch("/projects/{id}/modules", s.handleUpdateProjectModules)
	pr.Put("/projects/{id}/modules", s.handleUpdateProjectModules)
	pr.Patch("/projects/{id}/archive", s.handleArchiveProject)
	pr.Post("/projects/{id}/archive", s.handleArchiveProject)
	pr.Patch("/projects/{id}/unarchive", s.handleUnarchiveProject)
	pr.Post("/projects/{id}/unarchive", s.handleUnarchiveProject)
	pr.Patch("/projects/{id}/restore", s.handleUnarchiveProject)
	pr.Post("/projects/{id}/restore", s.handleUnarchiveProject)
	pr.Post("/projects/{id}/reconcile", s.handleReconcileProject)
}

func (s *Server) isProjectLaneActive(ctx context.Context, projectID string, lane string, excludeTaskID string) bool {
	if projectID == "" {
		return false
	}
	if s.terminalManager != nil {
		if active, err := s.terminalManager.ProjectLaneActive(projectID, lane); err == nil && active {
			return true
		}
	}
	if s.taskSvc != nil {
		if active, err := s.taskSvc.IsProjectLaneActive(ctx, projectID, lane, excludeTaskID); err == nil && active {
			return true
		}
	}
	return false
}

func (s *Server) isProjectActive(ctx context.Context, projectID string, excludeTaskID string) bool {
	return s.isProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, excludeTaskID)
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	archivedParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("archived")))
	includeArchivedParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("include_archived")))
	statusParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))

	// Resolve archive filter: push predicate to database, avoid in-memory scanning.
	var filter project.ArchivedFilter
	if archivedParam == "true" || statusParam == "archived" {
		filter = project.ArchivedFilterOnly
	} else if archivedParam == "all" || includeArchivedParam == "true" || statusParam == "all" {
		filter = project.ArchivedFilterAll
	} else {
		filter = project.ArchivedFilterActive
	}

	projects, err := s.projectSvc.ListFiltered(r.Context(), filter)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to list projects: %v", err))
		return
	}
	if projects == nil {
		projects = []*project.ProjectListItem{}
	}

	counts, err := s.readTaskCounts(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not load project task progress. Try again.")
		return
	}
	for _, p := range projects {
		c := counts.Projects[p.ID]
		p.TaskProgress = &project.TaskProgress{Total: c.Total - c.Canceled, Done: c.Done, Active: c.Active, Queued: c.Queued, Review: c.Review, Blocked: c.Failed, Canceled: c.Canceled}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"projects": projects,
		"total":    len(projects),
	})
}

func (s *Server) handleArchiveProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	res, err := s.projectSvc.Archive(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to archive project: %v", err))
		return
	}

	if s.projectRepo != nil {
		_ = s.projectRepo.ArchiveProject(r.Context(), id)
	}

	respondJSON(w, http.StatusOK, res)
}

func (s *Server) handleUnarchiveProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	res, err := s.projectSvc.Unarchive(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to unarchive project: %v", err))
		return
	}

	if s.projectRepo != nil {
		_ = s.projectRepo.UnarchiveProject(r.Context(), id)
	}

	respondJSON(w, http.StatusOK, res)
}

func (s *Server) handleConnectProject(w http.ResponseWriter, r *http.Request) {
	var req project.ConnectProjectRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.RepoURL) == "" {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			respondJSONError(w, http.StatusBadRequest, "project name is required")
			return
		}
		id := "proj_" + strings.ReplaceAll(cuanDB.GenerateUUID(), "-", "")
		res, err := s.projectSvc.CreateManagedWorkspace(r.Context(), id, name)
		if err != nil {
			if errors.Is(err, project.ErrReservedProjectName) {
				respondJSONError(w, http.StatusBadRequest, "Project name is reserved for the system.")
				return
			}
			if errors.Is(err, project.ErrProjectAlreadyExists) {
				respondJSONError(w, http.StatusConflict, "A project with this name already exists.")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "Could not create project workspace: "+err.Error())
			return
		}
		respondJSON(w, http.StatusCreated, res)
		return
	}

	res, err := s.projectSvc.Connect(r.Context(), req)
	if err != nil {
		if errors.Is(err, git.ErrInvalidRepoURL) {
			respondJSONError(w, http.StatusBadRequest, "Invalid GitHub repository URL. Use 'https://github.com/owner/repo' or 'owner/repo'.")
			return
		}
		if errors.Is(err, git.ErrRepoNotFound) {
			respondJSONError(w, http.StatusNotFound, "Repository not found. Check its name and make sure the GitHub account connected in Settings > Integrations has access.")
			return
		}
		if errors.Is(err, git.ErrAccessDenied) {
			respondJSONError(w, http.StatusForbidden, "GitHub could not grant access to this repository. Reconnect GitHub in Settings > Integrations with an account that has access, then try again.")
			return
		}
		if errors.Is(err, project.ErrProjectAlreadyExists) {
			respondJSONError(w, http.StatusConflict, "This GitHub repository is already connected to a Cuan project.")
			return
		}
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") {
			respondJSONError(w, http.StatusGatewayTimeout, "Connecting to GitHub timed out. Please check your repository access and try again.")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Could not connect repository: %v", err))
		return
	}

	respondJSON(w, http.StatusCreated, res)
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := s.projectSvc.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get project: %v", err))
		return
	}
	progress, err := s.readProjectTaskProgress(r.Context(), p.ID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not load project task progress. Try again.")
		return
	}
	p.TaskProgress = progress
	respondJSON(w, http.StatusOK, p)
}

func (s *Server) handleSyncProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	res, err := s.projectSvc.Sync(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSON(w, http.StatusBadRequest, map[string]interface{}{
			"error":   fmt.Sprintf("Sync failed: %v", err),
			"project": res,
		})
		return
	}
	respondJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	err := s.projectSvc.Delete(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to delete project: %v", err))
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"message": "Project removed from Cuan. The remote GitHub repository is preserved.",
		"id":      id,
	})
}

func (s *Server) handleGetProjectBranches(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	branches, defaultBranch, err := s.projectSvc.GetBranches(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get branches: %v", err))
		return
	}
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"branches":       branches,
		"default_branch": defaultBranch,
	})
}

func (s *Server) handleUpdateProjectModules(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	var payload struct {
		EnabledModules []string `json:"enabled_modules"`
		Modules        []string `json:"modules"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	mods := payload.EnabledModules
	if len(mods) == 0 && len(payload.Modules) > 0 {
		mods = payload.Modules
	}

	res, err := s.projectSvc.UpdateModules(r.Context(), id, mods)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to update project modules: %v", err))
		return
	}

	respondJSON(w, http.StatusOK, res)
}

func (s *Server) handleReconcileProject(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	if projectID == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	now := time.Now().UTC()
	var interruptedCount int
	if s.runnerSvc != nil {
		if interrupted, err := s.runnerSvc.ReconcileExpiredLeases(r.Context()); err == nil {
			interruptedCount = len(interrupted)
		}
	}
	if s.taskSvc != nil {
		if err := s.taskSvc.ReconcileOrphanLaunches(r.Context(), now, s.isTaskActiveOnHost); err != nil {
			log.Printf("[projects] reconcile orphan launches failed project=%s: %v", projectID, err)
		}
	}
	s.kickTaskLaunches()
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status":            "reconciled",
		"project_id":        projectID,
		"interrupted_count": interruptedCount,
	})
}

// handleExportProject streams a zip of the project files, a sanitized manifest,
// and a deploy guide. Secrets and the stored token are excluded.
func (s *Server) handleExportProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := s.projectSvc.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get project: %v", err))
		return
	}
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, p.Name)
	if name == "" {
		name = "project"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-export.zip"`, name))
	w.Header().Set("Cache-Control", "no-store")
	full := &project.Project{
		ID:            p.ID,
		Name:          p.Name,
		RepoURL:       p.RepoURL,
		DefaultBranch: p.DefaultBranch,
		LocalPath:     p.LocalPath,
		ProjectType:   p.ProjectType,
		Metadata:      p.Metadata,
	}
	if err := project.WriteExport(w, full, time.Now()); err != nil {
		// Headers are already sent; the truncated zip signals failure to the client.
		return
	}
}
