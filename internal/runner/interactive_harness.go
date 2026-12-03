package runner

import (
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

// interactiveHarnessForBrain returns the CLI arguments that let this brain run as
// an interactive task terminal instead of a print-mode one-shot.
//
// A task terminal is only usable when the harness holds a PTY: that is what makes
// the run attachable and lets the owner type into it. CommandCode supports this
// (verified against 1.94.0: with no -p it accepts a prompt argument and stays
// interactive while answering), so it runs in the PTY.
//
// Only BYOK accounts take this path. A BYOK brain carries its own endpoint, key
// and model, so the CLI is fully configured for it. A subscription brain instead
// relies on the runner's model-fallback loop across the account's catalog, which
// the print-mode path drives; changing its invocation would remove that failover
// without replacing it, so it keeps the path it has.
func interactiveHarnessForBrain(brain *agent.ProviderAccount, prompt, workingDir string) (ptyHarness, bool) {
	if brain == nil {
		return ptyHarness{}, false
	}
	if strings.ToLower(strings.TrimSpace(brain.Provider)) != agent.ProviderCommandCode {
		return ptyHarness{}, false
	}
	if !strings.HasPrefix(brain.ID, "byok_") {
		return ptyHarness{}, false
	}
	bin := resolveHarnessBinary("commandcode")
	if bin == "" {
		return ptyHarness{}, false
	}
	args := []string{"--trust", "--yolo"}
	if ws := strings.TrimSpace(workingDir); ws != "" {
		args = append(args, "--add-dir", ws)
	}
	if p := strings.TrimSpace(prompt); p != "" {
		args = append(args, p)
	}
	return ptyHarness{Binary: bin, Args: args}, true
}
