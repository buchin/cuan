package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// DeleteRemoteBranchIfMerged deletes a remote task/* branch only after proving
// its remote tip commit is already an ancestor of the remote defaultBranch.
// Never deletes defaultBranch, main, master, non-task branches, or unmerged work.
func (c *Client) DeleteRemoteBranchIfMerged(ctx context.Context, path, repoURL, branch, defaultBranch, token string) (bool, error) {
	branch = strings.TrimSpace(branch)
	defaultBranch = strings.TrimSpace(defaultBranch)
	if !strings.HasPrefix(branch, "task/") {
		return false, nil
	}
	if branch == defaultBranch || branch == "main" || branch == "master" || defaultBranch == "" {
		return false, nil
	}
	if strings.TrimSpace(token) == "" {
		return false, errors.New("repository token required")
	}
	remoteURL, err := c.remotePushURL(repoURL)
	if err != nil {
		return false, err
	}
	refs, err := c.lsRemoteBranchTips(ctx, path, remoteURL, token, "refs/heads/"+defaultBranch, "refs/heads/"+branch)
	if err != nil {
		return false, err
	}
	defaultTip := refs["refs/heads/"+defaultBranch]
	taskTip := refs["refs/heads/"+branch]
	if !IsCommitHash(defaultTip) || !IsCommitHash(taskTip) {
		return false, nil
	}
	// Ensure both commits are present locally before verifying ancestry.
	if !c.commitPresentLocally(ctx, path, defaultTip) || !c.commitPresentLocally(ctx, path, taskTip) {
		fetchCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "fetch", "--no-tags", "--", remoteURL, defaultTip, taskTip)
		fetchCmd.Env = repositoryEnvironment(token)
		if out, fErr := fetchCmd.CombinedOutput(); fErr != nil {
			return false, fmt.Errorf("fetch tips for merged check: %w", classifyPushFailure(ctx, out))
		}
	}
	if err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "merge-base", "--is-ancestor", taskTip, defaultTip).Run(); err != nil {
		return false, nil
	}
	delCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "push", "--porcelain", "--", remoteURL, ":refs/heads/"+branch)
	delCmd.Env = repositoryEnvironment(token)
	if out, dErr := delCmd.CombinedOutput(); dErr != nil {
		return false, classifyPushFailure(ctx, out)
	}
	return true, nil
}

// DeleteMergedRemoteTaskBranches scans remote refs/heads/task/* and deletes
// ONLY branches whose tip commit is already contained in remote defaultBranch.
func (c *Client) DeleteMergedRemoteTaskBranches(ctx context.Context, path, repoURL, defaultBranch, token string) ([]string, error) {
	defaultBranch = strings.TrimSpace(defaultBranch)
	if defaultBranch == "" || strings.TrimSpace(token) == "" {
		return nil, errors.New("default branch and repository token required")
	}
	remoteURL, err := c.remotePushURL(repoURL)
	if err != nil {
		return nil, err
	}
	refs, err := c.lsRemoteBranchTips(ctx, path, remoteURL, token, "refs/heads/"+defaultBranch, "refs/heads/task/*")
	if err != nil {
		return nil, err
	}
	defaultTip := refs["refs/heads/"+defaultBranch]
	if !IsCommitHash(defaultTip) {
		return nil, nil
	}
	if !c.commitPresentLocally(ctx, path, defaultTip) {
		fetchCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "fetch", "--no-tags", "--", remoteURL, defaultTip)
		fetchCmd.Env = repositoryEnvironment(token)
		if out, fErr := fetchCmd.CombinedOutput(); fErr != nil {
			return nil, fmt.Errorf("fetch default branch tip: %w", classifyPushFailure(ctx, out))
		}
	}
	var deleted []string
	for ref, tip := range refs {
		if !strings.HasPrefix(ref, "refs/heads/task/") || !IsCommitHash(tip) {
			continue
		}
		branch := strings.TrimPrefix(ref, "refs/heads/")
		if branch == defaultBranch || branch == "main" || branch == "master" {
			continue
		}
		if !c.commitPresentLocally(ctx, path, tip) {
			fetchCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "fetch", "--no-tags", "--", remoteURL, tip)
			fetchCmd.Env = repositoryEnvironment(token)
			if _, fErr := fetchCmd.CombinedOutput(); fErr != nil {
				continue
			}
		}
		if exec.CommandContext(ctx, c.gitBinary, "-C", path, "merge-base", "--is-ancestor", tip, defaultTip).Run() != nil {
			continue
		}
		delCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "push", "--porcelain", "--", remoteURL, ":"+ref)
		delCmd.Env = repositoryEnvironment(token)
		if _, dErr := delCmd.CombinedOutput(); dErr == nil {
			deleted = append(deleted, branch)
		}
	}
	return deleted, nil
}

