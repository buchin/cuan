package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
)

const VerificationBundleLimit = 256 << 20

type verificationBundleWriter struct {
	target    io.Writer
	remaining int64
}

func (w *verificationBundleWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, errors.New("verification bundle exceeds the transfer limit")
	}
	n, err := w.target.Write(data)
	w.remaining -= int64(n)
	return n, err
}

// WriteVerificationBundle exports only the validated detached HEAD and the Git
// objects reachable from it. The lease protects cold snapshot materialization.
func (c *Client) WriteVerificationBundle(ctx context.Context, snapshot, commit string, target io.Writer) error {
	lease, err := AcquireVerificationLease(ctx, snapshot)
	if err != nil {
		return err
	}
	defer lease.Close()
	if err := c.VerifySnapshotCommit(ctx, snapshot, commit, commit); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, c.gitBinary, "-C", snapshot, "-c", "pack.threads=1", "bundle", "create", "-", "HEAD")
	cmd.Env = verificationGitEnvironment()
	cmd.Stdout = &verificationBundleWriter{target: target, remaining: VerificationBundleLimit}
	return cmd.Run()
}

// ImportVerificationBundle checks the one allowed tip before importing it into
// a private local repository. Snapshot preparation applies the usual checkout
// and isolated build-output checks afterwards.
func (c *Client) ImportVerificationBundle(ctx context.Context, bundle, destination, commit string) error {
	if !snapshotObjectID.MatchString(commit) {
		return errors.New("verification bundle requires an exact commit")
	}
	heads, err := c.snapshotGit(ctx, "", "bundle", "list-heads", bundle)
	if err != nil || !bytes.Equal(bytes.TrimSpace(heads), []byte(commit+" HEAD")) {
		return errors.New("verification bundle does not match the approved commit")
	}
	_, err = c.snapshotGit(ctx, "", "-c", "init.templateDir=/dev/null", "clone", "--quiet", "--no-checkout", "--", bundle, destination)
	return err
}
