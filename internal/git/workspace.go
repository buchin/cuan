package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/taskprocess"
)

var (
	ErrDefaultBranchProtected                    = errors.New("Direct push to the project's default branch is blocked for this operation")
	ErrProjectDefaultBranchRequiresAuthorization = errors.New("Pushing to the project's default branch requires explicit authorization (allow_default=true)")
	ErrWorkspaceEmpty                            = errors.New("workspace directory is empty or invalid")
	ErrNoCommitsToPush                           = errors.New("no commits to push on task branch")
)

// TaskWorkspace represents an isolated git checkout dedicated to a specific task.
type TaskWorkspace struct {
	BaseRef       string `json:"base_ref,omitempty"`
	BaseCommit    string `json:"base_commit,omitempty"`
	BaseRepoDir   string `json:"base_repo_dir,omitempty"`
	TaskID        string `json:"task_id"`
	ProjectID     string `json:"project_id"`
	Path          string `json:"path"`
	BranchName    string `json:"branch_name"`
	DefaultBranch string `json:"default_branch"`
	AuthorName    string `json:"author_name"`
	AuthorEmail   string `json:"author_email"`
}

// WorkspaceConfig contains parameters needed to prepare an isolated task workspace.
type WorkspaceConfig struct {
	TaskID            string
	ProjectID         string
	BaseRepoDir       string
	WorkspacesBaseDir string
	BranchName        string
	DefaultBranch     string
	AuthorName        string
	AuthorEmail       string
	RemoteURL         string
	Token             string
}

