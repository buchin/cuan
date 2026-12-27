package deploycheckout

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/git"
)

var projectCheckoutLocks sync.Map // map[string]chan struct{}

// LockProjectContext serializes isolated checkout preparation and deploy script
// execution for a given project across all deployment callers (DeployCoordinator
// and the webhook/manual deployment pipeline), both across goroutines in the
// same process and across overlapping server processes via an OS flock. It
// returns an unlock function or ctx.Err() if ctx is canceled while waiting.
func LockProjectContext(ctx context.Context, projectID string) (func(), error) {
	key := strings.TrimSpace(projectID)
	ch := make(chan struct{}, 1)
	actual, _ := projectCheckoutLocks.LoadOrStore(key, ch)
	sem := actual.(chan struct{})
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	releaseSem := func() { <-sem }

	digest := sha256.Sum256([]byte("cuan-deploy-checkout\x00" + key))
	lockPath := filepath.Join(os.TempDir(), fmt.Sprintf("cuan-deploy-lock-%x.lock", digest[:16]))
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		// Fall back cleanly to the in-process semaphore if temp dir is unwritable.
		var once sync.Once
		return func() { once.Do(releaseSem) }, nil
	}
	for {
		flockErr := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if flockErr == nil {
			break
		}
		if !errors.Is(flockErr, syscall.EWOULDBLOCK) && !errors.Is(flockErr, syscall.EAGAIN) {
			_ = lockFile.Close()
			var once sync.Once
			return func() { once.Do(releaseSem) }, nil
		}
		select {
		case <-ctx.Done():
			_ = lockFile.Close()
			releaseSem()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			_ = lockFile.Close()
			releaseSem()
		})
	}, nil
}

// PackageCacheEnv returns persistent npm and Composer download cache env vars
// rooted next to the project's deploy checkouts directory so clean checkouts
// avoid re-downloading unchanged packages while preserving strict lockfile
// installs. Any key already present in existingEnv is left untouched.
func PackageCacheEnv(source string, existingEnv []string) []string {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	hasEnv := func(key string) bool {
		prefix := key + "="
		for _, entry := range existingEnv {
			if strings.HasPrefix(entry, prefix) && strings.TrimPrefix(entry, prefix) != "" {
				return true
			}
		}
		return false
	}
	cacheRoot := filepath.Join(filepath.Dir(source), ".cuan-deploy-cache")
	var out []string
	if !hasEnv("npm_config_cache") {
		npmCache := filepath.Join(cacheRoot, "npm")
		if os.MkdirAll(npmCache, 0700) == nil {
			out = append(out, "npm_config_cache="+npmCache)
		}
	}
	if !hasEnv("COMPOSER_CACHE_DIR") {
		composerCache := filepath.Join(cacheRoot, "composer")
		if os.MkdirAll(composerCache, 0700) == nil {
			out = append(out, "COMPOSER_CACHE_DIR="+composerCache)
		}
	}
	return out
}

