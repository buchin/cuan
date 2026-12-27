package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/task"
)

// RepositoryVerification is runner evidence, not an agent's completion claim.
// Hashes cover HEAD, refs, local Git config, index/worktree differences and
// nonignored untracked project files. Untracked agent-tool state is excluded
// through the shared git.IsUntrackedAgentToolState definition: the harness
// writes .commandcode/, .agents/ and .gemini/ into the very worktree it is
// auditing, so counting those bytes made an unchanged source read as mutated.
type RepositoryVerification struct {
	Baseline string `json:"baseline"`
	Final    string `json:"final"`
	// Policy is the audit contract that produced these digests, so a later
	// release can prove it is not repeating the capability that just failed.
	Policy string `json:"policy,omitempty"`
}

// The runner advertises the read-only audit contract it actually executes. The
// server authorizes one retry only when this is not the capability that failed,
// so a known-broken audit is never repeated and a fixed one is reachable.
func (r *Runner) scopeAuditEvidence() *task.ScopeAuditRuntime {
	return &task.ScopeAuditRuntime{Policy: task.ScopeAuditPolicy, CheckedAt: time.Now().UTC()}
}

func (s *RunnerService) ScopeAuditRuntime(ctx context.Context, runnerID string) *task.ScopeAuditRuntime {
	info, err := s.store.GetRunner(ctx, runnerID)
	if err != nil || info == nil || info.LastHeartbeatAt.Before(time.Now().Add(-45*time.Second)) || info.LastHeartbeatAt.After(time.Now().Add(5*time.Second)) {
		return nil
	}
	evidence := info.RuntimeEvidence.ScopeAudit
	if !evidence.Fresh(time.Now()) {
		return nil
	}
	copy := *evidence
	return &copy
}

// ObserveRepositoryScope is shared by native and local terminal execution.
// It reads existing Git state; it never prepares or repairs a repository.
func ObserveRepositoryScope(ctx context.Context, root string) (string, error) {
	if err := git.ValidatePrivateBuildOutput(root); err != nil {
		return "", err
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		return directoryScopeFingerprint(ctx, root)
	}
	return repositoryFingerprint(ctx, root)
}