// PrepareTaskWorkspace ensures an isolated workspace directory exists for the given task.
// If the workspace already exists, it resumes execution on the existing branch.
// If it is new, it creates an isolated local clone from the base repository,
// sets the task branch, configures human author identity, and installs pre-push protection.
func (c *Client) PrepareTaskWorkspace(ctx context.Context, cfg WorkspaceConfig) (*TaskWorkspace, error) {
	if cfg.TaskID == "" {
		return nil, errors.New("task ID is required to prepare workspace")
	}

	branchName := cfg.BranchName
	if branchName == "" {
		branchName = fmt.Sprintf("task/%s", cfg.TaskID)
	}

	defaultBranch := cfg.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}

	authorName := cfg.AuthorName
	if authorName == "" {
		authorName = "Buchin"
	}

	authorEmail := cfg.AuthorEmail
	if authorEmail == "" {
		authorEmail = "buchin@dropsugar.com"
	}

	workspacesBase := cfg.WorkspacesBaseDir
	if workspacesBase == "" {
		workspacesBase = filepath.Join("data", "workspaces")
	}
	if err := os.MkdirAll(workspacesBase, 0755); err != nil {
		return nil, fmt.Errorf("create workspaces base dir: %w", err)
	}
	ensureLiveWorkingDir(workspacesBase, cfg.BaseRepoDir, os.TempDir(), "/")
	if absBase, err := filepath.Abs(workspacesBase); err == nil {
		workspacesBase = absBase
	}
	if cfg.BaseRepoDir != "" {
		if absRepo, err := filepath.Abs(cfg.BaseRepoDir); err == nil {
			cfg.BaseRepoDir = absRepo
		}
	}

	// Proactively prune stale and excess workspaces to prevent disk space exhaustion
	_, _ = c.PruneStaleWorkspaces(workspacesBase, 24*time.Hour, cfg.TaskID, 5)

	workspacePath := filepath.Join(workspacesBase, cfg.TaskID)

	ws := &TaskWorkspace{
		BaseRepoDir:   cfg.BaseRepoDir,
		TaskID:        cfg.TaskID,
		ProjectID:     cfg.ProjectID,
		Path:          workspacePath,
		BranchName:    branchName,
		DefaultBranch: defaultBranch,
		AuthorName:    authorName,
		AuthorEmail:   authorEmail,
	}

	gitDir := filepath.Join(workspacePath, ".git")
	if _, err := os.Stat(gitDir); err == nil {
		// An empty 0-commit workspace left over from an uninitialized base repo
		// should be replaced when a populated base or remote source is available.
		hasRemoteOrBase := cfg.RemoteURL != "" || (cfg.BaseRepoDir != "" && c.hasCommits(ctx, cfg.BaseRepoDir))
		if !c.hasCommits(ctx, workspacePath) && c.isWorktreeClean(ctx, workspacePath) && hasRemoteOrBase {
			_ = os.RemoveAll(workspacePath)
		}
	}
	if _, err := os.Stat(gitDir); err == nil {
		ws.BaseRef, err = c.bindWorkspaceBase(ctx, cfg.BaseRepoDir, workspacePath, defaultBranch)
		if err != nil {
			return nil, err
		}
		if err := c.pinWorkspaceBase(ctx, ws); err != nil {
			return nil, err
		}
		// Resume in place. A merge conflict is saved work, never permission to
		// reset, clean, delete the workspace, or rewind the task branch.
		if err := c.checkoutRetainedTaskBranch(ctx, workspacePath, branchName, ws.BaseCommit); err != nil {
			return nil, err
		}
		// If the retained task branch does not contain the newly pinned project baseline,
		// and the worktree is clean, reconcile them so the workspace is on the latest baseline.
		if ws.BaseCommit != "" {
			if contained, _ := c.CommitContained(ctx, workspacePath, ws.BaseCommit, "HEAD"); !contained {
				if head, err := c.GetLatestCommitSHA(ctx, workspacePath); err == nil && IsCommitHash(head) {
					if dirty, err := c.WorktreeHasForeignChanges(ctx, workspacePath); err == nil && !dirty {
						if reconciled, rErr := c.ReconcileCommits(ctx, workspacePath, head, ws.BaseCommit, fmt.Sprintf("Reconcile retained task branch %s with updated project baseline %s", branchName, ws.BaseCommit[:8])); rErr == nil && IsCommitHash(reconciled) {
							_ = exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "reset", "--hard", reconciled).Run()
						}
					}
				}
			}
		}
		if err := c.configureWorkspaceGitIdentity(workspacePath, authorName, authorEmail); err != nil {
			return nil, err
		}
		if err := c.installBranchProtectionHook(workspacePath, defaultBranch); err != nil {
			return nil, err
		}
		if err := c.isolateBuildOutput(ctx, workspacePath, cfg.BaseRepoDir); err != nil {
			return nil, err
		}
		c.linkWorkspaceDependencies(workspacePath, cfg.BaseRepoDir)
		return ws, nil
	}

	// New workspace -> Create parent directory
	if err := os.MkdirAll(workspacesBase, 0755); err != nil {
		return nil, fmt.Errorf("create workspaces base dir: %w", err)
	}

	// Perform clone
	// Linked worktrees use a .git file. Both Git layouts can be cloned locally
	// without a second remote download or a separate copy of the common object store.
	baseGitDir := filepath.Join(cfg.BaseRepoDir, ".git")
	if cfg.BaseRepoDir != "" {
		if fi, err := os.Stat(baseGitDir); err == nil && (fi.IsDir() || fi.Mode().IsRegular()) && (c.hasCommits(ctx, cfg.BaseRepoDir) || cfg.RemoteURL == "") {
			_ = os.RemoveAll(workspacePath)
			cloneCmd := exec.CommandContext(ctx, c.gitBinary, "-c", "core.hooksPath=/dev/null", "clone", "--local", cfg.BaseRepoDir, workspacePath)
			cloneCmd.Dir = workspacesBase
			cloneCmd.Env = verificationGitEnvironment()
			if out, err := cloneCmd.CombinedOutput(); err != nil {
				_ = os.RemoveAll(workspacePath)
				if cfg.RemoteURL == "" {
					return nil, fmt.Errorf("local clone from base repo failed: %s", string(out))
				}
			}
		}
	}

	// If workspace wasn't cloned from BaseRepoDir, clone from RemoteURL or init
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		if cfg.RemoteURL != "" {
			_ = os.RemoveAll(workspacePath)
			cloneCmd := exec.CommandContext(ctx, c.gitBinary, "-c", "core.hooksPath=/dev/null", "clone", "--quiet", cfg.RemoteURL, workspacePath)
			cloneCmd.Dir = workspacesBase
			cloneCmd.Env = verificationGitEnvironment()
			if out, err := cloneCmd.CombinedOutput(); err != nil {
				_ = os.RemoveAll(workspacePath)
				return nil, fmt.Errorf("remote clone failed: %s", string(out))
			}
		} else {
			// Fallback: init empty repo with default branch
			_ = os.MkdirAll(workspacePath, 0755)
			initCmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "init", "-b", defaultBranch)
			initCmd.Dir = workspacePath
			initCmd.Env = verificationGitEnvironment()
			if out, err := initCmd.CombinedOutput(); err != nil {
				_ = os.RemoveAll(workspacePath)
				return nil, fmt.Errorf("git init failed: %s", string(out))
			}
		}
	}

	// Configure remote origin if RemoteURL provided
	if cfg.RemoteURL != "" {
		_ = exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "remote", "set-url", "origin", cfg.RemoteURL).Run()
	}

	// Recover an existing local/remote task branch before creating a new one.
	baseRef, err := c.bindWorkspaceBase(ctx, cfg.BaseRepoDir, workspacePath, defaultBranch)
	if err != nil {
		return nil, err
	}
	ws.BaseRef = baseRef
	if err := c.pinWorkspaceBase(ctx, ws); err != nil {
		return nil, err
	}
	if err := c.checkoutRetainedTaskBranch(ctx, workspacePath, branchName, ws.BaseCommit); err != nil {
		return nil, err
	}

	// Configure human author identity
	if err := c.configureWorkspaceGitIdentity(workspacePath, authorName, authorEmail); err != nil {
		return nil, err
	}

	// Install branch protection pre-push hook
	if err := c.installBranchProtectionHook(workspacePath, defaultBranch); err != nil {
		return nil, err
	}

	if err := c.isolateBuildOutput(ctx, workspacePath, cfg.BaseRepoDir); err != nil {
		return nil, err
	}
	c.linkWorkspaceDependencies(workspacePath, cfg.BaseRepoDir)

	return ws, nil
}

