package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// Read-only GitHub listing over the saved Cuan connection. Both the Owner API
// handler and the bound-task handler below load the decrypted saved token
// server-side; the token never reaches the task shell, CLI argv, or logs, and
// no ambient host credential (gh login, GH_TOKEN/GITHUB_TOKEN) is consulted.

func githubReadTarget(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	ownerName := strings.TrimSpace(r.URL.Query().Get("owner"))
	repoName := strings.TrimSpace(r.URL.Query().Get("repo"))
	if len(ownerName) > 100 || len(repoName) > 100 || ownerName == "" || repoName == "" {
		respondJSONError(w, 400, "Enter a repository as owner and repo.")
		return "", "", false
	}
	return ownerName, repoName, true
}

func respondGitHubListError(w http.ResponseWriter, err error) {
	if errors.Is(err, git.ErrIssueInvalid) {
		respondJSONError(w, 400, "Enter a repository as owner and repo.")
		return
	}
	var apiErr *git.GitHubAPIError
	if errors.As(err, &apiErr) {
		// Surface GitHub's own status and message verbatim: a 401/403 or
		// rate limit must never masquerade as an empty open list.
		respondJSONError(w, http.StatusBadGateway, apiErr.Error())
		return
	}
	respondJSONError(w, http.StatusBadGateway, err.Error())
}

func (s *Server) listSavedGitHubPulls(w http.ResponseWriter, r *http.Request, ownerID, ownerName, repoName string) {
	path, err := githubConnectionPath(ownerID)
	if err != nil {
		respondJSONError(w, 503, "GitHub connection storage is unavailable.")
		return
	}
	githubConnectionMu.Lock()
	_, token, err := git.LoadConnection(path, s.cfg.AuthSecret)
	githubConnectionMu.Unlock()
	if err != nil {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	client := git.NewClient()
	client.SetAPIBaseURL(githubAPIBase)
	prs, err := client.ListOpenPullRequests(r.Context(), ownerName, repoName, token)
	if err != nil {
		respondGitHubListError(w, err)
		return
	}
	respondJSON(w, 200, map[string]any{
		"repository":    ownerName + "/" + repoName,
		"pull_requests": prs,
		"count":         len(prs),
	})
}

func (s *Server) listSavedGitHubIssues(w http.ResponseWriter, r *http.Request, ownerID, ownerName, repoName string) {
	path, err := githubConnectionPath(ownerID)
	if err != nil {
		respondJSONError(w, 503, "GitHub connection storage is unavailable.")
		return
	}
	githubConnectionMu.Lock()
	_, token, err := git.LoadConnection(path, s.cfg.AuthSecret)
	githubConnectionMu.Unlock()
	if err != nil {
		respondJSONError(w, 409, "Connect GitHub in Settings first.")
		return
	}
	client := git.NewClient()
	client.SetAPIBaseURL(githubAPIBase)
	issues, err := client.ListOpenIssues(r.Context(), ownerName, repoName, token)
	if err != nil {
		respondGitHubListError(w, err)
		return
	}
	respondJSON(w, 200, map[string]any{
		"repository": ownerName + "/" + repoName,
		"issues":     issues,
		"count":      len(issues),
	})
}

// handleGitHubPullRequests lists open PRs on any repository the saved owner
// connection can reach, mirroring handleGitHubIssue's saved-token contract.
func (s *Server) handleGitHubPullRequests(w http.ResponseWriter, r *http.Request) {
	ownerID := s.accountOwner(w, r)
	if ownerID == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ownerName, repoName, ok := githubReadTarget(w, r)
	if !ok {
		return
	}
	s.listSavedGitHubPulls(w, r, ownerID, ownerName, repoName)
}

// handleGitHubIssuesList lists open issues (PRs excluded) on any repository
// the saved owner connection can reach.
func (s *Server) handleGitHubIssuesList(w http.ResponseWriter, r *http.Request) {
	ownerID := s.accountOwner(w, r)
	if ownerID == "" {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ownerName, repoName, ok := githubReadTarget(w, r)
	if !ok {
		return
	}
	s.listSavedGitHubIssues(w, r, ownerID, ownerName, repoName)
}

// handleTaskAgentGitHubPulls serves a bound task session's read-only PR audit.
// The capability grant already binds the session to one task; additionally the
// repository is fixed to that task's registered project repository so the
// session cannot browse unrelated repositories with the owner's connection.
func (s *Server) handleTaskAgentGitHubPulls(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ownerName, repoName, ok := s.boundTaskRepoTarget(w, r, latest)
	if !ok {
		return
	}
	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, 409, "This task has no owner GitHub connection scope.")
		return
	}
	s.listSavedGitHubPulls(w, r, ownerID, ownerName, repoName)
}

func (s *Server) handleTaskAgentGitHubIssues(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ownerName, repoName, ok := s.boundTaskRepoTarget(w, r, latest)
	if !ok {
		return
	}
	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, 409, "This task has no owner GitHub connection scope.")
		return
	}
	s.listSavedGitHubIssues(w, r, ownerID, ownerName, repoName)
}

// boundTaskRepoTarget resolves the task's registered project repository. A
// bound task session may read only that repository through the saved owner
// connection; anything else is an explicit scope error, never a fallback to
// ambient host credentials.
func (s *Server) boundTaskRepoTarget(w http.ResponseWriter, r *http.Request, latest *task.TaskDetailResponse) (string, string, bool) {
	if s.projectSvc == nil || latest == nil || latest.ProjectID == "" {
		respondJSONError(w, 409, "This task is not bound to a repository.")
		return "", "", false
	}
	project, err := s.projectSvc.Get(r.Context(), latest.ProjectID)
	if err != nil || project == nil || strings.TrimSpace(project.RepoURL) == "" {
		respondJSONError(w, 409, "This task's project has no GitHub repository.")
		return "", "", false
	}
	ownerName, repoName, err := git.ParseGitHubURL(project.RepoURL)
	if err != nil {
		respondJSONError(w, 409, "This task's project repository is not a GitHub repository.")
		return "", "", false
	}
	return ownerName, repoName, true
}
