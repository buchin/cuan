package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/taskprocess"
)

type managedPHPClaimKey struct{}

func preparePHPVerificationRuntime(ctx context.Context, workspaces, owner, version string) (string, error) {
	if version != "8.4" {
		return "", fmt.Errorf("managed verification supports PHP 8.4")
	}
	if workspaces == "" || owner == "" {
		return "", fmt.Errorf("private PHP runtime cache is unavailable")
	}
	cache, err := managedOwnerCacheDirectory(filepath.Join(filepath.Dir(filepath.Clean(workspaces)), "php-verification-runtime"), owner, []string{"."})
	if err != nil {
		return "", fmt.Errorf("prepare private PHP runtime cache: %w", err)
	}
	binary, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate managed PHP runtime installer: %w", err)
	}
	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return "", fmt.Errorf("resolve managed PHP runtime installer: %w", err)
	}
	installer := filepath.Join(filepath.Dir(filepath.Dir(binary)), "runtime-tools", "setup-verification-php-runtime.py")
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		return "", fmt.Errorf("locate python3 for managed PHP runtime installer: %w", err)
	}
	setupCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(setupCtx, pythonBin, installer, cache)
	cmd.Dir = cache
	cmd.Env = []string{"HOME=" + cache, "PATH=/usr/local/bin:/usr/bin:/bin"}
	cmd.SysProcAttr = taskprocess.SysProcAttr()
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	var output verifierOutputTail
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("prepare managed PHP 8.4: %w: %s", err, nativeReleaseDiagnostic(output.String(), nil))
	}
	executable := filepath.Join(cache, "alpine-3.25-php84-v1", "bin", "php")
	if strings.TrimSpace(output.String()) != executable {
		return "", fmt.Errorf("PHP 8.4 installer did not verify the managed executable")
	}
	return filepath.Dir(executable), nil
}

func managedPHPPath(bin, path string) string {
	if bin == "" {
		return path
	}
	if path == "" {
		return bin
	}
	if path == bin || strings.HasPrefix(path, bin+string(os.PathListSeparator)) {
		return path
	}
	return bin + string(os.PathListSeparator) + path
}
