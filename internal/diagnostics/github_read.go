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