func (c *Client) remotePushURL(repoURL string) (string, error) {
	if IsLocalRepositoryURL(repoURL) {
		return strings.TrimPrefix(strings.TrimSpace(repoURL), "file://"), nil
	}
	owner, repo, err := ParseGitHubURL(repoURL)
	if err != nil {
		return "", err
	}
	return c.repoURL(owner, repo), nil
}

func (c *Client) lsRemoteBranchTips(ctx context.Context, path, remoteURL, token string, patterns ...string) (map[string]string, error) {
	args := append([]string{"-C", path, "ls-remote", "--heads", "--", remoteURL}, patterns...)
	cmd := exec.CommandContext(ctx, c.gitBinary, args...)
	cmd.Env = repositoryEnvironment(token)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, classifyPushFailure(ctx, out)
	}
	tips := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && IsCommitHash(fields[0]) {
			tips[fields[1]] = fields[0]
		}
	}
	return tips, nil
}

func (c *Client) commitPresentLocally(ctx context.Context, path, commit string) bool {
	return exec.CommandContext(ctx, c.gitBinary, "-C", path, "cat-file", "-e", commit+"^{commit}").Run() == nil
}

// FetchAndRebaseOntoRemoteBranch fetches remote defaultBranch and rebases the
// current clean HEAD onto it so small-team pushes can fast-forward directly to
// defaultBranch without creating forgotten task/* branches or PRs. On conflict
// it aborts the rebase cleanly and returns the conflicting paths.
func (c *Client) FetchAndRebaseOntoRemoteBranch(ctx context.Context, path, repoURL, defaultBranch, token string) (string, error) {
	defaultBranch = strings.TrimSpace(defaultBranch)
	if defaultBranch == "" || strings.TrimSpace(token) == "" {
		return "", errors.New("default branch and repository token required")
	}
	dirty, err := c.WorktreeHasForeignChanges(ctx, path)
	if err != nil {
		return "", fmt.Errorf("check worktree cleanliness before rebase: %w", err)
	}
	if dirty {
		return "", errors.New("worktree has uncommitted changes; commit or stash before rebasing onto default branch")
	}
	remoteURL, err := c.remotePushURL(repoURL)
	if err != nil {
		return "", err
	}
	fetchCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "fetch", "--no-tags", "--", remoteURL, "refs/heads/"+defaultBranch)
	fetchCmd.Env = repositoryEnvironment(token)
	if out, fErr := fetchCmd.CombinedOutput(); fErr != nil {
		return "", fmt.Errorf("fetch %s before rebase: %w", defaultBranch, classifyPushFailure(ctx, out))
	}
	rebaseCmd := exec.CommandContext(ctx, c.gitBinary, "-C", path, "rebase", "FETCH_HEAD")
	if _, rErr := rebaseCmd.CombinedOutput(); rErr != nil {
		conflicts := c.listConflictedFiles(ctx, path)
		_ = exec.CommandContext(ctx, c.gitBinary, "-C", path, "rebase", "--abort").Run()
		if len(conflicts) > 0 {
			return "", fmt.Errorf("%w: conflict rebasing onto %s (%s); resolve locally and retry", ErrMergeConflict, defaultBranch, strings.Join(conflicts, ", "))
		}
		return "", fmt.Errorf("rebase onto %s failed: %w", defaultBranch, rErr)
	}
	return c.GetLatestCommitSHA(ctx, path)
}
