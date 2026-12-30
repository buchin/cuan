package projectgitapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/buchin/cuan/internal/server/httpresp"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

// Handler exposes project git log, commit detail, and repository push handlers.
type Handler struct {
	ProjectSvc   *project.Service
	TaskSvc      *task.Service
	RequireOwner func(w http.ResponseWriter, r *http.Request) bool
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	httpresp.JSON(w, status, payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	httpresp.Error(w, status, message)
}

func (h *Handler) requireOwner(w http.ResponseWriter, r *http.Request) bool {
	if h.RequireOwner == nil {
		return true
	}
	return h.RequireOwner(w, r)
}

// ProjectCommitItem represents a single Git commit entry in project activity log.
type ProjectCommitItem struct {
	SHA          string `json:"sha"`
	ShortSHA     string `json:"short_sha"`
	AuthorName   string `json:"author_name"`
	AuthorEmail  string `json:"author_email"`
	Date         string `json:"date"`
	RelativeDate string `json:"relative_date"`
	Message      string `json:"message"`
	TaskID       string `json:"task_id,omitempty"`
	TaskRef      string `json:"task_ref,omitempty"`
}

// ProjectGitLogResponse is the JSON response for GET /api/v1/projects/{id}/git-log.
type ProjectGitLogResponse struct {
	ProjectID string              `json:"project_id"`
	Branch    string              `json:"branch"`
	Commits   []ProjectCommitItem `json:"commits"`
	Total     int                 `json:"total"`
}

// CommitFileStat represents file modification stats in a single commit.
type CommitFileStat struct {
	Path       string `json:"path"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
}

// ProjectCommitDetailResponse is the JSON response for GET /api/v1/projects/{id}/commits/{sha}.
type ProjectCommitDetailResponse struct {
	SHA          string           `json:"sha"`
	ShortSHA     string           `json:"short_sha"`
	AuthorName   string           `json:"author_name"`
	AuthorEmail  string           `json:"author_email"`
	Date         string           `json:"date"`
	RelativeDate string           `json:"relative_date"`
	Message      string           `json:"message"`
	Body         string           `json:"body"`
	StatsSummary string           `json:"stats_summary"`
	Files        []CommitFileStat `json:"files"`
	PatchPreview string           `json:"patch_preview,omitempty"`
	TaskID       string           `json:"task_id,omitempty"`
	TaskRef      string           `json:"task_ref,omitempty"`
}

// ParseCommitTask extracts an optional task ID and short ref from an "Apply Task ..." commit message.
func ParseCommitTask(msg string) (string, string) {
	return parseCommitTask(msg)
}

// PublishProjectTaskTerminalCommit pushes a commit from an active Owner terminal task workspace.
func (h *Handler) PublishProjectTaskTerminalCommit(w http.ResponseWriter, r *http.Request, projectID, branch, commit, taskID, attemptID string, allowDefault bool) {
	h.publishProjectTaskTerminalCommit(w, r, projectID, branch, commit, taskID, attemptID, allowDefault)
}

// PublishProjectTerminalCommit pushes a commit from a scoped project terminal workspace.
func (h *Handler) PublishProjectTerminalCommit(w http.ResponseWriter, r *http.Request, id, branch, commit, scope string, allowDefault bool) {
	h.publishProjectTerminalCommit(w, r, id, branch, commit, scope, allowDefault)
}

func parseCommitTask(msg string) (string, string) {
	msg = strings.TrimSpace(msg)
	if strings.HasPrefix(msg, "Apply Task ") {
		rest := strings.TrimPrefix(msg, "Apply Task ")
		colon := strings.Index(rest, ":")
		if colon > 0 {
			taskID := strings.TrimSpace(rest[:colon])
			if strings.HasPrefix(taskID, "msg_") || strings.HasPrefix(taskID, "task_") {
				raw := strings.ReplaceAll(strings.ReplaceAll(taskID, "msg_", ""), "task_", "")
				raw = strings.ReplaceAll(raw, "-", "")
				if len(raw) > 6 {
					raw = raw[:6]
				}
				ref := "#" + strings.ToUpper(raw)
				return taskID, ref
			}
		}
	}
	return "", ""
}

func (h *Handler) resolveProjectRepoDir(ctx context.Context, id string) (*project.ProjectResponse, string, error) {
	if h.ProjectSvc == nil {
		return nil, "", errors.New("project service unavailable")
	}
	proj, err := h.ProjectSvc.Get(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if proj == nil {
		return nil, "", project.ErrProjectNotFound
	}
	workDir := proj.LocalPath
	if wd, e := h.ProjectSvc.ProjectTerminalWorkspace(ctx, proj.ID, proj); e == nil && wd != "" {
		if fi, err := os.Stat(wd); err == nil && fi.IsDir() {
			workDir = wd
		}
	}
	return proj, workDir, nil
}

// GetProjectGitLog returns recent git commits for a project workspace.
func (h *Handler) GetProjectGitLog(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}

	proj, workDir, err := h.resolveProjectRepoDir(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "Failed to load project: "+err.Error())
		return
	}

	defaultBranch := proj.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	branch := strings.TrimSpace(r.URL.Query().Get("branch"))
	if branch == "" {
		branch = defaultBranch
	}
	remoteRef := proj.RepoURL != "" && !git.IsLocalRepositoryURL(proj.RepoURL)
	if remoteRef {
		if err := h.ProjectSvc.RefreshProjectBranch(r.Context(), id, branch); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "Failed to refresh project branch: "+err.Error())
			return
		}
	}

	if workDir == "" {
		respondJSON(w, http.StatusOK, ProjectGitLogResponse{
			ProjectID: id,
			Branch:    branch,
			Commits:   []ProjectCommitItem{},
			Total:     0,
		})
		return
	}
	if fi, err := os.Stat(workDir); err != nil || !fi.IsDir() {
		respondJSON(w, http.StatusOK, ProjectGitLogResponse{
			ProjectID: id,
			Branch:    defaultBranch,
			Commits:   []ProjectCommitItem{},
			Total:     0,
		})
		return
	}

	limit := 50
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		if l, err := strconv.Atoi(rawLimit); err == nil && l > 0 {
			limit = l
			if limit > 200 {
				limit = 200
			}
		}
	}
	args := []string{"-C", workDir, "log", fmt.Sprintf("-n%d", limit), "--format=%H|%h|%an|%ae|%cI|%ar|%s"}
	ref := branch
	if remoteRef {
		ref = "refs/remotes/origin/" + branch
	}
	args = append(args, "--end-of-options", ref)

	cmdCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, "git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if !remoteRef {
			respondJSON(w, http.StatusOK, ProjectGitLogResponse{
				ProjectID: id,
				Branch:    branch,
				Commits:   []ProjectCommitItem{},
				Total:     0,
			})
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "Failed to read project branch history: "+strings.TrimSpace(string(out)))
		return
	}

	commits := make([]ProjectCommitItem, 0)
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 7)
		if len(parts) >= 7 {
			msg := parts[6]
			taskID, taskRef := parseCommitTask(msg)
			commits = append(commits, ProjectCommitItem{
				SHA:          parts[0],
				ShortSHA:     parts[1],
				AuthorName:   parts[2],
				AuthorEmail:  parts[3],
				Date:         parts[4],
				RelativeDate: parts[5],
				Message:      msg,
				TaskID:       taskID,
				TaskRef:      taskRef,
			})
		}
	}

	respondJSON(w, http.StatusOK, ProjectGitLogResponse{
		ProjectID: id,
		Branch:    branch,
		Commits:   commits,
		Total:     len(commits),
	})
}

// GetProjectCommitDetail returns commit metadata, numstat files, and truncated patch preview.
func (h *Handler) GetProjectCommitDetail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sha := strings.TrimSpace(chi.URLParam(r, "sha"))
	if id == "" || sha == "" {
		respondJSONError(w, http.StatusBadRequest, "project id and commit sha are required")
		return
	}

	for _, ch := range sha {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			respondJSONError(w, http.StatusBadRequest, "invalid commit sha format")
			return
		}
	}
	if len(sha) < 4 || len(sha) > 40 {
		respondJSONError(w, http.StatusBadRequest, "invalid commit sha length")
		return
	}

	_, workDir, err := h.resolveProjectRepoDir(r.Context(), id)
	if err != nil {
		if errors.Is(err, project.ErrProjectNotFound) {
			respondJSONError(w, http.StatusNotFound, "Project not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "Failed to load project: "+err.Error())
		return
	}

	if workDir == "" {
		respondJSONError(w, http.StatusNotFound, "Project workspace unavailable")
		return
	}
	if fi, err := os.Stat(workDir); err != nil || !fi.IsDir() {
		respondJSONError(w, http.StatusNotFound, "Project workspace directory not found")
		return
	}

	cmdCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	headerCmd := exec.CommandContext(cmdCtx, "git", "-C", workDir, "show", "-s", "--format=%H|%h|%an|%ae|%cI|%ar|%s", sha)
	headerOut, err := headerCmd.CombinedOutput()
	if err != nil {
		respondJSONError(w, http.StatusNotFound, "Commit not found in project history")
		return
	}
	headerParts := strings.SplitN(strings.TrimSpace(string(headerOut)), "|", 7)
	if len(headerParts) < 7 {
		respondJSONError(w, http.StatusInternalServerError, "Malformed commit header from git")
		return
	}

	fullSHA := headerParts[0]
	shortSHA := headerParts[1]
	authorName := headerParts[2]
	authorEmail := headerParts[3]
	date := headerParts[4]
	relativeDate := headerParts[5]
	msg := headerParts[6]
	taskID, taskRef := parseCommitTask(msg)

	bodyCmd := exec.CommandContext(cmdCtx, "git", "-C", workDir, "show", "-s", "--format=%b", sha)
	bodyOut, _ := bodyCmd.CombinedOutput()
	body := strings.TrimSpace(string(bodyOut))

	statCmd := exec.CommandContext(cmdCtx, "git", "-C", workDir, "show", "--format=", "--shortstat", sha)
	statOut, _ := statCmd.CombinedOutput()
	statsSummary := strings.TrimSpace(string(statOut))

	numstatCmd := exec.CommandContext(cmdCtx, "git", "-C", workDir, "show", "--format=", "--numstat", sha)
	numstatOut, _ := numstatCmd.CombinedOutput()
	files := make([]CommitFileStat, 0)
	numScanner := bufio.NewScanner(strings.NewReader(string(numstatOut)))
	for numScanner.Scan() {
		line := strings.TrimSpace(numScanner.Text())
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) >= 3 {
			ins, _ := strconv.Atoi(parts[0])
			del, _ := strconv.Atoi(parts[1])
			files = append(files, CommitFileStat{
				Path:       parts[2],
				Insertions: ins,
				Deletions:  del,
			})
		}
	}

	patchCmd := exec.CommandContext(cmdCtx, "git", "-C", workDir, "show", "--format=", sha)
	patchOut, _ := patchCmd.CombinedOutput()
	patchLines := strings.Split(string(patchOut), "\n")
	if len(patchLines) > 300 {
		patchLines = append(patchLines[:300], fmt.Sprintf("\n... [%d lines truncated]", len(patchLines)-300))
	}
	patchPreview := strings.Join(patchLines, "\n")

	respondJSON(w, http.StatusOK, ProjectCommitDetailResponse{
		SHA:          fullSHA,
		ShortSHA:     shortSHA,
		AuthorName:   authorName,
		AuthorEmail:  authorEmail,
		Date:         date,
		RelativeDate: relativeDate,
		Message:      msg,
		Body:         body,
		StatsSummary: statsSummary,
		Files:        files,
		PatchPreview: patchPreview,
		TaskID:       taskID,
		TaskRef:      taskRef,
	})
}

// PushProjectRepo pushes a project branch or terminal commit to its remote repository.
func (h *Handler) PushProjectRepo(w http.ResponseWriter, r *http.Request) {
	if !h.requireOwner(w, r) {
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondJSONError(w, http.StatusBadRequest, "project id is required")
		return
	}
	if h.ProjectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service unavailable")
		return
	}

	var body struct {
		Branch            string `json:"branch"`
		AllowDefault      bool   `json:"allow_default"`
		TerminalCommit    string `json:"terminal_commit"`
		TerminalScope     string `json:"terminal_scope"`
		TerminalTaskID    string `json:"terminal_task_id"`
		TerminalAttemptID string `json:"terminal_attempt_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		respondJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.TerminalScope != "" {
		ownerTaskID := terminal.OwnerTaskFromSessionKey(body.TerminalScope)
		if body.TerminalCommit == "" || ownerTaskID == "" || body.TerminalScope != terminal.ProjectSessionKey(id, ownerTaskID) {
			respondJSONError(w, http.StatusBadRequest, "Invalid project terminal scope")
			return
		}
	}
	if body.TerminalCommit != "" {
		if body.TerminalTaskID != "" || body.TerminalAttemptID != "" {
			h.publishProjectTaskTerminalCommit(w, r, id, body.Branch, body.TerminalCommit, body.TerminalTaskID, body.TerminalAttemptID, body.AllowDefault)
			return
		}
		h.publishProjectTerminalCommit(w, r, id, body.Branch, body.TerminalCommit, body.TerminalScope, body.AllowDefault)
		return
	}
	branch, commit, err := h.ProjectSvc.PushProjectBranch(r.Context(), id, body.Branch, body.AllowDefault)
	h.respondProjectPush(w, id, branch, commit, err)
}