// Projects without Git still need native proof that an audit preserved files.
// WalkDir never follows symlinks; bounds prevent hashing arbitrary large trees.
func directoryScopeFingerprint(ctx context.Context, root string) (string, error) {
	digest := sha256.New()
	count, remaining := 0, int64(16<<20)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > 4096 {
			return fmt.Errorf("directory verification budget exceeded")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		fmt.Fprintf(digest, "%d:%s:%s:", len(relative), relative, info.Mode())
		if entry.IsDir() {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(digest, "%d:%s", len(target), target)
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported directory entry")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(digest, "%d:", info.Size())
		n, copyErr := io.Copy(digest, io.LimitReader(file, remaining+1))
		closeErr := file.Close()
		remaining -= n
		if remaining < 0 {
			return fmt.Errorf("directory verification budget exceeded")
		}
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (v *RepositoryVerification) Unchanged() bool {
	if v == nil || len(v.Baseline) != 64 || v.Baseline != v.Final {
		return false
	}
	_, err := hex.DecodeString(v.Baseline)
	return err == nil
}

type boundedFingerprintOutput struct {
	data     []byte
	overflow bool
}

func (b *boundedFingerprintOutput) Write(p []byte) (int, error) {
	const maxOutput = 8 << 20
	n := len(p)
	remaining := maxOutput - len(b.data)
	if len(p) > remaining {
		b.overflow = true
		p = p[:remaining]
	}
	b.data = append(b.data, p...)
	return n, nil
}
func fingerprintGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", root}, args...)...)
	var out boundedFingerprintOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.overflow {
		return nil, fmt.Errorf("repository state unavailable or exceeds verification budget")
	}
	return out.data, nil
}
func scopedLocalRefs(ctx context.Context, root string) ([]byte, error) {
	gitDir, err1 := fingerprintGit(ctx, root, "rev-parse", "--path-format=absolute", "--git-dir")
	commonDir, err2 := fingerprintGit(ctx, root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	linked := err1 == nil && err2 == nil && strings.TrimSpace(string(gitDir)) != strings.TrimSpace(string(commonDir))
	currentRef := ""
	if linked {
		if out, err := fingerprintGit(ctx, root, "symbolic-ref", "--quiet", "HEAD"); err == nil {
			currentRef = strings.TrimSpace(string(out))
		}
	}
	// Hash only local refs (refs/heads and refs/tags). Background fetches update
	// refs/remotes/* in the shared .git dir, and sibling linked worktrees write
	// their own refs/heads/cuan/task-* branches — neither is a mutation of the
	// audited workspace.
	raw, err := fingerprintGit(ctx, root, "for-each-ref", "--format=%(refname)%00%(objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, err
	}
	if !linked {
		return raw, nil
	}
	var b strings.Builder
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		refName, _, _ := strings.Cut(line, "\x00")
		if strings.HasPrefix(refName, "refs/heads/cuan/task-") && refName != currentRef {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return []byte(b.String()), nil
}

func repositoryFingerprint(parent context.Context, root string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("repository workspace required")
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	digest := sha256.New()
	hasHead := true
	if _, err := fingerprintGit(ctx, root, "rev-parse", "--verify", "HEAD"); err != nil {
		hasHead = false
	}
	var commandList [][]string
	if hasHead {
		commandList = [][]string{
			{"rev-parse", "--verify", "HEAD"},
			{"config", "--local", "--null", "--list"},
			{"diff", "--no-ext-diff", "--no-textconv", "--binary", "HEAD", "--"},
			{"status", "--porcelain=v1", "-z", "--untracked-files=no"},
		}
	} else {
		commandList = [][]string{
			{"config", "--local", "--null", "--list"},
			{"status", "--porcelain=v1", "-z", "--untracked-files=no"},
		}
	}
	refs, err := scopedLocalRefs(ctx, root)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(digest, "%d:", len(refs))
	digest.Write(refs)
	for _, args := range commandList {
		data, err := fingerprintGit(ctx, root, args...)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(digest, "%d:", len(data))
		digest.Write(data)
	}
	untracked, err := fingerprintGit(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	var total int64
	count := 0
	for _, name := range strings.Split(string(untracked), "\x00") {
		if name == "" {
			continue
		}
		// The agent harness writes its own untracked state while the audit runs.
		// It is not project work, so it cannot count as a read-only mutation.
		if git.IsUntrackedAgentToolState(name) {
			continue
		}
		count++
		clean := filepath.Clean(name)
		if count > 4096 || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("untracked verification boundary exceeded (%d: %s)", count, clean)
		}
		path := filepath.Join(root, clean)
		info, err := os.Lstat(path)
		if err != nil {
			return "", fmt.Errorf("untracked state unavailable (%s): %w", clean, err)
		}
		fmt.Fprintf(digest, "%d:%s:%d:", len(name), name, info.Mode())
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return "", fmt.Errorf("symlink state unavailable (%s): %w", clean, err)
			}
			fmt.Fprintf(digest, "%d:%s", len(target), target)
			continue
		}
		total += info.Size()
		if !info.Mode().IsRegular() || info.Size() > 32<<20 || total > 64<<20 {
			return "", fmt.Errorf("untracked verification budget exceeded (%s: size=%d total=%d)", clean, info.Size(), total)
		}
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("untracked file unavailable (%s): %w", clean, err)
		}
		fmt.Fprintf(digest, "%d:", info.Size())
		n, copyErr := io.Copy(digest, io.LimitReader(f, info.Size()+1))
		f.Close()
		if copyErr != nil || n != info.Size() || ctx.Err() != nil {
			return "", fmt.Errorf("untracked file changed during verification (%s)", clean)
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
// projectVerificationRequest carries all context needed to verify a repository
// checkpoint or live read-only inspection without dropping base refs or scope
// boundaries across intermediate helper calls.
type projectVerificationRequest struct {
	Root       string
	BaseCommit string
	Targets    string
	Policy     executionpolicy.PublicationPolicy
	Baseline   string
}

func (req projectVerificationRequest) verify(ctx context.Context) (verificationResult, *RepositoryVerification) {
	if err := git.ValidatePrivateBuildOutput(req.Root); err != nil {
		return verificationResult{Error: "Repository build output is shared or unavailable; existing files were preserved."}, nil
	}
	if !req.Policy.ReadOnlyRepository {
		var result verificationResult
		if strings.TrimSpace(req.Targets) != "" {
			result = runRegisteredProjectVerification(ctx, req.Root, req.Targets, req.BaseCommit)
		} else {
			result = runProjectVerification(ctx, req.Root, req.BaseCommit)
		}
		if result.Passed && git.ValidatePrivateBuildOutput(req.Root) != nil {
			return verificationResult{Error: "Project verification left a shared build output; existing files were preserved."}, nil
		}
		return result, nil
	}
	final, err := ObserveRepositoryScope(ctx, req.Root)
	evidence := &RepositoryVerification{Baseline: req.Baseline, Final: final, Policy: task.ScopeAuditPolicy}
	if err != nil || !evidence.Unchanged() {
		if err != nil {
			return verificationResult{Error: fmt.Sprintf("Read-only scope verification failed (%v): repository state changed or could not be verified. Preserve existing work; do not repair unrelated tests or publish changes.", err)}, evidence
		}
		return verificationResult{Error: "Read-only scope verification failed: repository state changed or could not be verified. Preserve existing work; do not repair unrelated tests or publish changes."}, evidence
	}
	return verificationResult{Passed: true, Summary: "Read-only repository scope verified against the runner baseline: HEAD, tracked/index changes and nonignored untracked files unchanged. Project implementation tests are outside this audit; task report evidence still requires acceptance."}, evidence
}

func verifyTaskRepository(ctx context.Context, root, branch string, policy executionpolicy.PublicationPolicy, baseline string, configuredTargets ...string) (verificationResult, *RepositoryVerification) {
	targets := ""
	if len(configuredTargets) > 0 {
		targets = configuredTargets[0]
	}
	return (projectVerificationRequest{
		Root:       root,
		BaseCommit: branch,
		Targets:    targets,
		Policy:     policy,
		Baseline:   baseline,
	}).verify(ctx)
}

// prepareVerificationSnapshot snapshots the exact source commit, preferring
// the task workspace that produced it. A commit minted outside that workspace
// (a server-applied commit on the project branch) may only exist in the
// project repository, so when the workspace lacks the object the runner
// imports it locally from the project repository — object data only, no
// network, no credentials, no refs or worktree changes — and retries once. A
// missing workspace snapshots straight from the project repository.
func prepareVerificationSnapshot(ctx context.Context, client *git.Client, sourceDir, baseRepoDir, targetDir, commit string) (string, error) {
	if sourceDir != "" && git.HasGitDir(sourceDir) {
		path, err := client.PrepareVerificationSnapshot(ctx, sourceDir, targetDir, commit, commit)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, git.ErrVerificationCommitUnavailable) {
			return "", err
		}
		if baseRepoDir == "" || baseRepoDir == sourceDir || !git.HasGitDir(baseRepoDir) {
			return "", err
		}
		if fetchErr := client.FetchLocalCommit(ctx, sourceDir, baseRepoDir, commit); fetchErr == nil {
			return client.PrepareVerificationSnapshot(ctx, sourceDir, targetDir, commit, commit)
		}
		return client.PrepareVerificationSnapshot(ctx, baseRepoDir, targetDir, commit, commit)
	}
	if baseRepoDir != "" && git.HasGitDir(baseRepoDir) {
		return client.PrepareVerificationSnapshot(ctx, baseRepoDir, targetDir, commit, commit)
	}
	return client.PrepareVerificationSnapshot(ctx, sourceDir, targetDir, commit, commit)
}

// Supplemental verification never prepares, checks out or repairs a workspace.
func verifySourceRepository(parent context.Context, root, commit string) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	if err := git.ValidatePrivateBuildOutput(root); err != nil {
		return err
	}
	head, err := fingerprintGit(ctx, root, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(string(head)) != commit {
		return fmt.Errorf("verification source commit differs from the approved implementation")
	}
	status, err := fingerprintGit(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil || git.HasForeignWorktreeChanges(status) {
		return fmt.Errorf("verification requires the unchanged clean implementation workspace; saved work was preserved")
	}
	return nil
}
func verificationDeadline(existing, started time.Time, enabled bool) time.Time {
	if enabled && started.Add(verificationBudget()).Before(existing) {
		return started.Add(verificationBudget())
	}
	return existing
}

// verificationBudget caps a read-only verification attempt. It was a flat 25
// minutes, and every observed failure stopped at 24.5 minutes: successful
// verifications averaged 8 minutes but reached 24.1, so the ceiling was below
// what a real project check plus a browser fixture needs on a shared host.
// CUAN_VERIFICATION_TIMEOUT raises it deliberately.
func verificationBudget() time.Duration {
	if value := strings.TrimSpace(os.Getenv("CUAN_VERIFICATION_TIMEOUT")); value != "" {
		if parsed, err := time.ParseDuration(value); err == nil && parsed > 0 {
			return parsed
		}
	}
	return task.DefaultVerificationTimeout
}
