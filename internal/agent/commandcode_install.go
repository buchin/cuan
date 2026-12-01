package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// InstallCommandCodeBinary installs the official CommandCode CLI from npm into
// the Cuan user-space bin directory. CommandCode ships as a Node package
// (`command-code`, node >= 22), so the host needs npm; the binary `commandcode`
// is linked into <home>/.local/bin where BinaryManager detects it. Nothing is
// installed system-wide and no stand-in is written: a brain must run the real
// CLI. This is what lets a server provision the CommandCode brain without an
// operator running the vendor installer by hand.
func InstallCommandCodeBinary(ctx context.Context, timeout time.Duration) (HarnessBinaryStatus, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	// A release/HTTP request is short-lived; the install is not. Detach from the
	// caller's deadline so a client disconnect cannot leave a half-written
	// node_modules tree behind.
	installCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_ = ctx

	npm, err := exec.LookPath("npm")
	if err != nil {
		return HarnessBinaryStatus{}, fmt.Errorf("the CommandCode CLI is an npm package and the host has no npm on PATH: %w", err)
	}

	home := ConfigHome()
	prefix := filepath.Join(home, ".local")
	binDir := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return HarnessBinaryStatus{}, err
	}

	cmd := exec.CommandContext(installCtx, npm, "install", "-g",
		"--prefix", prefix, "--no-audit", "--no-fund", "--loglevel=error",
		"command-code@latest")
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"npm_config_update_notifier=false",
		"npm_config_fund=false",
		"npm_config_audit=false",
	)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		trimmed := strings.TrimSpace(string(out))
		if len(trimmed) > 2000 {
			trimmed = trimmed[len(trimmed)-2000:]
		}
		return HarnessBinaryStatus{}, fmt.Errorf("npm install command-code failed: %w: %s", runErr, trimmed)
	}

	bin := filepath.Join(binDir, "commandcode")
	if fi, statErr := os.Stat(bin); statErr != nil || fi.IsDir() {
		return HarnessBinaryStatus{}, fmt.Errorf("npm finished but %s was not created", bin)
	}

	return HarnessBinaryStatus{
		Name:          HarnessCommandCode,
		Installed:     true,
		Path:          bin,
		Source:        "user_local_bin",
		Version:       probeHarnessVersion(bin),
		LastCheckedAt: time.Now().UTC(),
	}, nil
}