// AttachPrebuiltWorkspace inspects an existing server-prepared isolated task
// worktree (such as cuan/task-* or cuan/recovered-*) and populates its branch
// and baseline commit metadata without resetting or replacing the directory.
func (c *Client) AttachPrebuiltWorkspace(ctx context.Context, path, defaultBranch string) (*TaskWorkspace, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("prebuilt workspace path is required")
	}
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	branchOut, err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "branch", "--show-current").Output()
	if err != nil {
		return nil, fmt.Errorf("read prebuilt workspace branch: %w", err)
	}
	ws := &TaskWorkspace{
		Path:          path,
		BranchName:    strings.TrimSpace(string(branchOut)),
		DefaultBranch: defaultBranch,
	}
	for _, ref := range []string{
		"refs/remotes/cuan-base/" + defaultBranch,
		"refs/remotes/origin/" + defaultBranch,
		"refs/heads/" + defaultBranch,
	} {
		raw, err := exec.CommandContext(ctx, c.gitBinary, "-C", path, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Output()
		if err != nil {
			continue
		}
		commit := strings.TrimSpace(string(raw))
		if IsCommitHash(commit) {
			ws.BaseRef = ref
			ws.BaseCommit = commit
			break
		}
	}
	return ws, nil
}

// Pin the imported branch before execution. Moving its remote-tracking alias
// later must not change which code/verification contract this attempt compares.
func (c *Client) pinWorkspaceBase(ctx context.Context, ws *TaskWorkspace) error {
	if ws.BaseRef == "" {
		return nil
	}
	raw, err := exec.CommandContext(ctx, c.gitBinary, "-C", ws.Path, "rev-parse", "--verify", "--end-of-options", ws.BaseRef+"^{commit}").Output()
	if err != nil {
		return errors.New("selected project baseline could not be pinned; saved task files were preserved")
	}
	ws.BaseCommit = strings.TrimSpace(string(raw))
	if !IsCommitHash(ws.BaseCommit) {
		return errors.New("selected project baseline commit is unavailable; saved task files were preserved")
	}
	return nil
}

func (c *Client) hasCommits(ctx context.Context, repoDir string) bool {
	if repoDir == "" {
		return false
	}
	return exec.CommandContext(ctx, c.gitBinary, "-C", repoDir, "rev-parse", "--verify", "HEAD^{commit}").Run() == nil
}

func (c *Client) isWorktreeClean(ctx context.Context, repoDir string) bool {
	out, err := exec.CommandContext(ctx, c.gitBinary, "-C", repoDir, "status", "--porcelain").Output()
	return err == nil && !HasForeignWorktreeChanges(out)
}
func isGitIndexLockContention(msg string) bool {
	return strings.Contains(msg, "index.lock") && (strings.Contains(msg, "File exists") || strings.Contains(msg, "locked") || strings.Contains(msg, "Unable to create"))
}

// executeGitWithRetry executes a git command, retrying with backoff if .git/index.lock contention is detected.
func executeGitWithRetry(ctx context.Context, cmdFn func() *exec.Cmd, maxRetries int, delay time.Duration) ([]byte, error) {
	var lastErr error
	var lastOut []byte
	for attempt := 0; attempt <= maxRetries; attempt++ {
		cmd := cmdFn()
		out, err := cmd.CombinedOutput()
		if err == nil {
			return out, nil
		}
		lastErr = err
		lastOut = out
		if isGitIndexLockContention(string(out)) && attempt < maxRetries {
			select {
			case <-ctx.Done():
				return lastOut, ctx.Err()
			case <-time.After(delay):
				continue
			}
		}
		break
	}
	return lastOut, lastErr
}

// checkoutRetainedTaskBranch never rewinds an existing branch or discards files.
func (c *Client) checkoutRetainedTaskBranch(ctx context.Context, dir, branch, baseRef string) error {
	currentCmd := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	currentCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	current, err := currentCmd.Output()
	if err == nil && strings.TrimSpace(string(current)) == branch {
		return nil // Also preserve an in-progress merge/index on this branch.
	}
	args := []string{"-C", dir, "checkout"}
	localCmd := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	localCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	if err := localCmd.Run(); err == nil {
		args = append(args, branch)
	} else {
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			return errors.New("retained workspace branch could not be inspected; saved files were preserved")
		}
		remoteCmd := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch)
		remoteCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		if err := remoteCmd.Run(); err == nil {
			args = append(args, "-b", branch, "--track", "origin/"+branch)
		} else {
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
				return errors.New("retained task branch could not be verified; saved files were preserved")
			}
			args = append(args, "-b", branch)
			if baseRef != "" {
				args = append(args, baseRef)
			}
		}
	}
	if out, err := executeGitWithRetry(ctx, func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, c.gitBinary, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		return cmd
	}, 2, 250*time.Millisecond); err != nil {
		return fmt.Errorf("task branch checkout needs reconciliation; saved files, commits and conflicts were preserved: %s", string(out))
	}
	return nil
}

