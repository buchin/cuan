package runner

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/buchin/cuan/internal/git"
)

// Fetch only the source of this running verification attempt. Worktrees and
// bundle files from a failed download are private and removed before retry.
func (r *Runner) downloadVerificationSource(ctx context.Context, claim ClaimTaskResponse, target string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	query := url.Values{"task_id": {claim.Task.ID}, "runner_id": {r.cfg.RunnerID}}
	if _, err := os.Lstat(target); err == nil {
		return r.verifyTransferredSnapshot(ctx, target, claim.Verification.SourceCommit)
	}
	endpoint := "/api/v1/runner/attempts/" + url.PathEscape(claim.Attempt.ID) + "/verification-source?" + query.Encode()
	response, err := r.doRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("download verification source: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength == 0 || response.ContentLength > git.VerificationBundleLimit {
		return "", fmt.Errorf("verification source transfer unavailable (HTTP %d)", response.StatusCode)
	}
	scratch, err := os.MkdirTemp("", "cuan-verification-source-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	bundle := filepath.Join(scratch, "source.bundle")
	file, err := os.OpenFile(bundle, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(file, io.LimitReader(response.Body, git.VerificationBundleLimit+1))
	closeErr := file.Close()
	if err != nil || closeErr != nil || n == 0 || n > git.VerificationBundleLimit || (response.ContentLength >= 0 && n != response.ContentLength) {
		return "", fmt.Errorf("verification source transfer was incomplete")
	}
	repository := filepath.Join(scratch, "repository")
	commit := claim.Verification.SourceCommit
	if err := r.gitClient.ImportVerificationBundle(ctx, bundle, repository, commit); err != nil {
		return "", fmt.Errorf("import verification source: %w", err)
	}
	snapshot, err := r.gitClient.PrepareVerificationSnapshot(ctx, repository, target, commit, commit)
	if err != nil {
		if _, statErr := os.Lstat(target); statErr == nil {
			return r.verifyTransferredSnapshot(ctx, target, commit)
		}
	}
	return snapshot, err
}

func (r *Runner) verifyTransferredSnapshot(ctx context.Context, target, commit string) (string, error) {
	lease, err := git.AcquireVerificationLease(ctx, target)
	if err != nil {
		return "", err
	}
	defer lease.Close()
	if err := r.gitClient.VerifySnapshotCommit(ctx, target, commit, commit); err != nil {
		return "", err
	}
	return target, nil
}
