package diagnostics

import (
	"context"
	"errors"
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
	if branch == "" {
		return nil, errors.New("Name the local branch the Owner authorized to push.")
	}
	allowDefault, _ := args["allow_default"].(bool)
	client := GetCuanClient()
	if !client.IsConfigured() {
		return nil, errors.New("The Cuan Project Terminal session is no longer connected. Reopen it.")
	}
	head, err := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return nil, errors.New("The project terminal has no readable Git HEAD.")
	}
	return client.pushProjectRepo(ctx, id, branch, strings.TrimSpace(string(head)), os.Getenv("CUAN_PROJECT_TERMINAL_SCOPE"), allowDefault)
}

var projectTerminalPushDefinition = mcpToolDefinition{
	Name:        projectTerminalPushTool,
	Description: "Push committed changes from this Project Terminal using the project's GitHub connection. Use only after the Owner explicitly authorizes the named branch and after local verification. Set allow_default true only when the Owner authorized the project's configured default branch.",
	InputSchema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"branch":        map[string]any{"type": "string"},
			"allow_default": map[string]any{"type": "boolean"},
		},
		"required":             []string{"branch"},
		"additionalProperties": false,
	},
}
