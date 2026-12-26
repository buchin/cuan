package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// MaxTaskBundleBytes bounds git bundle uploads sent from remote runners to /publish.
const MaxTaskBundleBytes = 50 << 20

// CreateBranchBundle writes a verified git bundle containing refs/heads/<branch>
// pointing at expectedCommit. Callers must invoke cleanup when finished.
func (c *Client) CreateBranchBundle(ctx context.Context, repoDir, branch, expectedCommit string) (string, func(), error) {
	noop := func() {}
	branch = strings.TrimSpace(branch)
	expectedCommit = strings.TrimSpace(expectedCommit)
	if !IsCommitHash(expectedCommit) || branch == "" {
		return "", noop, errors.New("valid branch name and commit SHA are required for git bundle")
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, c.gitBinary, append([]string{"-C", repoDir}, args...)...)
		cmd.Env = repositoryEnvironment("")
		out, err := cmd.Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && len(ee.Stderr) > 0 {
				return strings.TrimSpace(string(ee.Stderr)), err
			}
		}
		return strings.TrimSpace(string(out)), err
	}
	if _, err := run("check-ref-format", "--branch", branch); err != nil {
		return "", noop, fmt.Errorf("invalid branch name %q: %w", branch, err)
	}
	head, err := run("rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return "", noop, fmt.Errorf("resolve task branch %q: %w", branch, err)
	}
	if head != expectedCommit {
		return "", noop, fmt.Errorf("task branch %q points to %s, expected %s", branch, head, expectedCommit)
	}
	tmp, err := os.CreateTemp("", "cuan-task-*.bundle")
	if err != nil {
		return "", noop, fmt.Errorf("create temp bundle: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	cleanup := func() { _ = os.Remove(tmpPath) }
	bundleArgs := []string{"bundle", "create", tmpPath, "refs/heads/" + branch}
	// Prefer an incremental bundle against the remote base branch so large
	// repository histories stay tiny and well below MaxTaskBundleBytes.
	for _, cand := range []string{"refs/remotes/origin/HEAD", "refs/remotes/origin/dev", "refs/remotes/origin/main"} {
		base, baseErr := run("merge-base", "refs/heads/"+branch, cand)
		if baseErr == nil && IsCommitHash(base) && base != expectedCommit {
			bundleArgs = append(bundleArgs, "^"+base)
			break
		}
	}
	if out, err := run(bundleArgs...); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("git bundle create failed: %s (%w)", out, err)
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("stat bundle: %w", err)
	}
	if info.Size() == 0 || info.Size() > MaxTaskBundleBytes {
		cleanup()
		return "", noop, fmt.Errorf("git bundle size %d bytes outside allowed limit (%d bytes)", info.Size(), MaxTaskBundleBytes)
	}
	return tmpPath, cleanup, nil
}

// ImportBranchBundle verifies a git bundle stream, confirms refs/heads/<branch>
// matches expectedCommit, and updates the clean server-side task workspace to it.
func (c *Client) ImportBranchBundle(ctx context.Context, repoDir string, bundle io.Reader, branch, expectedCommit string) error {
	branch = strings.TrimSpace(branch)
	expectedCommit = strings.TrimSpace(expectedCommit)
	if !IsCommitHash(expectedCommit) || branch == "" {
		return errors.New("valid branch name and expected commit SHA are required")
	}
	if bundle == nil {
		return errors.New("git bundle stream is empty")
	}
	tmp, err := os.CreateTemp("", "cuan-import-*.bundle")
	if err != nil {
		return fmt.Errorf("create temp bundle: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	written, err := io.Copy(tmp, io.LimitReader(bundle, MaxTaskBundleBytes+1))
	_ = tmp.Close()
	if err != nil {
		return fmt.Errorf("read git bundle: %w", err)
	}
	if written == 0 {
		return errors.New("git bundle is empty")
	}
	if written > MaxTaskBundleBytes {
		return fmt.Errorf("git bundle exceeds %d byte limit", MaxTaskBundleBytes)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, c.gitBinary, append([]string{"-C", repoDir}, args...)...)
		cmd.Env = repositoryEnvironment("")
		out, err := cmd.Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && len(ee.Stderr) > 0 {
				return strings.TrimSpace(string(ee.Stderr)), err
			}
		}
		return strings.TrimSpace(string(out)), err
	}
	if _, err := run("check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("invalid branch name %q: %w", branch, err)
	}
	status, err := run("status", "--porcelain=v1", "--untracked-files=all")
	if err != nil || HasForeignWorktreeChanges([]byte(status)) {
		return errors.New("server task workspace has pending changes or cannot be inspected")
	}
	if out, err := run("bundle", "verify", tmpPath); err != nil {
		// Incremental bundles reference a base commit from origin; fetch once if
		// the server-side workspace object database hasn't pulled it yet.
		_, _ = run("fetch", "--no-tags", "origin")
		if out2, err2 := run("bundle", "verify", tmpPath); err2 != nil {
			return fmt.Errorf("git bundle verification failed: %s (%w)", out2, err2)
		}
		_ = out
	}
	stagingRef := "refs/cuan-import/" + expectedCommit
	defer func() { _, _ = run("update-ref", "-d", stagingRef) }()
	if out, err := run("fetch", "--no-tags", "--force", tmpPath, "refs/heads/"+branch+":"+stagingRef); err != nil {
		return fmt.Errorf("git bundle fetch failed: %s (%w)", out, err)
	}
	gotCommit, err := run("rev-parse", "--verify", stagingRef+"^{commit}")
	if err != nil || gotCommit != expectedCommit {
		return fmt.Errorf("bundle commit mismatch: expected %s, got %s", expectedCommit, gotCommit)
	}
	if out, err := run("checkout", "-B", branch, expectedCommit); err != nil {
		return fmt.Errorf("checkout imported task commit failed: %s (%w)", out, err)
	}
	return nil
}
