package server

import (
	"strings"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

func filterOutAccountRoutes(routes []inboxAccountRoute, accountID string) []inboxAccountRoute {
	if accountID == "" {
		return routes
	}
	filtered := make([]inboxAccountRoute, 0, len(routes))
	for _, r := range routes {
		if r.accountID != accountID {
			filtered = append(filtered, r)
		}
	}
	return filtered
}

// isPublicCuanIdentity reports whether an agent is the owner-facing @cuan role.
// It is one definition so the pool decision and the profile-home check cannot
// disagree about who is allowed to span harnesses.
func isPublicCuanIdentity(a *db.Agent) bool {
	return a != nil && a.ID == db.AgentIDCuan
}

// brainHandlesTurnItself reports whether a harness runs the turn through its own
// CLI runtime (native session, tools, workspace). Every other brain only writes
// text, so it must not be handed an execution environment it cannot use.
func brainHandlesTurnItself(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "agy", "antigravity", "commandcode":
		return true
	}
	// Provider ids and harness names differ (anthropic runs the claude CLI,
	// openai runs codex); the canonical mapping keeps this in one place so a
	// provider is not mistaken for a text-only brain.
	return agent.ProviderHasAccountHarness(provider)
}

// routeLaunchHarness maps a pooled brain's provider to the CLI that must run it.
// The @cuan identity spans harnesses, so a route's provider — not the identity's
// own record — decides which binary executes the turn. An empty result for a
// named provider means this launcher has no harness for that brain, and the
// route must never be handed to another CLI that does not own its credentials.
func routeLaunchHarness(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "agy", "antigravity", "google", "gemini", "cuan":
		return "agy"
	case "anthropic", "claude":
		return "claude"
	case "openai", "codex":
		return "codex"
	case "grok", "xai":
		return "grok"
	case "opencode":
		return agent.HarnessOpenCode
	case "commandcode", "command_code":
		return "commandcode"
	}
	return ""
}

// poolRunnable reports whether a brain can serve a turn at all. A quota-limited
// account with a known future retry is excluded now; it is not "unavailable
// forever", so the probe below still judges it on fresh evidence when it can.
func poolRunnable(p *agent.ProviderAccount) bool {
	if p == nil || p.Legacy || !p.CredentialsPresent {
		return false
	}
	switch p.State {
	case "login_required", "unavailable", "setup_incomplete":
		return false
	}
	return true
}
