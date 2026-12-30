package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/buchin/cuan/internal/git"
)

// Read-only GitHub listing through the saved Cuan connection. Outside a task
// session the Owner API client is used (the server loads the saved token);
// inside a bound task session the task capability is used and the server
// fixes the repository to the task's project. Neither path accepts a token
// argument, reads gh login state, or inherits GH_TOKEN/GITHUB_TOKEN.

// GitHubPullRequestsResult is the stable JSON payload behind `repo prs`.
type GitHubPullRequestsResult struct {
	Repository   string                   `json:"repository"`
	PullRequests []git.PullRequestSummary `json:"pull_requests"`
	Count        int                      `json:"count"`
}

// GitHubIssuesResult is the stable JSON payload behind `repo issues`.
type GitHubIssuesResult struct {
	Repository string             `json:"repository"`
	Issues     []git.IssueSummary `json:"issues"`
	Count      int                `json:"count"`
}

func githubReadError(status int, raw []byte) error {
	var wire struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &wire) == nil && strings.TrimSpace(wire.Error) != "" {
		return fmt.Errorf("%s", strings.TrimSpace(wire.Error))
	}
	if message := strings.TrimSpace(string(raw)); message != "" {
		return fmt.Errorf("GitHub listing failed (HTTP %d): %s", status, message)
	}
	return fmt.Errorf("GitHub listing failed (HTTP %d)", status)
}

// ListGitHubRepositories lists and searches repositories visible to the saved
// Cuan GitHub connection (including collaborator and organization_member repos).
// Bound task sessions are restricted to their single project repository and
// cannot browse unrelated repositories.
func (c *CuanClient) ListGitHubRepositories(ctx context.Context, opts git.ListRepositoriesOptions) (*git.ListRepositoriesResult, error) {
	if boundTaskSession() {
		return nil, fmt.Errorf("listing GitHub repositories is only available to the Owner session, not a bound task session")
	}
	if c == nil || !c.IsConfigured() {
		return nil, fmt.Errorf("configure Cuan API URL and auth token first")
	}
	params := url.Values{}
	if q := strings.TrimSpace(opts.Query); q != "" {
		params.Set("q", q)
	}
	if owner := strings.TrimSpace(opts.Owner); owner != "" {
		params.Set("owner", owner)
	}
	if opts.Limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", opts.Limit))
	}
	if opts.Page > 0 {
		params.Set("page", fmt.Sprintf("%d", opts.Page))
	}
	endpoint := "/api/v1/integrations/github/repositories/search"
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	response, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("GitHub repository listing request failed: %w", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, githubReadError(response.StatusCode, raw)
	}
	var result git.ListRepositoriesResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("invalid GitHub repository listing response")
	}
	if result.Repositories == nil {
		result.Repositories = []git.RepositorySummary{}
	}
	if result.Organizations == nil {
		result.Organizations = []string{}
	}
	if result.OrgAccess.AccessibleOrgs == nil {
		result.OrgAccess.AccessibleOrgs = []string{}
	}
	return &result, nil
}

// ListGitHubPullRequests lists open PRs through the saved connection.
func (c *CuanClient) ListGitHubPullRequests(ctx context.Context, ownerName, repoName string) (*GitHubPullRequestsResult, error) {
	var wire struct {
		Repository   string                   `json:"repository"`
		PullRequests []git.PullRequestSummary `json:"pull_requests"`
		Count        *int                     `json:"count"`
	}
	if err := c.githubListRequest(ctx, "pulls", ownerName, repoName, &wire); err != nil {
		return nil, err
	}
	if wire.PullRequests == nil {
		wire.PullRequests = []git.PullRequestSummary{}
	}
	count := len(wire.PullRequests)
	if wire.Count != nil {
		count = *wire.Count
	}
	return &GitHubPullRequestsResult{Repository: wire.Repository, PullRequests: wire.PullRequests, Count: count}, nil
}

// ListGitHubIssues lists open issues (pull requests excluded server-side)
// through the saved connection.
func (c *CuanClient) ListGitHubIssues(ctx context.Context, ownerName, repoName string) (*GitHubIssuesResult, error) {
	var wire struct {
		Repository string             `json:"repository"`
		Issues     []git.IssueSummary `json:"issues"`
		Count      *int               `json:"count"`
	}
	if err := c.githubListRequest(ctx, "open-issues", ownerName, repoName, &wire); err != nil {
		return nil, err
	}
	if wire.Issues == nil {
		wire.Issues = []git.IssueSummary{}
	}
	count := len(wire.Issues)
	if wire.Count != nil {
		count = *wire.Count
	}
	return &GitHubIssuesResult{Repository: wire.Repository, Issues: wire.Issues, Count: count}, nil
}

func (c *CuanClient) githubListRequest(ctx context.Context, kind, ownerName, repoName string, target any) error {
	if boundTaskSession() {
		capData, err := loadTaskSessionCapability()
		if err != nil {
			return err
		}
		subPath := "/github/pulls"
		if kind != "pulls" {
			subPath = "/github/issues"
		}
		status, raw, err := doTaskSessionCapabilityRequest(ctx, capData, http.MethodGet, subPath, nil)
		if err != nil {
			return fmt.Errorf("GitHub listing request failed: %w", err)
		}
		if status < 200 || status >= 300 {
			return githubReadError(status, raw)
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return fmt.Errorf("invalid GitHub listing response")
		}
		return nil
	}
	if c == nil || !c.IsConfigured() {
		return fmt.Errorf("configure Cuan API URL and auth token first")
	}
	endpoint := "/api/v1/integrations/github/pulls?owner=" + url.QueryEscape(ownerName) + "&repo=" + url.QueryEscape(repoName)
	if kind != "pulls" {
		endpoint = "/api/v1/integrations/github/open-issues?owner=" + url.QueryEscape(ownerName) + "&repo=" + url.QueryEscape(repoName)
	}
	response, err := c.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("GitHub listing request failed: %w", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return githubReadError(response.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("invalid GitHub listing response")
	}
	return nil
}
