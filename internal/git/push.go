package git

import (
	"context"
	"encoding/base64"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

func repositoryEnvironment(token string) []string {
	settings := [][2]string{{"credential.helper", ""}, {"core.hooksPath", "/dev/null"}}
	if token != "" {
		header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
		settings = append([][2]string{{"http.https://github.com/.extraheader", header}}, settings...)
	}
	environment := append(verificationGitEnvironment(), "GIT_ALLOW_PROTOCOL=https:http:file", "GIT_CONFIG_COUNT="+strconv.Itoa(len(settings)))
	for i, setting := range settings {
		index := strconv.Itoa(i)
		environment = append(environment, "GIT_CONFIG_KEY_"+index+"="+setting[0], "GIT_CONFIG_VALUE_"+index+"="+setting[1])
	}
	return environment
}

var boundTaskBranchRegex = regexp.MustCompile(`^cuan/task-[a-f0-9]{64}$`)

// PushBoundBranch pushes exactly one managed branch, with no force or arbitrary refspec.
// PushBoundBranch publishes only the task's bound branch through the stored GitHub connection.
func (c *Client) PushBoundBranch(ctx context.Context, path, repoURL, branch, token string) (string, error) {
	if !boundTaskBranchRegex.MatchString(branch) {
		return "", errors.New("Only the bound task branch can be pushed")
	}
	return c.pushExactBranch(ctx, path, repoURL, branch, token)
}

// PushInitialDefaultBranch pushes an initial local commit on defaultBranch when
// the remote repository has no commits on that branch yet.
func (c *Client) PushInitialDefaultBranch(ctx context.Context, path, repoURL, branch, token string) (string, error) {
	owner, repo, err := ParseGitHubURL(repoURL)
	if err != nil {
		return "", err
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		branch = "main"
	}
	if err := exec.CommandContext(ctx, c.gitBinary, "check-ref-format", "--branch", branch).Run(); err != nil {
		return "", errors.New("The destination branch is invalid")
	}
	lsCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "ls-remote", "--heads", "--", c.repoURL(owner, repo), "refs/heads/"+branch)
	lsCmd.Env = repositoryEnvironment(token)
	remoteOut, lsErr := lsCmd.CombinedOutput()
	if lsErr != nil {
		return "", classifyPushFailure(ctx, remoteOut)
	}
	if strings.TrimSpace(string(remoteOut)) != "" {
		fields := strings.Fields(string(remoteOut))
		if len(fields) > 0 && IsCommitHash(fields[0]) {
			if headOut, headErr := exec.CommandContext(ctx, c.gitBinary, "-C", path, "rev-parse", "refs/heads/"+branch).Output(); headErr == nil && strings.TrimSpace(string(headOut)) == fields[0] {
				return fields[0], nil
			}
		}
		return "", ErrDefaultBranchProtected
	}
	return c.pushExactBranch(ctx, path, repoURL, branch, token)
}

// PushExecutionBranch accepts only a server-bound execution branch. The caller
// must derive path/branch from the authenticated task, never request arguments.
// Retained native clones must still identify the saved repository: a changed
// project connection cannot redirect historical work into another repository.
func (c *Client) PushExecutionBranch(ctx context.Context, path, repoURL, branch, defaultBranch, token string) (string, error) {
	return c.pushCheckedBranch(ctx, path, repoURL, branch, defaultBranch, token, false)
}

// PushProjectBranch pushes a checked-out project branch after verifying repository identity.
// When allowDefault is false, pushing to the project's default branch (or main/master) is rejected.
func (c *Client) PushProjectBranch(ctx context.Context, path, repoURL, branch, defaultBranch, token string, allowDefault bool) (string, error) {
	return c.pushCheckedBranch(ctx, path, repoURL, branch, defaultBranch, token, allowDefault)
}

func (c *Client) pushCheckedBranch(ctx context.Context, path, repoURL, branch, defaultBranch, token string, allowDefault bool) (string, error) {
	if err := c.checkPushTarget(ctx, path, repoURL, branch, defaultBranch, allowDefault); err != nil {
		return "", err
	}
	return c.pushExactBranch(ctx, path, repoURL, branch, token)
}

// PushProjectTerminalHead publishes the exact terminal commit to an authorized
// destination. A terminal's local worktree branch can differ from that target.
func (c *Client) PushProjectTerminalHead(ctx context.Context, path, repoURL, branch, defaultBranch, commit, token string, allowDefault bool) error {
	if err := c.checkPushTarget(ctx, path, repoURL, branch, defaultBranch, allowDefault); err != nil {
		return err
	}
	head, err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "rev-parse", "--verify", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != commit {
		return errors.New("The project terminal HEAD changed. Inspect the current commit before pushing")
	}
	return c.PushCommitToBranch(ctx, path, repoURL, branch, commit, token)
}

