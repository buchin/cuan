package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/buchin/cuan/internal/taskcli"
	"io"
	"net/http"
	"strings"
)

// The saved Cuan connection is distinct from a host's gh login and from actual
// repository permission. Never inspect ambient provider credentials here.
type GitHubConnectionStatus struct {
	Connected bool `json:"connected"`
	Account   *struct {
		ID    int64  `json:"id,omitempty"`
		Login string `json:"login"`
		Name  string `json:"name,omitempty"`
	} `json:"account,omitempty"`
}

func (c *CuanClient) GitHubConnection(ctx context.Context) (*GitHubConnectionStatus, error) {
	if boundTaskSession() {
		var out, errs bytes.Buffer
		if taskcli.Run([]string{"get"}, &out, &errs) != 0 {
			return nil, fmt.Errorf("could not read GitHub connection through this task capability")
		}
		var current struct {
			GitHub struct {
				State   string          `json:"state"`
				Account json.RawMessage `json:"account"`
			} `json:"github_connection"`
		}
		if json.Unmarshal(out.Bytes(), &current) != nil || (current.GitHub.State != "connected" && current.GitHub.State != "disconnected") {
			return nil, fmt.Errorf("this task's GitHub connection status is unavailable; no Owner credential fallback was used")
		}
		result := GitHubConnectionStatus{Connected: current.GitHub.State == "connected"}
		if result.Connected && (json.Unmarshal(current.GitHub.Account, &result.Account) != nil || result.Account == nil || result.Account.Login == "") {
			return nil, fmt.Errorf("invalid scoped GitHub connection status")
		}
		return &result, nil
	}
	if !c.IsConfigured() {
		return nil, fmt.Errorf("configure Cuan API URL and auth token first")
	}
	response, err := c.doRequest(ctx, http.MethodGet, "/api/v1/integrations/github", nil)
	if err != nil {
		return nil, fmt.Errorf("GitHub connection status could not be read")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub connection status request failed (HTTP %d)", response.StatusCode)
	}
	var wire struct {
		Connected *bool           `json:"connected"`
		Account   json.RawMessage `json:"account"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&wire) != nil || wire.Connected == nil {
		return nil, fmt.Errorf("invalid GitHub connection status response")
	}
	result := GitHubConnectionStatus{Connected: *wire.Connected}
	if result.Connected && (json.Unmarshal(wire.Account, &result.Account) != nil || result.Account == nil || result.Account.Login == "") {
		return nil, fmt.Errorf("invalid GitHub connection status response")
	}
	if !result.Connected {
		result.Account = nil
	}
	return &result, nil
}

// CreateGitHubIssue creates an issue on any owner/repo the saved Cuan
// connection can reach. The server uses the stored token; this client never
// accepts or forwards a credential. A permission failure surfaces as a clear
// message so the agent can ask the owner to reconnect with issue scope.
func (c *CuanClient) CreateGitHubIssue(ctx context.Context, ownerName, repoName, title, body string) (map[string]any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	if !c.IsConfigured() {
		return nil, fmt.Errorf("configure Cuan API URL and auth token first")
	}
	payload := map[string]any{
		"owner": strings.TrimSpace(ownerName),
		"repo":  strings.TrimSpace(repoName),
		"title": strings.TrimSpace(title),
		"body":  body,
	}
	response, err := c.doRequest(ctx, http.MethodPost, "/api/v1/integrations/github/issues", payload)
	if err != nil {
		return nil, fmt.Errorf("GitHub issue request failed: %w", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode == http.StatusConflict {
		return nil, fmt.Errorf("connect GitHub in Settings before creating an issue")
	}
	if response.StatusCode == http.StatusBadRequest {
		return nil, fmt.Errorf("the issue needs a repository (owner/repo) and a title")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := strings.TrimSpace(string(raw))
		var wire struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &wire) == nil && wire.Error != "" {
			message = wire.Error
		}
		if message == "" {
			message = fmt.Sprintf("GitHub issue creation failed (HTTP %d)", response.StatusCode)
		}
		return nil, fmt.Errorf("%s", message)
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("invalid GitHub issue response")
	}
	return result, nil
}

func (c *CuanClient) postSavedGitHubWriteJSON(ctx context.Context, path, label string, payload map[string]any) (map[string]any, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	if !c.IsConfigured() {
		return nil, fmt.Errorf("configure Cuan API URL and auth token first")
	}
	response, err := c.doRequest(ctx, http.MethodPost, path, payload)
	if err != nil {
		return nil, fmt.Errorf("%s request failed: %w", label, err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := strings.TrimSpace(string(raw))
		var wire struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &wire) == nil && wire.Error != "" {
			message = wire.Error
		}
		if message == "" {
			message = fmt.Sprintf("%s failed (HTTP %d)", label, response.StatusCode)
		}
		return nil, fmt.Errorf("%s", message)
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("invalid %s response", label)
	}
	return result, nil
}

// CreateGitHubRepository creates a repository under the owner's saved Cuan
// GitHub connection without exposing credentials or accepting a raw token.
func (c *CuanClient) CreateGitHubRepository(ctx context.Context, name, description string, private, autoInit bool) (map[string]any, error) {
	return c.postSavedGitHubWriteJSON(ctx, "/api/v1/integrations/github/repositories", "GitHub repository creation", map[string]any{
		"name":        strings.TrimSpace(name),
		"description": strings.TrimSpace(description),
		"private":     private,
		"auto_init":   autoInit,
	})
}

// CloseGitHubPullRequest closes an open pull request on owner/repo using the
// Owner's saved Cuan GitHub connection without exposing credentials.
func (c *CuanClient) CloseGitHubPullRequest(ctx context.Context, ownerName, repoName string, number int) (map[string]any, error) {
	return c.postSavedGitHubWriteJSON(ctx, "/api/v1/integrations/github/pulls/close", "GitHub pull request close", map[string]any{
		"owner":  strings.TrimSpace(ownerName),
		"repo":   strings.TrimSpace(repoName),
		"number": number,
	})
}

// CloseGitHubIssue closes an open GitHub issue on owner/repo using the Owner's
// saved Cuan GitHub connection without exposing credentials.
func (c *CuanClient) CloseGitHubIssue(ctx context.Context, ownerName, repoName string, number int, comment string) (map[string]any, error) {
	payload := map[string]any{
		"owner":  strings.TrimSpace(ownerName),
		"repo":   strings.TrimSpace(repoName),
		"number": number,
	}
	if trimmed := strings.TrimSpace(comment); trimmed != "" {
		payload["comment"] = trimmed
	}
	return c.postSavedGitHubWriteJSON(ctx, "/api/v1/integrations/github/issues/close", "GitHub issue close", payload)
}
