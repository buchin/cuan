package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
	"path/filepath"
	"strings"
	"time"
)

const (
	projectTerminalBranchTool = "create_project_branch"
	projectTerminalCommitTool = "commit_project_files"
)

func projectTerminalGit(ctx context.Context, args ...string) (string, error) {
	output, err := exec.CommandContext(ctx, "git", args...).Output()
	return strings.TrimSpace(string(output)), err
}

func projectTerminalGitEnabled() bool {
	return projectTerminalID() != "" &&
		os.Getenv("CUAN_PROJECT_TERMINAL_GIT") == "1" &&
		strings.TrimSpace(os.Getenv("CUAN_AUTH_TOKEN")) != ""
}

func projectTerminalGitBranch(ctx context.Context, args map[string]any) (string, error) {
	if !projectTerminalGitEnabled() {
		return "", errors.New("Git writes are available only in an authenticated Owner Project Terminal")
	}
	branch, _ := args["branch"].(string)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return "", errors.New("Name the branch authorized by the Owner")
	}
	if _, err := projectTerminalGit(ctx, "check-ref-format", "refs/heads/"+branch); err != nil {
		return "", errors.New("The branch name is invalid")
	}
	return branch, nil
}

func createProjectTerminalBranch(ctx context.Context, args map[string]any) (any, error) {
	branch, err := projectTerminalGitBranch(ctx, args)
	if err != nil {
		return nil, err
	}
	baseBranch, _ := args["base_branch"].(string)
	baseCommit, _ := args["base_commit"].(string)
	switchArgs := []string{"switch", "-c", branch}
	if baseBranch != "" || baseCommit != "" {
		if baseBranch == "" || baseCommit == "" ||
			!git.IsCommitHash(baseCommit) ||
			strings.HasPrefix(baseBranch, "-") {
			return nil, errors.New("Provide the branch and exact commit SHA returned by fetch_project_branch")
		}
		ref := "refs/remotes/origin/" + baseBranch
		if _, err := projectTerminalGit(ctx, "check-ref-format", ref); err != nil {
			return nil, errors.New("The remote base branch is invalid")
		}
		current, err := projectTerminalGit(ctx, "rev-parse", "--verify", ref+"^{commit}")
		if err != nil || current != baseCommit {
			return nil, errors.New("The remote tracking ref does not match the supplied SHA. Fetch the base branch again")
		}
		status, err := projectTerminalGit(ctx, "status", "--porcelain", "--untracked-files=all")
		if err != nil || status != "" {
			return nil, errors.New("A new base requires a clean terminal checkout. Use a separate terminal worktree to preserve existing changes")
		}
		// --no-track and an immutable object ID avoid starting on a ref that
		// moves between the equality check and branch creation.
		switchArgs = []string{"switch", "--no-track", "-c", branch, baseCommit}
	}
	if _, err := projectTerminalGit(ctx, switchArgs...); err != nil {
		return nil, errors.New("Could not create the branch. Check whether the branch already exists or a Git operation is in progress")
	}
	head, err := projectTerminalGit(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, errors.New("Branch was created but Git could not confirm its commit")
	}
	return map[string]any{"branch": branch, "commit_sha": head}, nil
}