func (c *Client) checkPushTarget(ctx context.Context, path, repoURL, branch, defaultBranch string, allowDefault bool) error {
	if branch == "" {
		return errors.New("The destination branch is required")
	}
	if !allowDefault && (branch == defaultBranch || branch == "main" || branch == "master") {
		return ErrProjectDefaultBranchRequiresAuthorization
	}
	if err := exec.CommandContext(ctx, c.gitBinary, "check-ref-format", "--branch", branch).Run(); err != nil {
		return errors.New("The destination branch is invalid")
	}
	origin, err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "remote", "get-url", "origin").Output()
	if err != nil {
		return errors.New("The execution repository identity is unavailable")
	}
	wantOwner, wantRepo, wantErr := ParseGitHubURL(repoURL)
	owner, repo, err := ParseGitHubURL(strings.TrimSpace(string(origin)))
	if err != nil || wantErr != nil || !strings.EqualFold(owner, wantOwner) || !strings.EqualFold(repo, wantRepo) {
		return errors.New("The execution repository differs from the saved task repository. Local work is preserved")
	}
	return nil
}

func (c *Client) pushExactBranch(ctx context.Context, path, repoURL, branch, token string) (string, error) {
	owner, repo, err := ParseGitHubURL(repoURL)
	if err != nil {
		return "", err
	}
	current, err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(current)) != branch {
		return "", errors.New("Task branch changed; push was not started")
	}
	head, err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "rev-parse", "refs/heads/"+branch).Output()
	if err != nil {
		return "", errors.New("Task commit is unavailable")
	}
	cmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "push", "--porcelain", "--", c.repoURL(owner, repo), strings.TrimSpace(string(head))+":refs/heads/"+branch)
	cmd.Env = repositoryEnvironment(token)
	if output, pushErr := cmd.CombinedOutput(); pushErr != nil {
		return "", classifyPushFailure(ctx, output)
	}
	return strings.TrimSpace(string(head)), nil
}

// PushCommitToBranch pushes an exact commit to a remote branch using the project token.
func (c *Client) PushCommitToBranch(ctx context.Context, path, repoURL, branch, commit, token string) error {
	if !IsCommitHash(commit) || strings.TrimSpace(token) == "" || branch == "" {
		return errors.New("exact commit, branch and saved token required")
	}
	owner, repo, err := ParseGitHubURL(repoURL)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "push", "--porcelain", "--", c.repoURL(owner, repo), commit+":refs/heads/"+branch)
	cmd.Env = repositoryEnvironment(token)
	if output, pushErr := cmd.CombinedOutput(); pushErr != nil {
		return classifyPushFailure(ctx, output)
	}
	return nil
}

// Never expose Git output: remote URLs and credential-helper failures may carry
// secrets. Stable categories let the coordinator choose a concrete recovery.
var ErrRemoteBranchDiverged = errors.New("GitHub push was not confirmed: remote branch has diverged; compare existing commits and preserve both histories; do not force push. Local commits are preserved")

// ErrWorkflowScopeRequired is a terminal authorization outcome, not a transient
// push failure: GitHub OAuth App tokens can never update .github/workflows
// files without the workflow scope, so retrying the same push cannot succeed.
var ErrWorkflowScopeRequired = errors.New("GitHub rejected the push: the saved connection lacks the `workflow` scope required to add or update .github/workflows files; reconnect GitHub with workflow access, or keep workflow files out of this task. Local commits are preserved")

func classifyPushFailure(ctx context.Context, output []byte) error {
	text := strings.ToLower(string(output))
	reason := "unknown remote outcome; inspect the remote branch before retrying"
	switch {
	case ctx.Err() != nil:
		reason = "request interrupted; inspect the remote branch before retrying"
	case strings.Contains(text, "non-fast-forward"), strings.Contains(text, "fetch first"):
		return ErrRemoteBranchDiverged
	case strings.Contains(text, "without `workflow` scope"), strings.Contains(text, "workflow scope"):
		return ErrWorkflowScopeRequired
	case strings.Contains(text, "protected branch"), strings.Contains(text, "repository rule"), strings.Contains(text, "gh013"), strings.Contains(text, "gh006"):
		reason = "repository policy rejected the update; inspect the registered repository rules"
	case strings.Contains(text, "authentication failed"), strings.Contains(text, "permission to"), strings.Contains(text, "could not read username"), strings.Contains(text, "repository not found"), strings.Contains(text, "returned error: 403"), strings.Contains(text, "returned error: 401"):
		reason = "repository access was rejected; verify the saved project GitHub connection and repository permissions"
	case strings.Contains(text, "could not resolve host"), strings.Contains(text, "failed to connect"), strings.Contains(text, "connection timed out"), strings.Contains(text, "connection reset"):
		reason = "remote connection failed; inspect remote state before a bounded retry"
	}
	return errors.New("GitHub push was not confirmed: " + reason + ". Local commits are preserved")
}