// isGitRepoRoot reports whether dir itself is the top-level of a Git working
// tree (or bare repo), preventing git -C from walking up into a parent repo and
// falsely matching an unrelated branch when dir is empty or uninitialized.
func (c *Client) isGitRepoRoot(ctx context.Context, dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	out, err := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "rev-parse", "--is-bare-repository").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// Import the selected cache ref without changing its working tree or the
// retained task branch. A local clone's HEAD need not be the selected branch.
func (c *Client) bindWorkspaceBase(ctx context.Context, source, destination, branch string) (string, error) {
	var err error
	destination, err = filepath.Abs(destination)
	if err != nil {
		return "", err
	}
	if source == "" {
		source = destination
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return "", err
	}
	if !c.isGitRepoRoot(ctx, source) {
		if source != destination {
			return c.bindWorkspaceBase(ctx, "", destination, branch)
		}
		return "", nil
	}
	for _, ref := range []string{"refs/remotes/origin/" + branch, "refs/heads/" + branch} {
		if exec.CommandContext(ctx, c.gitBinary, "-C", source, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Run() != nil {
			continue
		}
		bound := "refs/remotes/cuan-base/" + branch
		if out, err := exec.CommandContext(ctx, c.gitBinary, "-C", destination, "fetch", "--no-tags", "--no-write-fetch-head", "--", source, "+"+ref+":"+bound).CombinedOutput(); err != nil {
			detail := strings.TrimSpace(agent.MaskSecrets(string(out), nil))
			if detail != "" {
				return "", fmt.Errorf("current project base could not be read; retained task files were preserved: %w (%s)", err, detail)
			}
			return "", fmt.Errorf("current project base could not be read; retained task files were preserved: %w", err)
		}
		return bound, nil
	}
	if source != destination {
		return c.bindWorkspaceBase(ctx, "", destination, branch)
	}
	if exec.CommandContext(ctx, c.gitBinary, "-C", destination, "rev-parse", "--verify", "HEAD^{commit}").Run() == nil {
		if out, err := exec.CommandContext(ctx, c.gitBinary, "-C", destination, "for-each-ref", "--format=%(refname:short)", "refs/heads").Output(); err == nil {
			heads := strings.Fields(string(out))
			allTaskBranches := len(heads) > 0
			for _, h := range heads {
				if !strings.HasPrefix(h, "task/") {
					allTaskBranches = false
					break
				}
			}
			if allTaskBranches {
				return "", nil
			}
		}
		return "", errors.New("selected project base branch is unavailable; retained task files were preserved")
	}
	return "", nil // Empty/new repositories retain their initial branch behavior.
}

// configureWorkspaceGitIdentity sets user.name and user.email in local repository config.
func (c *Client) configureWorkspaceGitIdentity(workspacePath, name, email string) error {
	cmdName := exec.Command(c.gitBinary, "-C", workspacePath, "config", "user.name", name)
	if out, err := cmdName.CombinedOutput(); err != nil {
		return fmt.Errorf("set git user.name: %s", string(out))
	}

	cmdEmail := exec.Command(c.gitBinary, "-C", workspacePath, "config", "user.email", email)
	if out, err := cmdEmail.CombinedOutput(); err != nil {
		return fmt.Errorf("set git user.email: %s", string(out))
	}

	return nil
}

// installBranchProtectionHook places an executable pre-push hook in the workspace repository
// that rejects direct pushes to the default branch (main/master).
func (c *Client) installBranchProtectionHook(workspacePath, defaultBranch string) error {
	if isGitWorktreeCheckout(workspacePath) {
		// Linked worktrees share .git/hooks with their base repo; never mutate
		// the base repo's hooks from a task subfolder. Server-side push APIs
		// enforce branch protection for linked worktrees.
		return nil
	}
	hooksDir := filepath.Join(workspacePath, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0755); err != nil {
		return fmt.Errorf("create hooks dir: %w", err)
	}

	prePushScript := fmt.Sprintf(`#!/bin/sh
# Cuan Pre-Push Hook: Branch Protection Guardrail
# Prevents coding agents from pushing directly to the protected default branch.

protected_branch="%s"

while read local_ref local_oid remote_ref remote_oid
do
    if [ "$remote_ref" = "refs/heads/$protected_branch" ] || [ "$remote_ref" = "refs/heads/main" ] || [ "$remote_ref" = "refs/heads/master" ]; then
        echo "============================================================" >&2
        echo "ERROR: Direct push to protected default branch '$remote_ref' is PROHIBITED." >&2
        echo "Task workspaces must publish through an Owner-authorized project release path." >&2
        echo "============================================================" >&2
        exit 1
    fi
done

exit 0
`, defaultBranch)

	hookPath := filepath.Join(hooksDir, "pre-push")
	if err := os.WriteFile(hookPath, []byte(prePushScript), 0755); err != nil {
		return fmt.Errorf("write pre-push hook: %w", err)
	}

	return nil
}

// linkWorkspaceDependencies links node_modules and built web assets into the workspace
// from base repository or shared cache to ensure lean fast execution and reliable tests.
func (c *Client) linkWorkspaceDependencies(workspacePath, baseRepoDir string) {
	webDir := filepath.Join(workspacePath, "web")
	if _, err := os.Stat(webDir); err != nil {
		return
	}

	targetNodeModules := filepath.Join(webDir, "node_modules")
	if _, err := os.Lstat(targetNodeModules); err != nil {
		candidates := []string{
			filepath.Join(baseRepoDir, "web", "node_modules"),
			filepath.Join(baseRepoDir, "node_modules"),
			"/opt/cuan/data/projects/default/web/node_modules",
			"/opt/cuan/data/projects/task-workspaces/8405093f307a3e147d1170d23842c8c3575c98adfbec715451e76e215a9a530b/web/node_modules",
		}
		for _, cand := range candidates {
			if cand != "" {
				if realPath, rErr := filepath.EvalSymlinks(cand); rErr == nil {
					if fi, sErr := os.Stat(realPath); sErr == nil && fi.IsDir() {
						_ = os.Symlink(cand, targetNodeModules)
						break
					}
				}
			}
		}
	}

}

// CommitChanges stages changed paths in workspace (explicit paths, never bare
// `git add -A`, excluding untracked agent-tool state) and commits with the
// configured author identity. Returns the commit SHA, or current HEAD if there
// are no changes.
func (c *Client) CommitChanges(ctx context.Context, workspacePath, message, authorName, authorEmail string) (string, error) {
	// Cuan writes harness config into every workspace it runs. Keep that
	// plumbing out of the user's commit instead of staging it with everything
	// else; a task must never publish platform internals to a client repo.
	if err := c.excludeHarnessWorkspaceFiles(ctx, workspacePath); err != nil {
		return "", err
	}

	statusCmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	statusCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	statusOut, err := statusCmd.Output()
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}

	paths := parseChangedPathsForStaging(statusOut)
	if len(paths) > 0 {
		if err := c.stageExplicitPaths(ctx, workspacePath, paths); err != nil {
			return "", err
		}
	}

	return c.commitStagedChanges(ctx, workspacePath, message, authorName, authorEmail)
}

