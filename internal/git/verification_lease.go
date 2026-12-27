package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/taskprocess"
)

// ErrLeaseBusy is returned when the verification lease is already held by another process.
var ErrLeaseBusy = errors.New("verification lease is currently held by another process")

// openVerificationLeaseFile validates root and opens its persistent lease lock
// inside `.git` (for standalone clones) or the linked worktree's `gitdir`.
func openVerificationLeaseFile(root string) (*os.File, bool, error) {
	if !filepath.IsAbs(root) {
		return nil, false, errors.New("verification lease requires a private snapshot")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("verification lease requires a private snapshot")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false, errors.New("verification lease requires a private snapshot")
	}
	realParent, err := filepath.EvalSymlinks(filepath.Dir(root))
	if err != nil || real != filepath.Join(realParent, filepath.Base(root)) {
		return nil, false, errors.New("verification lease requires a private snapshot")
	}
	metadata := filepath.Join(root, ".git")
	info, err = os.Lstat(metadata)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("verification lease requires private repository metadata")
	}
	isStandaloneGitDir := info.IsDir()
	if !isStandaloneGitDir {
		if !info.Mode().IsRegular() || info.Size() > 4096 {
			return nil, false, errors.New("verification lease requires private repository metadata")
		}
		raw, readErr := os.ReadFile(metadata)
		if readErr != nil {
			return nil, false, errors.New("verification lease requires private repository metadata")
		}
		line := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(line, "gitdir:") {
			return nil, false, errors.New("verification lease requires private repository metadata")
		}
		gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if gitDir == "" || strings.ContainsAny(gitDir, "\r\n\x00") {
			return nil, false, errors.New("verification lease requires private repository metadata")
		}
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(root, gitDir)
		}
		gitDir = filepath.Clean(gitDir)
		gitInfo, gitErr := os.Lstat(gitDir)
		if gitErr != nil || !gitInfo.IsDir() || gitInfo.Mode()&os.ModeSymlink != 0 {
			return nil, false, errors.New("verification lease requires private repository metadata")
		}
		resolvedGitDir, evalErr := filepath.EvalSymlinks(gitDir)
		if evalErr != nil || resolvedGitDir != gitDir {
			return nil, false, errors.New("verification lease requires private repository metadata")
		}
		metadata = gitDir
	}
	file, err := taskprocess.OpenLock(filepath.Join(metadata, "cuan-verification.lock"))
	if err != nil {
		return nil, false, err
	}
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, false, errors.New("verification lease is not a regular file")
	}
	return file, isStandaloneGitDir, nil
}

// TryAcquireVerificationLease attempts to acquire the lease non-blockingly.
// If the lock is held, it returns ErrLeaseBusy immediately.
func TryAcquireVerificationLease(ctx context.Context, root string) (*os.File, error) {
	file, isStandaloneGitDir, err := openVerificationLeaseFile(root)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		file.Close()
		return nil, err
	}
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		if isStandaloneGitDir {
			if err := NewClient().restoreColdVerificationSnapshot(ctx, root); err != nil {
				file.Close()
				return nil, err
			}
		}
		return file, nil
	}
	file.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return nil, ErrLeaseBusy
	}
	return nil, err
}

// AcquireVerificationLease coordinates runners with generated-dependency
// maintenance. The inode stays in .git, outside source fingerprints, and must
// never be unlinked: waiting processes must all lock the same inode.
func AcquireVerificationLease(ctx context.Context, root string) (*os.File, error) {
	file, isStandaloneGitDir, err := openVerificationLeaseFile(root)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return nil, err
		}
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if isStandaloneGitDir {
				if err := NewClient().restoreColdVerificationSnapshot(ctx, root); err != nil {
					file.Close()
					return nil, err
				}
			}
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			file.Close()
			return nil, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