func (h *Handler) publishProjectTaskTerminalCommit(w http.ResponseWriter, r *http.Request, projectID, branch, commit, taskID, attemptID string, allowDefault bool) {
	if h.TaskSvc == nil || h.ProjectSvc == nil || taskID == "" || attemptID == "" {
		respondJSONError(w, http.StatusBadRequest, "Invalid Owner terminal task binding")
		return
	}
	detail, err := h.TaskSvc.GetTaskDetail(r.Context(), taskID)
	if err != nil || detail == nil || detail.ProjectID != projectID || !task.IsDedicatedTerminalTitle(detail.Title) || detail.LatestAttempt == nil || detail.LatestAttempt.ID != attemptID || detail.LatestAttempt.Status != task.AttemptStatusRunning {
		respondJSONError(w, http.StatusConflict, "The Owner terminal task or attempt is no longer active")
		return
	}
	projectContext, err := h.ProjectSvc.TaskContext(r.Context(), projectID, detail.Instructions)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	workspace, err := h.ProjectSvc.ExistingTaskExecutionWorkspace(r.Context(), taskID, detail.Instructions, projectContext)
	if err != nil {
		respondJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	branch, commit, err = h.ProjectSvc.PushProjectTerminalWorkspaceBranch(r.Context(), projectID, branch, commit, workspace, allowDefault)
	h.respondProjectPush(w, projectID, branch, commit, err)
}

func (h *Handler) publishProjectTerminalCommit(w http.ResponseWriter, r *http.Request, id, branch, commit, scope string, allowDefault bool) {
	if h.ProjectSvc == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "project service unavailable")
		return
	}
	branch, commit, err := h.ProjectSvc.PushProjectTerminalBranch(r.Context(), id, branch, commit, scope, allowDefault)
	h.respondProjectPush(w, id, branch, commit, err)
}

func (h *Handler) respondProjectPush(w http.ResponseWriter, id, branch, commit string, err error) {
	if err != nil {
		switch {
		case errors.Is(err, project.ErrProjectNotFound):
			respondJSONError(w, http.StatusNotFound, "Project not found")
		case errors.Is(err, git.ErrDefaultBranchProtected), errors.Is(err, git.ErrProjectDefaultBranchRequiresAuthorization), errors.Is(err, project.ErrGitHubConnectionRequired):
			respondJSONError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, git.ErrRemoteBranchDiverged):
			respondJSONError(w, http.StatusConflict, err.Error())
		default:
			respondJSONError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"pushed":     true,
		"project_id": id,
		"branch":     branch,
		"commit":     commit,
	})
}
