package runner

import (
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

type interactiveHarnessOptions struct {
	openCodeSessionID    string
	commandCodeSessionID string
	codexResumeLast      bool
}

// interactiveHarnessForBrain returns the CLI arguments that let this brain run as
// an interactive task terminal instead of a print-mode one-shot.
//
// A task terminal is only usable when the harness holds a PTY: that is what makes
// the run attachable and lets the owner type into it. CommandCode supports this
// (verified against 1.94.0 inside a PTY, subscription and BYOK alike: it accepts a
// prompt argument, answers, and keeps reading stdin), so it runs this way.
// OpenCode's TUI supports it too (verified against 2.4.3 inside a PTY with a
// Cuan-generated brain config: --prompt submits the task turn, the session stays
// alive afterwards, and further keystrokes are accepted), so an OpenCode brain
// gets a real terminal instead of a log stream the owner can only watch.
//
// The lease already chose the model this account may run (it passes over models
// under quota cooldown), so pinning it here is not a guess — and a quota hit still
// returns QUOTA_LIMITED, which the caller uses to fail over to the next route.
//
// The turn budget is explicit for the same reason as print mode: the CLI's own
// default is small, so a long task stops mid-work once it runs out of turns
// instead of finishing.
func interactiveHarnessForBrain(brain *agent.ProviderAccount, prompt, workingDir string, options ...interactiveHarnessOptions) (ptyHarness, bool) {
	if brain == nil {
		return ptyHarness{}, false
	}
	var option interactiveHarnessOptions
	if len(options) > 0 {
		option = options[0]
	}
	switch strings.ToLower(strings.TrimSpace(brain.Provider)) {
	case agent.HarnessCodex, agent.ProviderOpenAI:
		bin := resolveHarnessBinary(agent.HarnessCodex)
		if bin == "" {
			return ptyHarness{}, false
		}
		args := append([]string{"--no-alt-screen"}, agent.CodexInteractiveArgs()...)
		args = append(args, agent.CodexModelArgs(brain.ExecutionModelID())...)
		args = append(args, agent.CodexReasoningArgs(brain.CodexReasoningEffort(brain.ExecutionModelID()))...)
		if option.codexResumeLast {
			args = append(args, "resume", "--last")
		}
		return ptyHarness{Binary: bin, Args: args, Codex: true}, true
	case agent.ProviderCommandCode:
		bin := resolveHarnessBinary(agent.HarnessCommandCode)
		if bin == "" {
			return ptyHarness{}, false
		}
		args := []string{"--trust", "--yolo", "--max-turns", "1000"}
		if validCommandCodeSessionID(option.commandCodeSessionID) {
			args = append(args, "--resume", option.commandCodeSessionID)
		}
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
	case agent.ProviderOpenCode:
		bin := resolveHarnessBinary(agent.HarnessOpenCode)
		if bin == "" {
			return ptyHarness{}, false
		}
		// The TUI root command has no --model flag: the model is pinned by the
		// generated brain config (prepareOpenCodeBrainEnv), exactly as the
		// print-mode path already relied on. --auto matters for the same reason
		// as CommandCode's --yolo: a background task has nobody to answer a
		// permission prompt, so without it the turn blocks on a dialog only a
		// human watching the terminal could dismiss. --standalone gives the
		// session a private server instead of the shared per-HOME background
		// service, whose port-ensure race killed terminals with "Is port N
		// in use?" whenever sessions overlapped or restarted.
		args := []string{"--standalone", "--auto"}
		if validOpenCodeSessionID(option.openCodeSessionID) {
			args = append(args, "--session", option.openCodeSessionID)
		}
		if p := strings.TrimSpace(prompt); p != "" {
			args = append(args, "--prompt", p)
		}
		if ws := strings.TrimSpace(workingDir); ws != "" {
			args = append(args, ws)
		}
		return ptyHarness{Binary: bin, Args: args}, true
	}
	return ptyHarness{}, false
}
