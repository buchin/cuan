package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

const projectTerminalPushTool = "push_project_branch"

func projectTerminalID() string {
	if boundTaskSession() {
		return ""
	}
	return strings.TrimSpace(os.Getenv("CUAN_PROJECT_TERMINAL_ID"))
}

func pushProjectTerminalBranch(ctx context.Context, args map[string]any) (any, error) {
	id := projectTerminalID()
	if id == "" {
		return nil, errors.New("Branch publishing is available only in an Owner Project Terminal.")
	}
	rawBranch, _ := args["branch"].(string)
	branch := strings.TrimSpace(rawBranch)
	allowDefault, _ := args["allow_default"].(bool)
	client := GetCuanClient()
	if !client.IsConfigured() {
		return nil, errors.New("The Cuan Project Terminal session is no longer connected. Reopen it.")
	}
	head, err := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return nil, errors.New("The project terminal has no readable Git HEAD.")
	}
	return client.pushProjectRepo(ctx, id, branch, strings.TrimSpace(string(head)), os.Getenv("CUAN_PROJECT_TERMINAL_SCOPE"), os.Getenv("CUAN_PROJECT_TERMINAL_TASK_ID"), os.Getenv("CUAN_PROJECT_TERMINAL_ATTEMPT_ID"), allowDefault)
}

var projectTerminalPushDefinition = mcpToolDefinition{
	Name:        projectTerminalPushTool,
	Description: "Push this terminal's exact committed HEAD using the project's GitHub connection. After local verification, omit branch to target the project's configured default branch; name branch only when the Owner requested a different destination. Set allow_default=true only when the Owner authorized publishing to the configured default branch.",
	InputSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"branch":        map[string]any{"type": "string", "description": "Optional destination branch. Omit to target the project's configured default branch."},
			"allow_default": map[string]any{"type": "boolean"},
		},
		"additionalProperties": false,
	},
}

const projectTerminalFetchTool = "fetch_project_branch"

var projectTerminalFetchDefinition = mcpToolDefinition{
	Name:        projectTerminalFetchTool,
	Description: "Fetch a branch from the project's connected GitHub repository and return its fresh SHA and local tracking ref. Leaves HEAD and working files unchanged. Use this before comparing or integrating work when shell GitHub access is unavailable.",
	InputSchema: map[string]any{
		"type":       "object",
		"properties": map[string]any{"branch": map[string]string{"type": "string", "description": "Remote branch. Defaults to the configured project branch."}},
	},
}

func fetchProjectTerminalBranch(ctx context.Context, args map[string]any) (any, error) {
	if !projectTerminalGitEnabled() {
		return nil, errors.New("Fetch is available only in an authenticated Owner Project Terminal")
	}
	branch, _ := args["branch"].(string)
	query := url.Values{"mode": {"connected"}, "branch": {branch}}
	client := GetCuanClient()
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/projects/"+url.PathEscape(projectTerminalID())+"/terminal/sync-upstream?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var result struct {
		Branch string `json:"branch"`
		Commit string `json:"commit_sha"`
		Ref    string `json:"ref"`
		Error  string `json:"error,omitempty"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, errors.New("Cuan returned an unreadable fetch response")
	}
	if resp.StatusCode != http.StatusOK || result.Commit == "" {
		if result.Error != "" {
			return nil, errors.New(result.Error)
		}
		return nil, errors.New("Cuan could not verify the fetched branch")
	}
	return result, nil
}
