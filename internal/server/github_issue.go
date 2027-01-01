package server

import (
	"context"
	"log"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// githubAPIBase is the GitHub REST base for the saved-connection GitHub REST calls. Tests point it
// at a fixture server; production keeps the default.
var githubAPIBase = "https://api.github.com"

// handleGitHubIssue creates an issue on an owner/repo the saved connection can
// reach, including public repositories the owner does not administer. It always
// uses the stored Cuan connection, never ambient host credentials, and reports
// a clear message when the token lacks issue permission.
func (s *Server) handleGitHubIssue(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	s.createSavedGitHubIssue(w, r, owner)
}

// createSavedGitHubIssue is the shared core behind the Owner API and the
// project-terminal capability dispatch (which supplies the already-verified
// owner instead of re-validating a login token).
func (s *Server) createSavedGitHubIssue(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	var request struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil {
		respondJSONError(w, 400, "Enter a repository, a title and an optional issue body.")
		return
	}
	ownerName := strings.TrimSpace(request.Owner)
	repoName := strings.TrimSpace(request.Repo)
	if len(ownerName) > 100 || len(repoName) > 100 || len(request.Title) > 256 || len(request.Body) > 60000 {
		respondJSONError(w, 400, "Enter a repository, a title and an optional issue body.")
		return
	}
	path, err := githubConnectionPath(owner)
	if err != nil {
		respondJSONError(w, 503, "GitHub connection storage is unavailable.")
		return
	}
	githubConnectionMu.Lock()
	_, token, scopes, err := git.LoadConnectionWithScopes(path, s.cfg.AuthSecret)
	githubConnectionMu.Unlock()
	if err != nil {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	issueClient := git.NewClient()
	issueClient.SetAPIBaseURL(githubAPIBase)
	issue, err := issueClient.CreateIssue(r.Context(), git.IssueRequest{Owner: ownerName, Repo: repoName, Title: request.Title, Body: request.Body, Token: token})
	if err != nil {
		respondJSONError(w, mapGitHubIssueHTTPStatus(err), err.Error())
		return
	}
	respondJSON(w, 201, map[string]any{"issue": issue, "issue_scope": git.IssueScopeStatus(scopes)})
}

func mapGitHubIssueHTTPStatus(err error) int {
	switch {
	case errors.Is(err, git.ErrIssueInvalid):
		return http.StatusBadRequest
	case errors.Is(err, git.ErrIssuePermission), errors.Is(err, git.ErrAccessDenied):
		return http.StatusForbidden
	case errors.Is(err, git.ErrIssuesDisabled):
		return http.StatusConflict
	default:
		return http.StatusBadGateway
	}
}

// handleGitHubIssueClose closes an open GitHub issue using the Owner's saved
// GitHub connection without accepting raw tokens.
func (s *Server) handleGitHubIssueClose(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	s.closeSavedGitHubIssue(w, r, owner)
}

// closeSavedGitHubIssue is the shared core behind the Owner API and the
// project-terminal capability dispatch.
func (s *Server) closeSavedGitHubIssue(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	var request struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		Number  int    `json:"number"`
		Comment string `json:"comment"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 80<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.Number < 1 || len(request.Comment) > 60000 {
		respondJSONError(w, http.StatusBadRequest, "Enter a repository owner, repo name, issue number, and optional closing comment.")
		return
	}
	_, token, client, status, err := s.loadSavedGitHubConnection(owner)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	closed, err := client.CloseIssue(r.Context(), request.Owner, request.Repo, request.Number, request.Comment, token)
	if err != nil {
		respondJSONError(w, mapGitHubIssueHTTPStatus(err), err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"issue": closed})
}

// handleGitHubPullRequestClose closes an open GitHub pull request using the
// Owner's saved GitHub connection without accepting raw tokens.
func (s *Server) handleGitHubPullRequestClose(w http.ResponseWriter, r *http.Request) {
	owner := s.accountOwner(w, r)
	if owner == "" {
		return
	}
	s.closeSavedGitHubPullRequest(w, r, owner)
}

// closeSavedGitHubPullRequest is the shared core behind the Owner API and the
// project-terminal capability dispatch (which supplies the already-verified
// owner instead of re-validating a login token).
func (s *Server) closeSavedGitHubPullRequest(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	var request struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		Number int    `json:"number"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.Number < 1 {
		respondJSONError(w, http.StatusBadRequest, "Enter a repository owner, repo name, and pull request number.")
		return
	}
	_, token, client, status, err := s.loadSavedGitHubConnection(owner)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	closed, err := client.ClosePullRequest(r.Context(), request.Owner, request.Repo, request.Number, token)
	if err != nil {
		if errors.Is(err, git.ErrRepoNotFound) {
			respondJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		respondJSONError(w, mapGitHubRepoHTTPStatus(err), err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"pull_request": closed})
}

// closeOpenTaskPullRequestOnCancel closes any stale open GitHub PR belonging
// to a cancelled task's head branch using the saved GitHub connection so
// cancelled tasks never accumulate dangling open PRs.
func (s *Server) closeOpenTaskPullRequestOnCancel(ctx context.Context, actor string, detail *task.TaskDetailResponse) {
	if detail == nil || detail.ID == "" || detail.ProjectID == "" || s.projectSvc == nil {
		return
	}
	p, err := s.projectSvc.Get(ctx, detail.ProjectID)
	if err != nil || p == nil || strings.TrimSpace(p.RepoURL) == "" {
		return
	}
	repoOwner, repoName, err := git.ParseGitHubURL(p.RepoURL)
	if err != nil {
		return
	}
	headBranch := strings.TrimSpace(detail.BranchName)
	if headBranch == "" {
		headBranch = "task/" + detail.ID
	}
	ownerID, err := s.resolveTaskAgentOwner(ctx, detail)
	if (err != nil || ownerID == "") && actor != "" {
		ownerID = actor
	}
	if ownerID == "" {
		return
	}
	_, token, client, _, err := s.loadSavedGitHubConnection(ownerID)
	if err != nil || token == "" {
		return
	}
	closed, found, closeErr := client.ClosePullRequestForBranch(ctx, repoOwner, repoName, headBranch, token)
	if closeErr == nil && found && closed != nil && s.taskSvc != nil && s.taskSvc.Store() != nil {
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
			ID:           fmt.Sprintf("github-pr-closed:%s:%d", detail.ID, closed.Number),
			TaskID:       detail.ID,
			ActivityType: "github_pr_closed",
			Author:       "system",
			Message:      "Closed open PR " + closed.HTMLURL + " after task cancellation.",
			CreatedAt:    time.Now().UTC(),
		}); err != nil {
			log.Printf("[github-issue] task=%s pr=%d record pr closed failed: %v", detail.ID, closed.Number, err)
		}
	}
}

func (s *Server) closeOpenTaskPullRequestAsync(ctx context.Context, actor string, detail *task.TaskDetailResponse) {
	if detail == nil {
		return
	}
	bgCtx := context.WithoutCancel(ctx)
	go func() {
		callCtx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		s.closeOpenTaskPullRequestOnCancel(callCtx, actor, detail)
	}()
}
