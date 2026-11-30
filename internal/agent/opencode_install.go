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

// OpenCodeInstallScript is the official installer published by OpenCode. It
// installs a real CLI into the user's home directory; Cuan never substitutes a
// stand-in script, because a brain must run the actual agent harness.
const OpenCodeInstallScript = "https://opencode.ai/install"

// openCodeInstallEnv pins the official installer to the Cuan user-space layout
// so the binary is discovered by BinaryManager.DetectHarness without root.
func openCodeInstallEnv(home string) []string {
	env := os.Environ()
	env = append(env,
		"OPENCODE_INSTALL_DIR="+filepath.Join(home, ".opencode", "bin"),
		"XDG_BIN_DIR="+filepath.Join(home, ".local", "bin"),
		"OPENCODE_DISABLE_AUTOUPDATE=true",
	)
	return env
}

// InstallOpenCodeBinary installs the official OpenCode CLI for use as a Cuan
// brain harness. It returns the discovered binary so the caller can report an
// accurate status instead of assuming success.
func InstallOpenCodeBinary(ctx context.Context, timeout time.Duration) (HarnessBinaryStatus, error) {
	home := ConfigHome()
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	installCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if _, err := exec.LookPath("curl"); err != nil {
		return HarnessBinaryStatus{}, fmt.Errorf("OpenCode install needs curl on the server: %w", err)
	}

	// The official installer is a shell script; run it through bash so it does
	// not depend on the server's default shell.
	cmd := exec.CommandContext(installCtx, "bash", "-c",
		fmt.Sprintf("curl -fsSL %s | bash", OpenCodeInstallScript))
	cmd.Dir = home
	cmd.Env = openCodeInstallEnv(home)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return HarnessBinaryStatus{}, fmt.Errorf("OpenCode install failed: %w: %s", err, tailOutput(output, 400))
	}

	status := DefaultBinaryManager().DetectHarness(HarnessOpenCode)
	if !status.Installed {
		return status, fmt.Errorf("OpenCode installer finished but no executable was found in %s", DefaultBinaryManager().BinDir())
	}
	return status, nil
}

func tailOutput(out []byte, limit int) string {
	text := strings.TrimSpace(string(out))
	if len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}