// ListChangedPaths returns repository-relative changed paths in workspacePath,
// excluding untracked agent-tool state files.
func (c *Client) ListChangedPaths(ctx context.Context, workspacePath string) ([]string, error) {
	if err := c.excludeHarnessWorkspaceFiles(ctx, workspacePath); err != nil {
		return nil, err
	}
	statusCmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	statusCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	statusOut, err := statusCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	return parseChangedPathsForStaging(statusOut), nil
}

// CommitExplicitChanges stages and commits ONLY the specified repository-relative
// paths, leaving any unrelated dirty or untracked files untouched in the worktree.
func (c *Client) CommitExplicitChanges(ctx context.Context, workspacePath string, paths []string, message, authorName, authorEmail string) (string, error) {
	if err := c.excludeHarnessWorkspaceFiles(ctx, workspacePath); err != nil {
		return "", err
	}

	cleaned := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		rel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(p)))
		if rel == "" || rel == "." || strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", fmt.Errorf("invalid explicit path for commit: %q", p)
		}
		if IsUntrackedAgentToolState(rel) {
			continue
		}
		if _, exists := seen[rel]; exists {
			continue
		}
		seen[rel] = struct{}{}
		cleaned = append(cleaned, rel)
	}
	if len(cleaned) == 0 {
		return c.GetLatestCommitSHA(ctx, workspacePath)
	}

	if err := c.stageExplicitPaths(ctx, workspacePath, cleaned); err != nil {
		return "", err
	}
	return c.commitStagedChanges(ctx, workspacePath, message, authorName, authorEmail)
}

// parseChangedPathsForStaging parses `git status --porcelain=v1 -z` output into
// explicit repository-relative paths that have unstaged or untracked changes,
// skipping already-staged-only entries (such as the old path of a `git mv`) and
// untracked agent-tool state files.
func parseChangedPathsForStaging(porcelainZ []byte) []string {
	if len(porcelainZ) == 0 {
		return nil
	}
	tokens := strings.Split(string(porcelainZ), "\x00")
	paths := make([]string, 0, len(tokens))
	seen := make(map[string]struct{}, len(tokens))
	add := func(p string) {
		rel := strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
		if rel == "" {
			return
		}
		if _, ok := seen[rel]; ok {
			return
		}
		seen[rel] = struct{}{}
		paths = append(paths, rel)
	}
	for i := 0; i < len(tokens); i++ {
		entry := tokens[i]
		if len(entry) < 4 {
			continue
		}
		status := entry[:2]
		path := entry[3:]
		// Renames and copies in -z format are followed by the original path token.
		isRenameOrCopy := status[0] == 'R' || status[0] == 'C' || status[1] == 'R' || status[1] == 'C'
		if isRenameOrCopy && i+1 < len(tokens) {
			i++
		}
		// Include staged-only entries as well as unstaged/untracked changes so
		// pre-staged task files are not silently dropped from explicit commits.
		if status[0] == ' ' && status[1] == ' ' {
			continue
		}
		if status == "??" && IsUntrackedAgentToolState(path) {
			continue
		}
		add(path)
	}
	return paths
}