// Prepare creates or updates an isolated deployment checkout for commit on branch.
func Prepare(ctx context.Context, source, projectID, branch, commit string, log io.Writer, gitEnv []string, redact func(string) string) (string, string, error) {
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", "", err
	}
	command := func(dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), gitEnv...)
		return cmd
	}
	if err := command(source, "check-ref-format", "--branch", branch).Run(); err != nil {
		return "", "", fmt.Errorf("invalid release branch")
	}
	fetchCmd := command(source, "fetch", "--", "origin", branch)
	var fetchStderr bytes.Buffer
	fetchCmd.Stderr = &fetchStderr
	if err := fetchCmd.Run(); err == nil {
		fmt.Fprintln(log, "Fetched the release branch from origin.")
	} else {
		fmt.Fprintln(log, "Origin fetch did not complete. Checking the requested commit in the local object database.")
		detail := strings.TrimSpace(fetchStderr.String())
		if redact != nil {
			detail = redact(detail)
		}
		if detail != "" {
			fmt.Fprintf(log, "Origin fetch error: %s\n", detail)
		}
		if IsFetchAuthenticationFailure(detail) {
			if HasAskpassEnvironment(gitEnv) {
				fmt.Fprintln(log, "Project repository token was rejected or does not have access to this repository.")
			} else {
				fmt.Fprintln(log, "private repo and no project token: configure a project repository token to authenticate this fetch")
			}
		}
	}
	ref := "refs/remotes/origin/" + branch
	if commit != "" {
		if !git.IsCommitHash(commit) {
			return "", "", fmt.Errorf("invalid release commit")
		}
		ref = commit
	}
	exact, err := command(source, "rev-parse", "--verify", ref+"^{commit}").Output()
	if err != nil {
		return "", "", fmt.Errorf("release source is unavailable")
	}
	head := strings.TrimSpace(string(exact))
	if !git.IsCommitHash(head) {
		return "", "", fmt.Errorf("release source has no valid commit")
	}
	root := filepath.Join(filepath.Dir(source), ".cuan-deploy-checkouts")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", "", err
	}
	digest := sha256.Sum256([]byte(projectID + "\x00" + source))
	destination := filepath.Join(root, fmt.Sprintf("%x", digest[:16]))
	if info, err := os.Lstat(destination); os.IsNotExist(err) {
		staging, err := os.MkdirTemp(root, "checkout-")
		if err != nil {
			return "", "", err
		}
		defer os.RemoveAll(staging)
		if err := command(root, "clone", "--shared", "--no-checkout", "--", source, staging).Run(); err != nil {
			return "", "", fmt.Errorf("could not create isolated release checkout: %w", err)
		}
		if err := os.Rename(staging, destination); err != nil {
			return "", "", err
		}
	} else if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("invalid isolated release checkout")
	}
	gitDir, err := command(destination, "rev-parse", "--absolute-git-dir").Output()
	if err != nil || filepath.Clean(strings.TrimSpace(string(gitDir))) != filepath.Join(destination, ".git") {
		return "", "", fmt.Errorf("release checkout is not an isolated repository")
	}
	if err := command(destination, "fetch", "--no-tags", "--", source, head).Run(); err != nil {
		return "", "", fmt.Errorf("could not transfer release commit to isolated checkout: %w", err)
	}
	if remoteURL, err := command(source, "remote", "get-url", "origin").Output(); err == nil {
		if err := command(destination, "remote", "set-url", "origin", strings.TrimSpace(string(remoteURL))).Run(); err != nil {
			return "", "", fmt.Errorf("could not retain the release repository identity: %w", err)
		}
	}
	if err := command(destination, "checkout", "--force", "-B", branch, head).Run(); err != nil {
		return "", "", fmt.Errorf("could not check out release commit: %w", err)
	}
	if err := command(destination, "clean", "-fd").Run(); err != nil {
		return "", "", fmt.Errorf("could not clean isolated release checkout: %w", err)
	}
	fmt.Fprintf(log, "Prepared %s in isolated release checkout.\n", head)
	return destination, head, nil
}

// HasAskpassEnvironment reports whether env specifies a non-empty GIT_ASKPASS.
func HasAskpassEnvironment(env []string) bool {
	for _, entry := range env {
		if strings.HasPrefix(entry, "GIT_ASKPASS=") && strings.TrimPrefix(entry, "GIT_ASKPASS=") != "" {
			return true
		}
	}
	return false
}

// IsFetchAuthenticationFailure reports whether git fetch output indicates an auth error.
func IsFetchAuthenticationFailure(output string) bool {
	output = strings.ToLower(output)
	for _, indicator := range []string{
		"could not read username",
		"authentication failed",
		"requested url returned error: 401",
		"requested url returned error: 403",
		"http 401",
		"http 403",
	} {
		if strings.Contains(output, indicator) {
			return true
		}
	}
	return false
}
