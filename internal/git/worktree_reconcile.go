package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	// ReconcileClean indicates the task worktree reconciled cleanly with the target branch.
	ReconcileClean = "clean"
	// ReconcileConflict indicates a conflict occurred in the task worktree and may be
	// resolved by the task agent inside its isolated worktree before re-running tests.
	ReconcileConflict = "conflict"
	// ReconcileBlocked indicates the conflict could not be resolved within the retry budget
	// and must be escalated to the Owner as `blocked` without mutating the target branch.
	ReconcileBlocked = "blocked"

	// ReconcileStrategyRebase rebases the task branch onto the fetched target branch.
	ReconcileStrategyRebase = "rebase"
	// ReconcileStrategyMerge merges the fetched target branch into the task branch.
	ReconcileStrategyMerge = "merge"
)

// ReconcileRequest configures a fetch -> rebase/merge reconciliation inside an
// isolated task worktree. The base repository target branch is never mutated.
type ReconcileRequest struct {
	WorktreePath        string
	BaseRepoDir         string
	TargetBranch        string
	Strategy            string // "rebase" (default) or "merge"
	ConflictAttempt     int    // 0 on first reconciliation; incremented on retry
	MaxConflictAttempts int    // default 1 retry after initial conflict
	AbortOnBlocked      bool   // abort in-progress rebase/merge when escalating to blocked
}

// ReconcileResult describes the outcome of task-worktree reconciliation.
type ReconcileResult struct {
	Status                 string
	BaseRef                string
	BaseCommit             string
	TargetCommitBefore     string
	HeadCommit             string
	ConflictFiles          []string
	NeedsBlockedEscalation bool
}

// ReconcileTaskWorktree fetches the latest target branch from BaseRepoDir into the
// task worktree's tracking ref and reconciles using rebase or merge without AI.
// On conflict, the target branch in BaseRepoDir remains untouched.
func (c *Client) ReconcileTaskWorktree(ctx context.Context, req ReconcileRequest) (*ReconcileResult, error) {
	wsPath := strings.TrimSpace(req.WorktreePath)
	if wsPath == "" {
		return nil, errors.New("task worktree path is required")
	}
	targetBranch := strings.TrimSpace(req.TargetBranch)
	if targetBranch == "" {
		return nil, errors.New("target branch is required")
	}
	strategy := strings.TrimSpace(strings.ToLower(req.Strategy))
	if strategy == "" {
		strategy = ReconcileStrategyRebase
	}
	if strategy != ReconcileStrategyRebase && strategy != ReconcileStrategyMerge {
		return nil, fmt.Errorf("unsupported reconciliation strategy: %q", req.Strategy)
	}
	maxAttempts := req.MaxConflictAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	// Validate target branch ref name.
	if err := exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "check-ref-format", "--branch", targetBranch).Run(); err != nil {
		return nil, fmt.Errorf("invalid target branch name %q: %w", targetBranch, err)
	}

	result := &ReconcileResult{}

	// Record target branch commit in BaseRepoDir (read-only) before reconciliation.
	if baseDir := strings.TrimSpace(req.BaseRepoDir); baseDir != "" {
		if out, err := exec.CommandContext(ctx, c.gitBinary, "-C", baseDir, "rev-parse", "--verify", "refs/heads/"+targetBranch+"^{commit}").Output(); err == nil {
			result.TargetCommitBefore = strings.TrimSpace(string(out))
		}
	}

	// Fetch latest target branch into refs/remotes/cuan-base/<targetBranch>.
	baseRef, err := c.bindWorkspaceBase(ctx, req.BaseRepoDir, wsPath, targetBranch)
	if err != nil {
		return nil, err
	}
	if baseRef == "" {
		return nil, fmt.Errorf("target branch %q could not be fetched", targetBranch)
	}
	result.BaseRef = baseRef

	baseCommitOut, err := exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "rev-parse", "--verify", baseRef+"^{commit}").Output()
	if err != nil {
		return nil, fmt.Errorf("resolve fetched base ref %s: %w", baseRef, err)
	}
	result.BaseCommit = strings.TrimSpace(string(baseCommitOut))

	// Run rebase or merge inside the isolated task worktree only.
	var cmd *exec.Cmd
	if strategy == ReconcileStrategyRebase {
		cmd = exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "rebase", baseRef)
	} else {
		cmd = exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "merge", "--no-edit", baseRef)
	}
	cmd.Env = verificationGitEnvironment()
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		head, err := c.GetLatestCommitSHA(ctx, wsPath)
		if err != nil {
			return nil, err
		}
		result.Status = ReconcileClean
		result.HeadCommit = head
		return result, nil
	}

	// Inspect unmerged/conflicted files.
	conflictFiles := c.listConflictedFiles(ctx, wsPath)
	if len(conflictFiles) == 0 {
		// Abort any in-progress rebase/merge state so non-conflict failures
		// never leave the task worktree wedged.
		c.abortReconcile(ctx, wsPath, strategy)
		return nil, fmt.Errorf("reconcile %s failed: %s: %w", strategy, strings.TrimSpace(string(out)), runErr)
	}
	result.ConflictFiles = conflictFiles

	if req.ConflictAttempt >= maxAttempts {
		result.Status = ReconcileBlocked
		result.NeedsBlockedEscalation = true
		if req.AbortOnBlocked {
			c.abortReconcile(ctx, wsPath, strategy)
		}
		return result, ErrMergeConflict
	}

	result.Status = ReconcileConflict
	return result, ErrMergeConflict
}

func (c *Client) listConflictedFiles(ctx context.Context, wsPath string) []string {
	out, err := exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "diff", "--name-only", "--diff-filter=U").Output()
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			files = append(files, trimmed)
		}
	}
	return files
}

func (c *Client) abortReconcile(ctx context.Context, wsPath, strategy string) {
	if strategy == ReconcileStrategyRebase {
		_ = exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "rebase", "--abort").Run()
	} else {
		_ = exec.CommandContext(ctx, c.gitBinary, "-C", wsPath, "merge", "--abort").Run()
	}
}