func (c *Client) stageExplicitPaths(ctx context.Context, workspacePath string, paths []string) error {
	// Stage only explicit paths with index lock retry resilience.
	const chunkSize = 100
	for start := 0; start < len(paths); start += chunkSize {
		end := start + chunkSize
		if end > len(paths) {
			end = len(paths)
		}
		args := make([]string, 0, 5+(end-start))
		args = append(args, "-C", workspacePath, "add", "-A", "--")
		args = append(args, paths[start:end]...)
		if out, err := executeGitWithRetry(ctx, func() *exec.Cmd {
			cmd := exec.CommandContext(ctx, c.gitBinary, args...)
			cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
			return cmd
		}, 2, 250*time.Millisecond); err != nil {
			return fmt.Errorf("git add: %s", string(out))
		}
	}
	return nil
}

func (c *Client) commitStagedChanges(ctx context.Context, workspacePath, message, authorName, authorEmail string) (string, error) {

	// Verify there are staged changes (ignoring unrelated unstaged files).
	diffCmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "diff", "--cached", "--name-only")
	diffCmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	diffOut, err := diffCmd.Output()
	if err != nil {
		return "", fmt.Errorf("git diff --cached: %w", err)
	}
	if len(strings.TrimSpace(string(diffOut))) == 0 {
		return c.GetLatestCommitSHA(ctx, workspacePath)
	}

	if authorName == "" {
		authorName = "Buchin"
	}
	if authorEmail == "" {
		authorEmail = "buchin@dropsugar.com"
	}

	authorFlag := fmt.Sprintf("%s <%s>", authorName, authorEmail)

	// Ensure author/committer env variables and GIT_OPTIONAL_LOCKS are preserved
	env := os.Environ()
	env = append(env,
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_AUTHOR_NAME="+authorName,
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+authorName,
		"GIT_COMMITTER_EMAIL="+authorEmail,
	)

	if out, err := executeGitWithRetry(ctx, func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "commit", "-m", message, "--author", authorFlag)
		cmd.Env = env
		return cmd
	}, 2, 250*time.Millisecond); err != nil {
		return "", fmt.Errorf("git commit: %s", string(out))
	}

	return c.GetLatestCommitSHA(ctx, workspacePath)
}

// PushTaskBranch pushes the specified task branch to the remote repository.
// Protects default branch against accidental push attempts.
func (c *Client) PushTaskBranch(ctx context.Context, workspacePath, branchName, defaultBranch, token string) error {
	trimmedBranch := strings.TrimSpace(branchName)
	if trimmedBranch == "" {
		return errors.New("branch name cannot be empty")
	}

	// Protection check: Reject push if targeting main/master/default branch
	if trimmedBranch == defaultBranch || trimmedBranch == "main" || trimmedBranch == "master" {
		return ErrDefaultBranchProtected
	}

	secretsToMask := []string{}
	if token != "" {
		secretsToMask = append(secretsToMask, token, "x-access-token:"+token)
	}

	cmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "push", "-u", "origin", trimmedBranch)
	if token != "" {
		cmd.Env = repositoryEnvironment(token)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	maskedStderr := agent.MaskSecrets(stderr.String(), secretsToMask)

	if runErr != nil {
		if strings.Contains(maskedStderr, "is PROHIBITED") {
			return ErrDefaultBranchProtected
		}
		return fmt.Errorf("git push branch '%s' failed: %s", trimmedBranch, maskedStderr)
	}

	return nil
}

