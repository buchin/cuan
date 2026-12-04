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
// (verified against 1.94.0 inside a PTY, subscription and BYOK alike: it accepts a
// prompt argument, answers, and keeps reading stdin), so it runs this way.
//
// The lease already chose the model this account may run (it passes over models
// under quota cooldown), so pinning it here is not a guess — and a quota hit still
// returns QUOTA_LIMITED, which the caller uses to fail over to the next route.
//
// The turn budget is explicit for the same reason as print mode: the CLI's own
// default is small, so a long task stops mid-work once it runs out of turns
// instead of finishing.
func interactiveHarnessForBrain(brain *agent.ProviderAccount, prompt, workingDir string) (ptyHarness, bool) {
	if brain == nil {
		return ptyHarness{}, false
	}
	if strings.ToLower(strings.TrimSpace(brain.Provider)) != agent.ProviderCommandCode {
		return ptyHarness{}, false
	}
	bin := resolveHarnessBinary("commandcode")
	if bin == "" {
		return ptyHarness{}, false
	}
	args := []string{"--trust", "--yolo", "--max-turns", "1000"}
	if model := strings.TrimSpace(brain.ExecutionModelID()); model != "" && model != "commandcode-default" && model != "default" {
		args = append(args, "-m", model)
	}
	if ws := strings.TrimSpace(workingDir); ws != "" {
		args = append(args, "--add-dir", ws)
	}
	if p := strings.TrimSpace(prompt); p != "" {
		args = append(args, p)
	}
	return ptyHarness{Binary: bin, Args: args}, true
}
