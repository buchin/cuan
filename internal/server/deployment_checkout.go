package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/buchin/cuan/internal/git"
)

func prepareIsolatedDeploymentCheckout(ctx context.Context, source, projectID, branch, commit string, log io.Writer) (string, string, error) {
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", "", err
	}
	command := func(dir string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		return cmd
	}
	if err := command(source, "check-ref-format", "--branch", branch).Run(); err != nil {
		return "", "", fmt.Errorf("invalid release branch")
	}
	if err := command(source, "fetch", "--", "origin", branch).Run(); err == nil {
		fmt.Fprintln(log, "Fetched the release branch from origin.")
	} else {
		fmt.Fprintln(log, "Origin fetch did not complete. Checking the requested commit in the local object database.")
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