// GetLatestCommitSHA returns the 40-character hexadecimal commit hash of HEAD.
func (c *Client) GetLatestCommitSHA(ctx context.Context, workspacePath string) (string, error) {
	cmd := exec.CommandContext(ctx, c.gitBinary, "-C", workspacePath, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// GetDiffSummary produces a stat summary of changes comparing current HEAD to baseBranch.
func (c *Client) GetDiffSummary(ctx context.Context, workspacePath, baseBranch string) (string, error) {
	if baseBranch == "" {
		baseBranch = "main"
	}

	// Try comparing baseBranch...HEAD
	out, err := c.snapshotGit(ctx, workspacePath, "diff", "--no-ext-diff", "--no-textconv", "--stat", baseBranch+"...HEAD")
	// A bound baseline is authoritative, including an empty diff. Never
	// substitute an unrelated previous commit when no task changes exist.
	if strings.HasPrefix(baseBranch, "refs/") || IsCommitHash(baseBranch) {
		return strings.TrimSpace(string(out)), err
	}
	if err == nil && len(strings.TrimSpace(string(out))) > 0 {
		return strings.TrimSpace(string(out)), nil
	}

	// Fallback to origin/baseBranch...HEAD
	outRemote, errRemote := c.snapshotGit(ctx, workspacePath, "diff", "--no-ext-diff", "--no-textconv", "--stat", "origin/"+baseBranch+"...HEAD")
	if errRemote == nil && len(strings.TrimSpace(string(outRemote))) > 0 {
		return strings.TrimSpace(string(outRemote)), nil
	}

	// Fallback to diff against HEAD~1
	outPrev, errPrev := c.snapshotGit(ctx, workspacePath, "diff", "--no-ext-diff", "--no-textconv", "--stat", "HEAD~1...HEAD")
	if errPrev == nil && len(strings.TrimSpace(string(outPrev))) > 0 {
		return strings.TrimSpace(string(outPrev)), nil
	}

	// Fallback to git status --short
	outStatus, _ := c.snapshotGit(ctx, workspacePath, "status", "--short")
	if len(strings.TrimSpace(string(outStatus))) > 0 {
		return strings.TrimSpace(string(outStatus)), nil
	}

	return "No file modifications recorded in diff.", nil
}

// ensureLiveWorkingDir recovers the process working directory if it was unlinked
// (for example, when a pruned release or workspace directory was the runner's cwd).
func ensureLiveWorkingDir(fallbacks ...string) {
	if _, err := os.Getwd(); err == nil {
		return
	}
	for _, dir := range fallbacks {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if os.Chdir(dir) == nil {
				return
			}
		}
	}
}

// PruneStaleWorkspaces scans workspacesBase and cleans up stale or excess task workspaces.
// It skips the current activeTaskID, hidden directories (such as .task-execution-locks),
// and any workspace whose task execution lock is actively held.
//
// Age and count nominate candidates, but deletion additionally requires a clean
// repository (including ignored files) and no commits beyond remote-tracking
// refs. Unknown or protected work can therefore exceed the count/age targets.
// The sweep is bounded to sixty seconds, inspects oldest directories first,
// and deletion holds the execution lock.
//
// Returns the number of workspaces pruned and any error encountered while reading the directory.
func (c *Client) PruneStaleWorkspaces(workspacesBase string, maxAge time.Duration, activeTaskID string, maxWorkspaces int) (int, error) {
	if workspacesBase == "" {
		return 0, nil
	}
	ensureLiveWorkingDir(workspacesBase, os.TempDir(), "/")

	entries, err := os.ReadDir(workspacesBase)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read workspaces base dir: %w", err)
	}

	locksDir := filepath.Join(workspacesBase, ".task-execution-locks")
	if err := os.MkdirAll(locksDir, 0700); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	type candidate struct {
		taskID   string
		path     string
		lockPath string
		modTime  time.Time
	}

	var candidates []candidate
	for _, entry := range entries {
		name := entry.Name()
		// Skip files and hidden directories (e.g. .task-execution-locks)
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		// Never prune the currently active task
		if activeTaskID != "" && name == activeTaskID {
			continue
		}
		lockFile := filepath.Join(locksDir, name+".lock")
		if active, aErr := taskprocess.Active(lockFile); aErr == nil && active {
			continue
		}
		wsPath := filepath.Join(workspacesBase, name)
		info, iErr := entry.Info()
		if iErr != nil {
			statInfo, sErr := os.Stat(wsPath)
			if sErr != nil {
				continue
			}
			info = statInfo
		}
		candidates = append(candidates, candidate{
			taskID:   name,
			path:     wsPath,
			lockPath: lockFile,
			modTime:  info.ModTime(),
		})
	}
	// Always inspect oldest workspaces first so a large backlog drains steadily
	// instead of repeatedly timing out on the same newest directories.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].modTime.Before(candidates[j].modTime)
	})

	var remaining []candidate
	prunedCount := 0
	for _, cand := range candidates {
		if ctx.Err() != nil {
			return prunedCount, nil
		}
		// Phase 1: Prune if older than maxAge
		if maxAge > 0 && time.Since(cand.modTime) > maxAge {
			if c.pruneRecreatableWorkspace(ctx, cand.path, cand.lockPath) {
				prunedCount++
			}
			continue
		}
		remaining = append(remaining, cand)
	}

	// Phase 2: FIFO rotation if count exceeds maxWorkspaces
	if maxWorkspaces > 0 && len(remaining) > maxWorkspaces {
		excess := len(remaining) - maxWorkspaces
		for i := 0; i < excess; i++ {
			if ctx.Err() != nil {
				return prunedCount, nil
			}
			if c.pruneRecreatableWorkspace(ctx, remaining[i].path, remaining[i].lockPath) {
				prunedCount++
			}
		}
	}

	return prunedCount, nil
}

// Age/count alone never prove saved work is disposable. Keep unknown repos,
// tracked/untracked/ignored files (except exact regenerable Cuan MCP defaults),
// conflicts, stashes and unpublished commits.
// Hold the same execution lock throughout inspection and deletion; never unlink
// its inode while another worker may be waiting to acquire it.
func (c *Client) pruneRecreatableWorkspace(ctx context.Context, dir, lockPath string) bool {
	absLock, err := filepath.Abs(lockPath)
	if err != nil {
		return false
	}
	lock, err := taskprocess.Acquire(absLock)
	if err != nil {
		return false
	}
	defer lock.Close()
	if IsMultiRepoContainer(dir) {
		repos, err := c.DiscoverWorkspaceRepos(ctx, dir)
		if err != nil {
			return false
		}
		for _, repo := range repos {
			status, sErr := exec.CommandContext(ctx, c.gitBinary, "-C", repo.Path, "status", "--porcelain", "--untracked-files=normal", "--ignored=matching").Output()
			if sErr != nil || !reconstructibleWorkspaceStatus(repo.Path, status) {
				return false
			}
			local, lErr := exec.CommandContext(ctx, c.gitBinary, "-C", repo.Path, "rev-list", "--max-count=1", "--all", "HEAD", "--not", "--remotes").Output()
			if lErr != nil || len(bytes.TrimSpace(local)) != 0 || ctx.Err() != nil {
				return false
			}
		}
		for _, repo := range repos {
			if isGitWorktreeCheckout(repo.Path) && repo.BaseRepoDir != "" {
				_ = c.RemoveRepoWorktree(ctx, repo.BaseRepoDir, repo.Path)
			}
		}
		return os.RemoveAll(dir) == nil
	}
	status, err := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "status", "--porcelain", "--untracked-files=normal", "--ignored=matching").Output()
	if err != nil || !reconstructibleWorkspaceStatus(dir, status) {
		return false
	}
	local, err := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "rev-list", "--max-count=1", "--all", "HEAD", "--not", "--remotes").Output()
	if err != nil || len(bytes.TrimSpace(local)) != 0 || ctx.Err() != nil {
		return false
	}
	return os.RemoveAll(dir) == nil
}

