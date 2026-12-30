package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var verificationSnapshotGate = make(chan struct{}, 1)
var literalVerificationPath = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
var snapshotObjectID = regexp.MustCompile(`^[a-f0-9]{40}$`)
var ErrVerificationCommitUnavailable = errors.New("verification source or target commit is unavailable in the project cache")

// ErrVerificationTargetLacksSource means the exact source commit is not an
// ancestor of the target commit, so no snapshot can represent both. It is a
// property of the requested pair, not a transient repository failure: retrying
// the same pair can never succeed. Callers must send the owner an honest
// diagnosis instead of treating it as infrastructure preparation to retry.
var ErrVerificationTargetLacksSource = errors.New("verification target does not contain the task source commit")

type verificationSnapshotBinding struct {
	Source       string `json:"source"`
	SourceCommit string `json:"source_commit"`
	TargetCommit string `json:"target_commit"`
}

type snapshotOutput struct {
	data     []byte
	overflow bool
}

func (o *snapshotOutput) Write(data []byte) (int, error) {
	n := len(data)
	remaining := 64*1024 - len(o.data)
	if len(data) > remaining {
		o.overflow = true
		data = data[:remaining]
	}
	o.data = append(o.data, data...)
	return n, nil
}

func verificationGitEnvironment() []string {
	var environment []string
	for _, key := range []string{"PATH", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "TMP", "TEMP", "LD_LIBRARY_PATH", "SystemRoot"} {
		if value, ok := os.LookupEnv(key); ok {
			environment = append(environment, key+"="+value)
		}
	}
	return append(environment, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=/dev/null")
}

func (c *Client) snapshotGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	command := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
	if root != "" {
		command = append(command, "-C", root)
	}
	cmd := exec.CommandContext(ctx, c.gitBinary, append(command, args...)...)
	cmd.Env = verificationGitEnvironment()
	var output snapshotOutput
	cmd.Stdout = &output
	err := cmd.Run()
	if output.overflow {
		return nil, errors.New("verification snapshot output exceeded its inspection budget")
	}
	return output.data, err
}

// Resolve the nearest existing parent before creating anything. A missing
// destination below a symlink must not create directories inside the source.
func snapshotDestination(source, destination string) (string, error) {
	parent, suffix := filepath.Dir(destination), ""
	for {
		if _, err := os.Lstat(parent); os.IsNotExist(err) {
			suffix = filepath.Join(filepath.Base(parent), suffix)
			next := filepath.Dir(parent)
			if next == parent {
				return "", errors.New("verification snapshot parent is unavailable")
			}
			parent = next
			continue
		} else if err != nil {
			return "", err
		}
		real, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return "", err
		}
		result := filepath.Join(real, suffix, filepath.Base(destination))
		if result == source || strings.HasPrefix(result, source+string(filepath.Separator)) {
			return "", errors.New("verification snapshot must be separate from its source")
		}
		return result, nil
	}
}

