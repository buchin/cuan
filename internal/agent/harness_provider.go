package agent

import "strings"

// HarnessForProvider maps a brain's provider name to the CLI harness that can
// actually run it. A brain record names a provider ("opencode", "anthropic",
// "xai", "google"); a task can only start when the matching CLI exists, so the
// routing, launcher and runner must all answer this question the same way.
//
// An empty result means no known CLI can run that provider. Such a brain must
// never receive task work: handing it to another harness is what made an
// OpenCode agent silently execute on the Antigravity brain.
func HarnessForProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "agy", "antigravity", "google", "gemini", "cuan":
		return HarnessAGY
	case "anthropic", "claude":
		return HarnessClaude
	case "openai", "codex":
		return HarnessCodex
	case "grok", "xai":
		return HarnessGrok
	case "opencode":
		return HarnessOpenCode
	case "commandcode", "command_code":
		return HarnessCommandCode
	}
	return ""
}
