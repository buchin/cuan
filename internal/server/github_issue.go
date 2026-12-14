package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/buchin/cuan/internal/git"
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
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, git.ErrIssueInvalid):
			status = http.StatusBadRequest
		case errors.Is(err, git.ErrIssuePermission), errors.Is(err, git.ErrAccessDenied):
			status = http.StatusForbidden
		case errors.Is(err, git.ErrIssuesDisabled):
			status = http.StatusConflict
		}
		respondJSONError(w, status, err.Error())
		return
	}
	respondJSON(w, 201, map[string]any{"issue": issue, "issue_scope": git.IssueScopeStatus(scopes)})
}
