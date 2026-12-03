package runner

import (
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// installHarnessStatus pins what the runner believes is installed. The resolver is
// a package-level hook (same approach as commandcode_brain_execution_test.go), so
// no real CLI or PATH fixture is needed.
func installHarnessStatus(t *testing.T, installed bool) {
	t.Helper()
	previous := detectHarnessBinary
	detectHarnessBinary = func(harness string) agent.HarnessBinaryStatus {
		if installed {
			return agent.HarnessBinaryStatus{Name: harness, Installed: true, Path: "/usr/local/bin/" + harness, Source: "fixture"}
		}
		return agent.HarnessBinaryStatus{Name: harness, Installed: false, Source: "missing"}
	}
	t.Cleanup(func() { detectHarnessBinary = previous })
}

// A task terminal is only usable when the harness holds a PTY. CommandCode can run
// that way; every other harness still needs print mode, and pretending otherwise
// would leave the composer dead again.
func TestInteractiveHarnessOnlyForCommandCode(t *testing.T) {
	installHarnessStatus(t, true)
	dir := t.TempDir()
	for _, provider := range []string{"claude", "codex", "grok", "opencode", "agy"} {
		brain := &agent.ProviderAccount{ID: "byok_" + provider + "_1", Provider: provider}
		if _, ok := interactiveHarnessForBrain(brain, "do work", dir); ok {
			t.Fatalf("%s must keep its print-mode path", provider)
		}
	}
}

// An interactive run must not carry -p: print mode is exactly what made the task
// terminal a silent one-shot with no stdin.
func TestInteractiveHarnessArgsAreInteractiveNotPrint(t *testing.T) {
	installHarnessStatus(t, true)
	brain := &agent.ProviderAccount{ID: "byok_commandcode_1", Provider: agent.ProviderCommandCode, Label: "CommandCode"}
	harness, ok := interactiveHarnessForBrain(brain, "finish the task", "/workspace")
	if !ok {
		t.Fatal("commandcode must be able to run as an interactive terminal")
	}
	joined := " " + strings.Join(harness.Args, " ") + " "
	for _, forbidden := range []string{" -p ", " --print ", " --output-format "} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("an interactive run must not use print mode (%q): %q", forbidden, joined)
		}
	}
	for _, required := range []string{" --yolo ", " --trust ", " --add-dir /workspace ", " finish the task "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("interactive args lost %q: %q", required, joined)
		}
	}
}

// A missing harness must fall back, not spawn an empty path.
func TestInteractiveHarnessRequiresAnInstalledCLI(t *testing.T) {
	installHarnessStatus(t, false)
	brain := &agent.ProviderAccount{ID: "byok_commandcode_1", Provider: agent.ProviderCommandCode}
	if _, ok := interactiveHarnessForBrain(brain, "do work", "/workspace"); ok {
		t.Fatal("a missing commandcode CLI must not claim an interactive terminal")
	}
}

// A subscription brain must keep the print-mode path: it relies on the runner's
// model-fallback loop across the account catalog, which that path drives.
func TestSubscriptionBrainKeepsItsHeadlessPath(t *testing.T) {
	installHarnessStatus(t, true)
	sub := &agent.ProviderAccount{ID: "acct_sub_1", Provider: agent.ProviderCommandCode, Label: "CommandCode"}
	if _, ok := interactiveHarnessForBrain(sub, "do work", "/workspace"); ok {
		t.Fatal("a subscription brain must keep its headless contract")
	}
}
