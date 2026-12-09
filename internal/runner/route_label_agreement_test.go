package runner

import (
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// The label the owner reads and the path that actually runs must never disagree.
// They did: a CommandCode brain took the PTY path while the label still said
// "not an interactive terminal", because the label used the older
// Antigravity-only predicate. That is a lie in the one place meant to explain
// what is happening, so the two must be derived from a single decision.
func TestRouteLabelAgreesWithTheExecutedPath(t *testing.T) {
	installHarnessStatus(t, true)

	cases := []struct {
		name    string
		brain   *agent.ProviderAccount
		wantPTY bool
	}{
		{"commandcode subscription", &agent.ProviderAccount{ID: "acct_cc", Provider: agent.ProviderCommandCode, ModelID: "deepseek/v4"}, true},
		{"commandcode byok", &agent.ProviderAccount{ID: "byok_cc", Provider: agent.ProviderCommandCode}, true},
		{"opencode byok", &agent.ProviderAccount{ID: "byok_opencode", Provider: agent.ProviderOpenCode, ModelID: "openrouter/free"}, true},
		{"agy native", &agent.ProviderAccount{ID: "acct_agy", Provider: "agy"}, true},
		{"claude harness", &agent.ProviderAccount{ID: "acct_claude", Provider: "claude"}, false},
		{"codex harness", &agent.ProviderAccount{ID: "acct_codex", Provider: "codex"}, false},
	}

	for _, c := range cases {
		harness, harnessInteractive := interactiveHarnessForBrain(c.brain, "work", "/ws")
		_, nativeInteractive := describeBrainRoute(c.brain, c.brain.ExecutionModelID())
		if got := harnessInteractive || nativeInteractive; got != c.wantPTY {
			t.Fatalf("%s: interactive=%v, want %v (harness=%v native=%v)",
				c.name, got, c.wantPTY, harnessInteractive, nativeInteractive)
		}
		if harnessInteractive && harness.Binary == "" {
			t.Fatalf("%s: an interactive decision must carry a binary", c.name)
		}
		if !harnessInteractive && harness.Binary != "" && strings.Contains(c.name, "harness") {
			t.Fatalf("%s: a non-interactive brain must not carry harness args", c.name)
		}
	}
}