func commitProjectTerminalFiles(ctx context.Context, args map[string]any) (any, error) {
	branch, err := projectTerminalGitBranch(ctx, args)
	if err != nil {
		return nil, err
	}
	current, err := projectTerminalGit(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || current != "refs/heads/"+branch {
		return nil, errors.New("The terminal is not on the authorized branch")
	}
	message, _ := args["message"].(string)
	rawFiles, _ := args["files"].([]any)
	if strings.TrimSpace(message) == "" || len(rawFiles) == 0 {
		return nil, errors.New("Provide a commit message and the exact files to commit")
	}
	files := make([]string, 0, len(rawFiles))
	var untracked []string
	for _, raw := range rawFiles {
		file, _ := raw.(string)
		if !validProjectTerminalCommitPath(file) {
			return nil, errors.New("Use individual repository-relative file paths")
		}
		if info, statErr := os.Lstat(file); statErr == nil && info.IsDir() {
			return nil, fmt.Errorf("%q is a directory. List its individual files", file)
		}
		tracked, err := exec.CommandContext(ctx, "git", "--literal-pathspecs", "ls-files", "-z", "--", file).Output()
		if err != nil {
			return nil, fmt.Errorf("Could not inspect Git index for %q", file)
		}
		if len(tracked) == 0 {
			untracked = append(untracked, file)
		} else if string(tracked) != file+"\x00" {
			return nil, fmt.Errorf("%q matches more than one Git index entry or is a directory", file)
		}
		files = append(files, file)
	}
	if _, err := projectTerminalGit(ctx, append([]string{"--literal-pathspecs", "diff", "--cached", "--quiet", "--"}, files...)...); err != nil {
		return nil, errors.New("A selected file already has staged changes or the index is unavailable. Inspect the index before committing")
	}
	if len(untracked) > 0 {
		if _, err := projectTerminalGit(ctx, append([]string{"--literal-pathspecs", "add", "--intent-to-add", "--"}, untracked...)...); err != nil {
			return nil, errors.New("Could not prepare the new files. Check that they exist and are not ignored")
		}
	}
	if _, err := projectTerminalGit(ctx, append([]string{"--literal-pathspecs", "commit", "--only", "-m", message, "--"}, files...)...); err != nil {
		return nil, errors.New("Git declined the commit. Check the selected changes, commit identity, and Git hook or signing requirements")
	}
	head, err := projectTerminalGit(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, errors.New("Git committed the files but the new HEAD could not be read")
	}
	return map[string]any{"branch": branch, "commit": head}, nil
}

func validProjectTerminalCommitPath(file string) bool {
	if file == "" || file == "." || filepath.IsAbs(file) || filepath.ToSlash(filepath.Clean(file)) != file || strings.ContainsRune(file, '\x00') {
		return false
	}
	for _, part := range strings.Split(file, "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

var projectTerminalBranchDefinition = mcpToolDefinition{
	Name:        projectTerminalBranchTool,
	Description: "Create and check out an Owner-authorized local branch. By default use current HEAD. For a clean branch from GitHub, first call fetch_project_branch, then pass its branch and exact commit SHA as base_branch and base_commit from a clean terminal worktree.",
	InputSchema: map[string]any{
		"type": "object", "required": []string{"branch"}, "additionalProperties": false,
		"properties": map[string]any{
			"branch":      map[string]any{"type": "string"},
			"base_branch": map[string]any{"type": "string"},
			"base_commit": map[string]any{"type": "string"},
		},
	},
}

var projectTerminalCommitDefinition = mcpToolDefinition{
	Name:        projectTerminalCommitTool,
	Description: "Commit verified working changes from the exact named files on the Owner-authorized current branch. Preserves staged changes in other files. Use push_project_branch separately to publish.",
	InputSchema: map[string]any{
		"type": "object", "required": []string{"branch", "message", "files"}, "additionalProperties": false,
		"properties": map[string]any{
			"branch":  map[string]any{"type": "string"},
			"message": map[string]any{"type": "string"},
			"files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1},
		},
	},
}

const projectTerminalVisualTool = "verify_project_ui"

var projectTerminalVisualDefinition = mcpToolDefinition{
	Name:        projectTerminalVisualTool,
	Description: "Run the registered UI verifier on a disposable snapshot of the current HEAD plus exactly the listed working files, without committing or publishing terminal changes. Returns a tree SHA and screenshot paths for visual inspection. Pass the complete intended file set and rerun after edits. Set required_captures to the screen fixture paths and widths you must inspect. Optionally use base_branch and base_commit from fetch_project_branch to render only that committed tree; files then select fixture coverage.",
	InputSchema: map[string]any{
		"type":                 "object",
		"required":             []string{"files"},
		"additionalProperties": false,
		"properties": map[string]any{
			"files":       map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": 80},
			"base_branch": map[string]string{"type": "string"},
			"base_commit": map[string]string{"type": "string"},
			"required_captures": map[string]any{
				"type": "array", "maxItems": 8,
				"items": map[string]any{
					"type": "object", "required": []string{"path", "width"}, "additionalProperties": false,
					"properties": map[string]any{"path": map[string]string{"type": "string"}, "width": map[string]string{"type": "integer"}},
				},
			},
		},
	},
}

func verifyProjectTerminalUI(ctx context.Context, args map[string]any) (any, error) {
	if !projectTerminalGitEnabled() {
		return nil, errors.New("UI verification is available only in an authenticated Owner Project Terminal")
	}
	raw, _ := args["files"].([]any)
	if len(raw) == 0 || len(raw) > 80 {
		return nil, errors.New("Provide up to 80 exact repository file paths")
	}
	files := make([]string, 0, len(raw))
	for _, value := range raw {
		file, _ := value.(string)
		if !validProjectTerminalCommitPath(file) || strings.ContainsAny(file, "\r\n,") {
			return nil, errors.New("Use individual repository-relative file paths")
		}
		if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
			return nil, errors.New("UI verification accepts regular files and tracked deletions")
		}
		files = append(files, file)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := projectTerminalGit(ctx, "rev-parse", "--show-toplevel")
	if err != nil || root != cwd {
		return nil, errors.New("UI verification must start at the terminal repository root")
	}
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 9*time.Minute)
	defer cancel()
	serviceUser, err := user.Current()
	if err != nil {
		return nil, errors.New("The Cuan visual worker account is unavailable")
	}
	// Detached terminal sessions can outlive a platform release. Start the
	// verifier from the current managed binary, not the retained MCP process.
	bin := agent.ResolveCuanMCPBinary()
	baseBranch, _ := args["base_branch"].(string)
	baseCommit, _ := args["base_commit"].(string)
	var captures []task.TerminalRequiredCapture
	if raw, exists := args["required_captures"]; exists {
		encoded, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(encoded, &captures) != nil || len(captures) == 0 || len(captures) > 8 {
			return nil, errors.New("Provide up to eight required screenshot paths and widths")
		}
	}
	payload, err := json.Marshal(task.ProjectTerminalVisualRequest{
		Files: files, BaseBranch: baseBranch, BaseCommit: baseCommit, RequiredCaptures: captures,
	})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(workCtx, bin, "worker-project-visual")
	cmd.Dir = cwd
	cmd.Env = []string{"HOME=" + serviceUser.HomeDir, "PATH=" + os.Getenv("PATH")}
	cmd.Stdin = bytes.NewReader(payload)
	output, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("Cuan visual worker: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("Cuan visual worker did not complete: %w", err)
	}
	if !json.Valid(output) {
		return nil, errors.New("Cuan visual worker returned no verification receipt")
	}
	return json.RawMessage(output), nil
}