// PrepareVerificationSnapshot creates a separate detached local clone. It never
// checks out, resets, cleans, commits or changes refs/files in the source repo.
// The caller selects a separate owned audit directory. Existing snapshots are
// validated, with recognized cold materialization restored under their lease;
// unknown changes are never repaired or replaced. Initial creation needs local
// source commits; a retained snapshot can outlive its disposable source cache.
// Credentialed fetching belongs to the project's normal repository connection.
func (c *Client) PrepareVerificationSnapshot(ctx context.Context, source, destination, sourceCommit, targetCommit string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !snapshotObjectID.MatchString(sourceCommit) || !snapshotObjectID.MatchString(targetCommit) || source == "" || destination == "" {
		return "", errors.New("verification snapshot requires exact source and target commits")
	}
	requestedSource := source
	source, err := filepath.EvalSymlinks(source)
	sourceMissing := os.IsNotExist(err)
	if err != nil && !sourceMissing {
		return "", errors.New("verification source repository is unavailable")
	}
	if sourceMissing {
		source = requestedSource
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return "", err
	}
	destination, err = filepath.Abs(destination)
	if err != nil || destination == source || strings.HasPrefix(destination, source+string(filepath.Separator)) {
		return "", errors.New("verification snapshot must be separate from its source")
	}
	realDestination, err := snapshotDestination(source, destination)
	if err != nil {
		return "", err
	}
	select {
	case verificationSnapshotGate <- struct{}{}:
		defer func() { <-verificationSnapshotGate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	binding := verificationSnapshotBinding{Source: source, SourceCommit: sourceCommit, TargetCommit: targetCommit}
	if info, err := os.Lstat(destination); err == nil {
		if !info.IsDir() {
			return "", errors.New("saved verification snapshot is not an owned directory")
		}
		lease, err := AcquireVerificationLease(ctx, destination)
		if err != nil {
			return "", err
		}
		defer lease.Close()
		if err := c.validateVerificationSnapshot(ctx, destination, binding); err != nil {
			return "", err
		}
		return destination, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	// A saved snapshot owns its objects and can outlive the disposable source.
	// Only initial creation needs the source cache and its ancestry checks.
	if sourceMissing {
		return "", errors.New("verification source repository is unavailable")
	}
	for _, commit := range []string{sourceCommit, targetCommit} {
		if _, err := c.snapshotGit(ctx, source, "cat-file", "-e", commit+"^{commit}"); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", ErrVerificationCommitUnavailable
		}
	}
	_, ancestryErr := c.snapshotGit(ctx, source, "merge-base", "--is-ancestor", sourceCommit, targetCommit)
	if ancestryErr != nil {
		var exit *exec.ExitError
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// Exit 1 is git's "not an ancestor" answer: no snapshot can ever hold
		// this pair. Any other failure is a repository problem that a retry may
		// still resolve, so it must not be reported as permanent.
		if errors.As(ancestryErr, &exit) && exit.ExitCode() == 1 {
			return "", ErrVerificationTargetLacksSource
		}
		return "", errors.New("verification snapshot ancestry could not be verified: " + ancestryErr.Error())
	}
	parent := filepath.Dir(destination)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	if filepath.Join(realParent, filepath.Base(destination)) != realDestination {
		return "", errors.New("verification snapshot parent changed; existing files were preserved")
	}
	temporary, err := os.MkdirTemp(parent, ".verification-preparing-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temporary)
	distanceRaw, err := c.snapshotGit(ctx, source, "rev-list", "--count", sourceCommit+".."+targetCommit)
	if err != nil {
		return "", errors.New("verification history could not be bounded")
	}
	distance, err := strconv.Atoi(strings.TrimSpace(string(distanceRaw)))
	if err != nil || distance < 0 || distance > int(^uint(0)>>1)-2 {
		return "", errors.New("verification history could not be bounded")
	}
	if _, err := c.snapshotGit(ctx, "", "init", "--quiet", temporary); err != nil {
		return "", errors.New("verification snapshot could not be created")
	}
	// Keep the source's immediate parent as the comparison baseline as well.
	// A depth-one exact-source snapshot cannot independently inspect its diff.
	// Unrelated branches, dangling objects and build artifacts remain excluded.
	for _, args := range [][]string{{"config", "core.hooksPath", "/dev/null"}, {"fetch", "--no-tags", "--no-write-fetch-head", "--no-auto-maintenance", "--recurse-submodules=no", "--depth=" + strconv.Itoa(distance+2), "--", source, targetCommit}, {"checkout", "--detach", targetCommit}} {
		if _, err := c.snapshotGit(ctx, temporary, args...); err != nil {
			return "", errors.New("verification snapshot could not be prepared")
		}
	}
	raw, _ := json.Marshal(binding)
	receipt, err := os.OpenFile(filepath.Join(temporary, ".git", "cuan-verification.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err = receipt.Write(raw); err == nil {
		err = receipt.Sync()
	}
	closeErr := receipt.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := c.validateVerificationSnapshot(ctx, temporary, binding); err != nil {
		return "", err
	}
	return c.publishVerificationSnapshot(ctx, temporary, destination, binding)
}

func (c *Client) publishVerificationSnapshot(ctx context.Context, temporary, destination string, binding verificationSnapshotBinding) (string, error) {
	if err := os.Rename(temporary, destination); err != nil {
		// API and chat workers have independent process-local gates. Another
		// process may have published the identical snapshot while we prepared
		// ours. Reuse only a fully verified winner; never replace existing work.
		if info, statErr := os.Lstat(destination); statErr == nil && info.IsDir() && c.validateVerificationSnapshot(ctx, destination, binding) == nil {
			return destination, nil
		}
		return "", errors.New("verification snapshot could not be published; existing files were preserved")
	}
	return destination, nil
}

func equalSourcePaths(a, b string) bool {
	if a == b {
		return true
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	if strings.TrimPrefix(filepath.Clean(a), "/private") == strings.TrimPrefix(filepath.Clean(b), "/private") {
		return true
	}
	realA, errA := filepath.EvalSymlinks(a)
	realB, errB := filepath.EvalSymlinks(b)
	if errA == nil && errB == nil && realA == realB {
		return true
	}
	return false
}

func (c *Client) validateVerificationSnapshot(ctx context.Context, root string, expected verificationSnapshotBinding) error {
	bad := errors.New("saved verification snapshot changed or could not be verified; existing files were preserved")
	info, err := os.Lstat(filepath.Join(root, ".git"))
	if err != nil || !info.IsDir() {
		return bad
	}
	if _, err := os.Lstat(filepath.Join(root, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		return bad
	}
	path := filepath.Join(root, ".git", "cuan-verification.json")
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return bad
	}
	raw, err := os.ReadFile(path)
	var binding verificationSnapshotBinding
	if err != nil || json.Unmarshal(raw, &binding) != nil {
		return bad
	}
	if !equalSourcePaths(binding.Source, expected.Source) || binding.SourceCommit != expected.SourceCommit || binding.TargetCommit != expected.TargetCommit {
		return bad
	}
	if c.VerifySnapshotCommit(ctx, root, expected.SourceCommit, expected.TargetCommit) != nil {
		return bad
	}
	return nil
}

// VerifySnapshotCommit checks actual code/ancestry without repairing the clone.
func (c *Client) VerifySnapshotCommit(ctx context.Context, root, sourceCommit, targetCommit string) error {
	// Linked git worktrees store `.git` as a regular gitdir file rather than a
	// directory, so probing `.git/<marker>` returns ENOTDIR instead of ENOENT.
	if gitInfo, gitErr := os.Lstat(filepath.Join(root, ".git")); gitErr == nil && gitInfo.IsDir() {
		if _, err := os.Lstat(filepath.Join(root, ".git", verificationColdMarker)); !os.IsNotExist(err) {
			return errors.New("verification snapshot is cold; acquire its lease to restore the exact source before inspection")
		}
	} else if gitErr == nil && !gitInfo.Mode().IsRegular() {
		return errors.New("verification snapshot git metadata is invalid")
	}
	if sparse, err := c.snapshotGit(ctx, root, "config", "--bool", "--get", "core.sparseCheckout"); err == nil && strings.TrimSpace(string(sparse)) == "true" {
		return errors.New("verification snapshot is not fully materialized; native inspection cannot use a sparse source tree")
	}
	return c.verifySnapshotCommitState(ctx, root, sourceCommit, targetCommit)
}

func (c *Client) verifySnapshotCommitState(ctx context.Context, root, sourceCommit, targetCommit string) error {
	bad := errors.New("verification snapshot commit, ancestry or clean state was not verified")
	if !snapshotObjectID.MatchString(sourceCommit) || !snapshotObjectID.MatchString(targetCommit) {
		return fmt.Errorf("%w: invalid object id", bad)
	}
	head, err := c.snapshotGit(ctx, root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Errorf("%w: rev-parse HEAD failed: %v", bad, err)
	}
	if got := strings.TrimSpace(string(head)); got != targetCommit {
		return fmt.Errorf("%w: head mismatch (got %.8s, want %.8s)", bad, got, targetCommit)
	}
	if _, err := c.snapshotGit(ctx, root, "merge-base", "--is-ancestor", sourceCommit, targetCommit); err != nil {
		return fmt.Errorf("%w: ancestry check failed", bad)
	}
	status, err := c.snapshotGit(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return fmt.Errorf("%w: status check failed: %v", bad, err)
	}
	if err := ValidatePrivateBuildOutput(root); err != nil {
		return fmt.Errorf("%w: build output check failed: %v", bad, err)
	}
	if snapshotHasForeignChanges(status) {
		return fmt.Errorf("%w: foreign worktree changes", bad)
	}
	return nil
}

// agentToolStateDirs are written by agent tooling (CommandCode, Gemini) inside
// whatever working directory it runs in. They are never part of the verified
// source, and a snapshot pinned at a commit whose .gitignore predates these
// entries would otherwise read as "changed" forever — which permanently fails
// every read-only audit that uses that snapshot (production: a review task
// retried 6 times in 0.3s each because .commandcode/taste/taste.md appeared in
// an older-commit snapshot).
var agentToolStateDirs = []string{".commandcode/", ".agents/", ".gemini/", ".opencode/", ".wrangler/"}

// IsUntrackedAgentToolState reports whether a worktree path is state written by
// agent tooling rather than project source. Callers must only apply this to
// untracked paths: a tracked .commandcode/ file is real source at that commit.
func IsUntrackedAgentToolState(path string) bool {
	clean := strings.TrimPrefix(strings.TrimPrefix(path, "./"), "/")
	for _, dir := range agentToolStateDirs {
		if strings.HasPrefix(clean, dir) {
			return true
		}
	}
	return false
}

// HasForeignWorktreeChanges reports whether porcelain output contains any change
// outside untracked agent-tool state. Only untracked ("??") entries under the
// agent tool directories are ignored: a tracked .commandcode/skills file is real
// source at that commit, so modifying or deleting it must still fail the check.
//
// This is the one definition of "the worktree still has work to settle".
// Everything that gates on a clean tree (snapshot validation, auto-deploy
// compliance, local source identity, DoD, local merge) must use it: inconsistent
// definitions made a platform-written .agents/ or .gemini/ config look like
// unfinished agent work, which failed otherwise complete attempts.
func HasForeignWorktreeChanges(porcelain []byte) bool {
	if len(strings.TrimSpace(string(porcelain))) == 0 {
		return false
	}
	// Accept both porcelain encodings: -z uses NUL separators, plain porcelain
	// uses newlines. Entries look like "XY <path>".
	for _, entry := range strings.FieldsFunc(string(porcelain), func(r rune) bool {
		return r == 0 || r == '\n' || r == '\r'
	}) {
		if len(entry) < 3 {
			return true
		}
		status, path := entry[:2], strings.TrimPrefix(entry[3:], "./")
		if status != "??" {
			return true
		}
		if !IsUntrackedAgentToolState(path) {
			return true
		}
	}
	return false
}

// WorktreeHasForeignChanges inspects a working tree with the shared definition of
// real uncommitted work. Agent tool state is never attributable to the source.
func (c *Client) WorktreeHasForeignChanges(ctx context.Context, dir string) (bool, error) {
	if strings.TrimSpace(dir) == "" {
		return false, errors.New("worktree path is unavailable")
	}
	out, err := exec.CommandContext(ctx, c.gitBinary, "-C", dir, "status", "--porcelain", "--untracked-files=normal").Output()
	if err != nil {
		return false, err
	}
	return HasForeignWorktreeChanges(out), nil
}

func snapshotHasForeignChanges(porcelain []byte) bool {
	return HasForeignWorktreeChanges(porcelain)
}

// VerificationPathsChanged checks literal paths and Go assertion package repairs against two immutable
// commits in a clean snapshot. A deployment alone is not a reason to retry work.
func (c *Client) VerificationPathsChanged(parent context.Context, root, source, target string, paths []string) (bool, error) {
	if len(paths) == 0 || len(paths) > 16 {
		return false, errors.New("review paths unavailable")
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if err := c.VerifySnapshotCommit(ctx, root, source, target); err != nil {
		return false, err
	}
	return c.CommittedPathsChanged(ctx, root, source, target, paths)
}

// CommitContained reads real commit ancestry, ignoring replace refs and grafts.
// It never requires or changes the working tree, index, HEAD or refs.
func (c *Client) CommitContained(parent context.Context, root, source, target string) (bool, error) {
	if !snapshotObjectID.MatchString(source) || !snapshotObjectID.MatchString(target) {
		return false, errors.New("publication commit identity unavailable")
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", target+"^{commit}"); err != nil {
		return false, ErrVerificationCommitUnavailable
	}
	if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", source+"^{commit}"); err != nil {
		return c.completeTargetContains(ctx, root, source, target)
	}
	_, err := c.snapshotGit(ctx, root, "merge-base", "--is-ancestor", source, target)
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return c.completeTargetContains(ctx, root, source, target)
	}
	return false, errors.New("publication ancestry could not be verified")
}

// CommittedPathsChanged reads immutable objects without requiring or changing
// the project cache's working tree, index, HEAD or refs. It creates no snapshot.
func (c *Client) CommittedPathsChanged(parent context.Context, root, source, target string, paths []string) (bool, error) {
	if !snapshotObjectID.MatchString(source) || !snapshotObjectID.MatchString(target) || len(paths) == 0 || len(paths) > 16 {
		return false, errors.New("review source identity unavailable")
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	for _, sha := range []string{source, target} {
		if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", sha+"^{commit}"); err != nil {
			return false, ErrVerificationCommitUnavailable
		}
	}
	if _, err := c.snapshotGit(ctx, root, "merge-base", "--is-ancestor", source, target); err != nil {
		return false, errors.New("reviewed revision is not an ancestor of the changed result")
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", source, target, "--"}
	for _, name := range paths {
		if name == "" || filepath.IsAbs(name) || filepath.Clean(name) != name || strings.HasPrefix(name, "../") || !literalVerificationPath.MatchString(name) {
			return false, errors.New("invalid literal review path")
		}
		args = append(args, name)
	}
	output, err := c.snapshotGit(ctx, root, args...)
	if err != nil {
		return false, err
	}
	if len(output) > 0 {
		return true, nil
	}
	// A failed Go assertion names its test file, but a valid repair usually
	// changes package implementation instead. Permit one fresh observation for
	// changed sibling Go source, without requiring edits to the assertion or
	// treating documentation, nested packages or other releases as a repair.
	packages := map[string]bool{}
	packageArgs := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", source, target, "--"}
	for _, name := range paths {
		if strings.HasSuffix(name, "_test.go") && filepath.Dir(name) != "." && !packages[filepath.Dir(name)] {
			packages[filepath.Dir(name)] = true
			packageArgs = append(packageArgs, filepath.Dir(name))
		}
	}
	if len(packages) == 0 {
		return false, nil
	}
	output, err = c.snapshotGit(ctx, root, packageArgs...)
	if err != nil {
		return false, err
	}
	for _, name := range strings.Split(string(output), "\x00") {
		if packages[filepath.Dir(name)] && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			return true, nil
		}
	}
	return false, nil
}

// HasGitDir reports whether path is a Git work tree root. A read-only audit may
// only be moved into a snapshot when there is a real repository to snapshot.
func HasGitDir(path string) bool {
	if path == "" {
		return false
	}
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return false
	}
	return true
}

// SnapshotHead resolves the commit a work tree currently has checked out. It is
// used to give a read-only audit its own snapshot of that exact commit.
func (c *Client) SnapshotHead(ctx context.Context, root string) (string, error) {
	raw, err := c.snapshotGit(ctx, root, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// SnapshotRefOrHead resolves the refreshed remote-tracking ref for branch
// (refs/remotes/origin/<branch>) when present, falling back to HEAD.
// Standalone read-only audits use this because RefreshExecutionBase fetches the
// remote-tracking ref without checking it out or resetting the shared tree.
func (c *Client) SnapshotRefOrHead(ctx context.Context, root, branch string) (string, error) {
	branch = strings.TrimSpace(branch)
	if branch != "" && !strings.Contains(branch, "..") && !strings.HasPrefix(branch, "-") {
		if raw, err := c.snapshotGit(ctx, root, "rev-parse", "--verify", "refs/remotes/origin/"+branch+"^{commit}"); err == nil {
			if sha := strings.TrimSpace(string(raw)); sha != "" {
				return sha, nil
			}
		}
	}
	return c.SnapshotHead(ctx, root)
}

func parseNullSeparatedPaths(raw []byte) []string {
	var paths []string
	seen := map[string]bool{}
	for _, entry := range strings.Split(string(raw), "\x00") {
		entry = strings.TrimSpace(entry)
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		paths = append(paths, entry)
	}
	return paths
}

func (c *Client) commitOwnChangedFiles(ctx context.Context, root, commit string) ([]string, error) {
	raw, err := c.snapshotGit(ctx, root, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return nil, err
	}
	parts := strings.Fields(string(raw))
	if len(parts) == 3 {
		// For a 2-parent merge commit (e.g. a task branch reconciling origin/dev),
		// diff-tree -m unions incoming upstream commits into the task's file list.
		// Diff against the merged-in parent (parts[2]) so only changes carried by
		// the branch itself (parts[1]) and merge resolutions are reported.
		out, diffErr := c.snapshotGit(ctx, root, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", parts[2], commit)
		if diffErr != nil {
			return nil, diffErr
		}
		return parseNullSeparatedPaths(out), nil
	}
	args := []string{"diff-tree", "--root", "--no-commit-id", "--no-ext-diff", "--no-textconv", "--no-renames", "-r", "--name-only", "-z"}
	if len(parts) > 3 {
		// Octopus merges produce empty output in diff-tree unless -m is passed.
		args = append(args, "-m")
	}
	args = append(args, commit)
	out, diffErr := c.snapshotGit(ctx, root, args...)
	if diffErr != nil {
		return nil, diffErr
	}
	return parseNullSeparatedPaths(out), nil
}

// ChangedFilesForInspection returns the file paths changed by the inspected
// task commit (sourceCommit) itself inside an exact-commit snapshot without
// mutating git state. Inspecting sourceCommit directly keeps the delta
// accurate across fast-forward releases (sourceCommit == targetCommit) and
// merge releases (targetCommit moved ahead), instead of diffing source..target.
func (c *Client) ChangedFilesForInspection(parent context.Context, root, sourceCommit, targetCommit string) ([]string, error) {
	if root == "" || !HasGitDir(root) || !snapshotObjectID.MatchString(sourceCommit) || !snapshotObjectID.MatchString(targetCommit) {
		return nil, ErrVerificationCommitUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", targetCommit+"^{commit}"); err != nil {
		return nil, ErrVerificationCommitUnavailable
	}
	if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", sourceCommit+"^{commit}"); err != nil {
		return nil, ErrVerificationCommitUnavailable
	}
	if _, err := c.snapshotGit(ctx, root, "merge-base", "--is-ancestor", sourceCommit, targetCommit); err != nil {
		return nil, err
	}
	if targetCommit != sourceCommit {
		if raw, err := c.snapshotGit(ctx, root, "rev-list", "--parents", "-n", "1", targetCommit); err == nil {
			parts := strings.Fields(string(raw))
			// Cuan release merge: target merges sourceCommit (parts[2]) onto the base branch (parts[1]).
			// Diffing base..target gives the exact files delivered by the task even when sourceCommit
			// itself was a merge commit that reconciled upstream UI commits.
			if len(parts) == 3 && parts[2] == sourceCommit {
				if out, diffErr := c.snapshotGit(ctx, root, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", parts[1], targetCommit); diffErr == nil {
					return parseNullSeparatedPaths(out), nil
				}
			}
		}
	}
	return c.commitOwnChangedFiles(ctx, root, sourceCommit)
}

// ChangedFilesForCommit returns files changed by commit relative to baseBranch
// (if commit is not yet contained on baseBranch) or commit's own parent delta.
func (c *Client) ChangedFilesForCommit(parent context.Context, root, baseBranch, commit string) ([]string, error) {
	if root == "" || !HasGitDir(root) || !snapshotObjectID.MatchString(commit) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return nil, ErrVerificationCommitUnavailable
	}
	if baseBranch != "" && !strings.HasPrefix(baseBranch, "-") {
		refs := []string{"refs/remotes/origin/" + baseBranch, "refs/heads/" + baseBranch}
		alreadyOnBase := false
		for _, ref := range refs {
			if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", ref+"^{commit}"); err != nil {
				continue
			}
			if _, err := c.snapshotGit(ctx, root, "merge-base", "--is-ancestor", commit, ref); err == nil {
				alreadyOnBase = true
				break
			}
		}
		if !alreadyOnBase {
			for _, ref := range refs {
				if _, err := c.snapshotGit(ctx, root, "cat-file", "-e", ref+"^{commit}"); err != nil {
					continue
				}
				if mb, err := c.snapshotGit(ctx, root, "merge-base", ref, commit); err == nil {
					base := strings.TrimSpace(string(mb))
					if snapshotObjectID.MatchString(base) && base != commit {
						out, diffErr := c.snapshotGit(ctx, root, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", base, commit)
						if diffErr == nil {
							return parseNullSeparatedPaths(out), nil
						}
					}
				}
			}
		}
	}
	return c.commitOwnChangedFiles(ctx, root, commit)
}
