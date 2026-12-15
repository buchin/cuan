package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	ErrIssuePermission = errors.New("the saved GitHub connection cannot create issues on this repository; reconnect GitHub with repo (or public_repo) scope, or grant Issues write access if you use a fine-grained token")
	ErrIssuesDisabled  = errors.New("issues are disabled on this repository")
	ErrIssueInvalid    = errors.New("the issue needs a repository (owner/repo), a title and optional body")
)

// IssueRequest describes one GitHub issue to create with a saved connection.
type IssueRequest struct {
	Owner string
	Repo  string
	Title string
	Body  string
	Token string
}

// IssueResult is the created issue identity returned by GitHub.
type IssueResult struct {
	Number    int    `json:"number"`
	HTMLURL   string `json:"html_url"`
	Title     string `json:"title"`
	State     string `json:"state"`
	RepoOwner string `json:"-"`
	RepoName  string `json:"-"`
}

var issueTargetPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func ValidateIssueRequest(req IssueRequest) error {
	if strings.TrimSpace(req.Title) == "" || len([]rune(req.Title)) > 256 {
		return ErrIssueInvalid
	}
	if len(req.Body) > 60000 {
		return ErrIssueInvalid
	}
	if !issueTargetPattern.MatchString(req.Owner) || !issueTargetPattern.MatchString(req.Repo) || req.Owner == "." || req.Owner == ".." || req.Repo == "." || req.Repo == ".." {
		return ErrIssueInvalid
	}
	return nil
}

// IssueScopeStatus reports whether saved OAuth scopes clearly include issue
// write access. Fine-grained tokens expose no OAuth scope header, so their
// readiness is "unknown" and is confirmed by the create request itself.
func IssueScopeStatus(scopes []string) string {
	if len(scopes) == 0 {
		return "unknown"
	}
	for _, scope := range scopes {
		if scope == "repo" || scope == "public_repo" {
			return "granted"
		}
	}
	return "missing"
}

// TokenScopes reads the OAuth scopes GitHub reports for a token via the
// X-OAuth-Scopes response header. Fine-grained tokens report none, so an empty
// slice means "unknown", not "no permission".
func (c *Client) TokenScopes(ctx context.Context, token string) ([]string, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrAccessDenied
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBaseURL+"/user", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Cuan")
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub is unavailable. Try again.")
	}
	defer response.Body.Close()
	if response.StatusCode == 401 || response.StatusCode == 403 {
		return nil, ErrAccessDenied
	}
	if response.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub could not report token scopes (HTTP %d).", response.StatusCode)
	}
	var scopes []string
	for _, scope := range strings.Split(response.Header.Get("X-OAuth-Scopes"), ",") {
		if scope = strings.TrimSpace(scope); scope != "" {
			scopes = append(scopes, scope)
		}
	}
	return scopes, nil
}

// CreateIssue opens a GitHub issue on any repository the token can reach. The
// caller supplies the saved connection token; it never falls back to ambient
// host credentials.
func (c *Client) CreateIssue(ctx context.Context, req IssueRequest) (*IssueResult, error) {
	if strings.TrimSpace(req.Token) == "" {
		return nil, ErrAccessDenied
	}
	if err := ValidateIssueRequest(req); err != nil {
		return nil, err
	}
	payload := map[string]string{"title": strings.TrimSpace(req.Title)}
	if strings.TrimSpace(req.Body) != "" {
		payload["body"] = req.Body
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", c.apiBaseURL, url.PathEscape(req.Owner), url.PathEscape(req.Repo))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(req.Token))
	httpReq.Header.Set("Accept", "application/vnd.github+json")
	httpReq.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "Cuan")

	// Credentials must never follow redirects to a different endpoint.
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("GitHub is unavailable. Try again.")
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusCreated, http.StatusOK:
		var wire struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
			Title   string `json:"title"`
			State   string `json:"state"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&wire) != nil || wire.Number <= 0 {
			return nil, fmt.Errorf("GitHub created the issue but its response was unreadable. Check the repository's issue list.")
		}
		return &IssueResult{Number: wire.Number, HTMLURL: wire.HTMLURL, Title: wire.Title, State: wire.State, RepoOwner: req.Owner, RepoName: req.Repo}, nil
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("the saved GitHub connection was rejected; reconnect GitHub and try again")
	case http.StatusForbidden:
		return nil, ErrIssuePermission
	case http.StatusNotFound:
		return nil, fmt.Errorf("repository %s/%s was not found or the saved GitHub connection lacks access; check the repository name and connection permission", req.Owner, req.Repo)
	case http.StatusGone:
		return nil, ErrIssuesDisabled
	case http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("GitHub rejected the issue content; shorten or adjust the title/body and try again")
	default:
		return nil, fmt.Errorf("GitHub could not create the issue (HTTP %d). Try again.", response.StatusCode)
	}
}

func mapGitHubIssueStatusError(statusCode int, owner, repo string, issueNumber int, action string) error {
	switch statusCode {
	case http.StatusUnauthorized:
		return fmt.Errorf("the saved GitHub connection was rejected; reconnect GitHub and try again")
	case http.StatusForbidden:
		return ErrIssuePermission
	case http.StatusNotFound:
		return fmt.Errorf("issue #%d on %s/%s was not found or the saved GitHub connection lacks access", issueNumber, owner, repo)
	case http.StatusGone:
		return ErrIssuesDisabled
	default:
		return fmt.Errorf("GitHub could not %s #%d (HTTP %d). Try again.", action, issueNumber, statusCode)
	}
}

// CloseIssue closes an open GitHub issue on owner/repo without exposing credentials.
// When comment is non-empty, it posts the closing note before closing the issue.
func (c *Client) CloseIssue(ctx context.Context, owner, repo string, issueNumber int, comment, token string) (*IssueResult, error) {
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSpace(repo)
	comment = strings.TrimSpace(comment)
	if !IsValidGitHubRepoName(owner) || !IsValidGitHubRepoName(repo) || issueNumber < 1 || len(comment) > 60000 {
		return nil, ErrIssueInvalid
	}
	if strings.TrimSpace(token) == "" {
		return nil, ErrAccessDenied
	}
	if comment != "" {
		commentResp, err := c.doGitHubAPI(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/issues/%d/comments", url.PathEscape(owner), url.PathEscape(repo), issueNumber), token, map[string]string{"body": comment})
		if err != nil {
			return nil, err
		}
		commentResp.Body.Close()
		if commentResp.StatusCode != http.StatusCreated && commentResp.StatusCode != http.StatusOK {
			return nil, mapGitHubIssueStatusError(commentResp.StatusCode, owner, repo, issueNumber, "comment on issue")
		}
	}
	resp, err := c.doGitHubAPI(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/%s/issues/%d", url.PathEscape(owner), url.PathEscape(repo), issueNumber), token, map[string]string{"state": "closed"})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, mapGitHubIssueStatusError(resp.StatusCode, owner, repo, issueNumber, "close issue")
	}
	var wire struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		Title   string `json:"title"`
		State   string `json:"state"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&wire) != nil || wire.Number <= 0 {
		return nil, fmt.Errorf("GitHub closed issue #%d but its response was unreadable. Check the repository's issue list.", issueNumber)
	}
	return &IssueResult{
		Number:    wire.Number,
		HTMLURL:   wire.HTMLURL,
		Title:     wire.Title,
		State:     wire.State,
		RepoOwner: owner,
		RepoName:  repo,
	}, nil
}