// PruneMergedCuanBranches prunes stale worktree metadata and safely deletes
// local cuan/task-* and cuan/recovered-* branches that are already merged into
// targetBranch (or HEAD if targetBranch is empty/unavailable) and not bound to
// any active worktree.
func (c *Client) PruneMergedCuanBranches(ctx context.Context, repoDir, targetBranch string) (int, error) {
	if strings.TrimSpace(repoDir) == "" {
		return 0, nil
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err != nil {
		return 0, nil
	}

	_ = exec.CommandContext(ctx, c.gitBinary, "-C", repoDir, "worktree", "prune").Run()

	targetRef := "HEAD"
	if tb := strings.TrimSpace(targetBranch); tb != "" {
		if err := exec.CommandContext(ctx, c.gitBinary, "-C", repoDir, "rev-parse", "--verify", tb).Run(); err == nil {
			targetRef = tb
		}
	}

	out, err := exec.CommandContext(ctx, c.gitBinary, "-C", repoDir, "branch", "--merged", targetRef).Output()
	if err != nil {
		return 0, fmt.Errorf("list merged branches: %w", err)
	}

	deleted := 0
	for _, rawLine := range strings.Split(string(out), "\n") {
		if ctx.Err() != nil {
			break
		}
		if len(rawLine) == 0 {
			continue
		}
		// Never touch the checked-out branch (*) or any branch bound to an active worktree (+).
		if rawLine[0] == '*' || rawLine[0] == '+' {
			continue
		}
		branch := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(branch, "cuan/task-") && !strings.HasPrefix(branch, "cuan/recovered-") && !strings.HasPrefix(branch, "task/") {
			continue
		}
		if err := exec.CommandContext(ctx, c.gitBinary, "-C", repoDir, "branch", "-d", branch).Run(); err == nil {
			deleted++
		}
	}
	return deleted, nil
}

// PruneReconstructedWorkspaces prunes stale reconstructed/<hash>/worktree
// directories using the same safety invariants as PruneStaleWorkspaces.
func (c *Client) PruneReconstructedWorkspaces(reconstructedBase string, maxAge time.Duration, maxWorkspaces int) (int, error) {
	if reconstructedBase == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(reconstructedBase)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read reconstructed base dir: %w", err)
	}

	locksDir := filepath.Join(reconstructedBase, ".task-execution-locks")
	if err := os.MkdirAll(locksDir, 0700); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type candidate struct {
		key      string
		parent   string
		worktree string
		modTime  time.Time
	}

	var remaining []candidate
	pruned := 0

	for _, entry := range entries {
		if ctx.Err() != nil {
			return pruned, nil
		}
		key := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(key, ".") {
			continue
		}
		parent := filepath.Join(reconstructedBase, key)
		wtPath := filepath.Join(parent, "worktree")
		info, sErr := os.Stat(wtPath)
		if sErr != nil || !info.IsDir() {
			continue
		}
		lockFile := filepath.Join(locksDir, key+".lock")
		if active, aErr := taskprocess.Active(lockFile); aErr == nil && active {
			continue
		}
		cand := candidate{key: key, parent: parent, worktree: wtPath, modTime: info.ModTime()}
		if maxAge > 0 && time.Since(cand.modTime) > maxAge {
			if c.pruneRecreatableWorkspace(ctx, cand.worktree, lockFile) {
				_ = os.Remove(cand.parent) // remove parent only if now empty
				pruned++
			}
			continue
		}
		remaining = append(remaining, cand)
	}

	if maxWorkspaces > 0 && len(remaining) > maxWorkspaces {
		sort.Slice(remaining, func(i, j int) bool {
			return remaining[i].modTime.Before(remaining[j].modTime)
		})
		excess := len(remaining) - maxWorkspaces
		for i := 0; i < excess; i++ {
			cand := remaining[i]
			lockFile := filepath.Join(locksDir, cand.key+".lock")
			if c.pruneRecreatableWorkspace(ctx, cand.worktree, lockFile) {
				_ = os.Remove(cand.parent)
				pruned++
			}
		}
	}

	return pruned, nil
}
