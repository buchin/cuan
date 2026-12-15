package runner

import (
	"strings"

	"github.com/buchin/cuan/internal/agent"
)

// describeBrainRoute names the brain that will run a task attempt and whether it
// gives the owner an interactive terminal.
//
// "agent 'agy'" in the runner start line is the adapter, not the provider that
// did the work. Without the route, a turn that only streams logs cannot be told
// apart from one that accepts typing, which is exactly what made "ketik tidak
// masuk" impossible to diagnose from the task page.
func describeBrainRoute(brain *agent.ProviderAccount, activeModel string) (label string, interactive bool) {
	if brain == nil {
		return "", false
	}
	parts := []string{}
	if provider := strings.TrimSpace(brain.Provider); provider != "" {
		parts = append(parts, provider)
	}
	if account := strings.TrimSpace(brain.Label); account != "" {
		parts = append(parts, account)
	}
	if model := strings.TrimSpace(activeModel); model != "" {
		parts = append(parts, model)
	}
	// Only the native Antigravity path spawns a PTY. Any other provider runs its
	// CLI harness in print mode, which streams logs but cannot accept keystrokes.
	interactive = brain.Provider == "agy" ||
		brain.Provider == "antigravity" ||
		(brain.Provider == "google" && !strings.HasPrefix(brain.ID, "byok_"))
	return strings.Join(parts, " · "), interactive
}
