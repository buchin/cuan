package runner

import (
	"os"
	"os/exec"
	"path/filepath"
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

// A task terminal is only usable when the harness holds a PTY. This selector handles CLI harnesses with a supported task PTY.
// Antigravity uses a separate native PTY path.
func TestInteractiveHarnessOnlyForPtyCapableProviders(t *testing.T) {
	installHarnessStatus(t, true)
	dir := t.TempDir()
	for _, provider := range []string{"claude", "grok", "agy"} {
		brain := &agent.ProviderAccount{ID: "byok_" + provider + "_1", Provider: provider}
		if _, ok := interactiveHarnessForBrain(brain, "do work", dir); ok {
			t.Fatalf("%s must keep its existing execution path", provider)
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
	for _, required := range []string{" --yolo ", " --trust ", " --max-turns 1000 ", " --add-dir /workspace ", " finish the task "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("interactive args lost %q: %q", required, joined)
		}
	}
}

// An OpenCode brain must run in the TUI, not `opencode run`: the print-mode
// one-shot is exactly what left the task terminal as a log stream the owner
// could not type into. The model is pinned by the generated brain config (the
// TUI root command has no --model flag), and --auto keeps a background task
// from blocking on a permission dialog nobody is watching.
func TestOpenCodeBrainRunsInteractively(t *testing.T) {
	installHarnessStatus(t, true)
	brain := &agent.ProviderAccount{ID: "byok_opencode", Provider: agent.ProviderOpenCode, Label: "OpenCode", ModelID: "openrouter/free"}
	harness, ok := interactiveHarnessForBrain(brain, "finish the task", "/workspace")
	if !ok {
		t.Fatal("opencode must be able to run as an interactive terminal")
	}
	joined := " " + strings.Join(harness.Args, " ") + " "
	for _, forbidden := range []string{" run ", " -p ", " --print ", " --output-format "} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("an interactive opencode run must not use print mode (%q): %q", forbidden, joined)
		}
	}
	for _, required := range []string{" --standalone ", " --auto ", " --prompt finish the task "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("interactive opencode args lost %q: %q", required, joined)
		}
	}
	if last := harness.Args[len(harness.Args)-1]; last != "/workspace" {
		t.Fatalf("the working directory must be the TUI's project argument, got args %q", harness.Args)
	}
}

func TestOpenCodeBrainResumesOnlyTheSuppliedNativeSession(t *testing.T) {
	installHarnessStatus(t, true)
	brain := &agent.ProviderAccount{ID: "brain_opencode", Provider: agent.ProviderOpenCode, ModelID: "openrouter/free"}
	const sessionID = "ses_01J7exampleSession_123"
	harness, ok := interactiveHarnessForBrain(brain, "continue the task", "/workspace", interactiveHarnessOptions{openCodeSessionID: sessionID})
	if !ok {
		t.Fatal("opencode must be able to run as an interactive terminal")
	}
	joined := " " + strings.Join(harness.Args, " ") + " "
	for _, required := range []string{" --session " + sessionID + " ", " --prompt continue the task "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("interactive OpenCode retry lost %q: %q", required, joined)
		}
	}
	if _, ok := interactiveHarnessForBrain(brain, "continue the task", "/workspace", interactiveHarnessOptions{openCodeSessionID: "ses_bad/id"}); !ok {
		t.Fatal("an invalid optional session ID should fall back to a new interactive session")
	}
	invalid, _ := interactiveHarnessForBrain(brain, "continue the task", "/workspace", interactiveHarnessOptions{openCodeSessionID: "ses_bad/id"})
	if strings.Contains(strings.Join(invalid.Args, " "), "ses_bad/id") {
		t.Fatal("an invalid session ID was passed to OpenCode")
	}
}

func TestCommandCodeBrainResumesOnlyTheSuppliedNativeSession(t *testing.T) {
	installHarnessStatus(t, true)
	brain := &agent.ProviderAccount{ID: "acct_commandcode", Provider: agent.ProviderCommandCode, ModelID: "deepseek/deepseek-v4.1-flash"}
	const sessionID = "9f4e1c0a-1234-4abc-9def-0123456789ab"
	harness, ok := interactiveHarnessForBrain(brain, "continue the approved task", "/workspace", interactiveHarnessOptions{commandCodeSessionID: sessionID})
	if !ok {
		t.Fatal("CommandCode must be able to resume an interactive task session")
	}
	joined := " " + strings.Join(harness.Args, " ") + " "
	for _, required := range []string{" --resume " + sessionID + " ", " --trust ", " --yolo ", " --max-turns 1000 ", " --add-dir /workspace ", " continue the approved task "} {
		if !strings.Contains(joined, required) {
			t.Fatalf("interactive CommandCode retry lost %q: %q", required, joined)
		}
	}
	for _, forbidden := range []string{" -p ", " --print ", " --continue "} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("interactive CommandCode resume must use the exact saved session ID, not %q: %q", forbidden, joined)
		}
	}

	invalid, ok := interactiveHarnessForBrain(brain, "continue the approved task", "/workspace", interactiveHarnessOptions{commandCodeSessionID: "../../other-task"})
	if !ok || strings.Contains(strings.Join(invalid.Args, " "), "../../other-task") {
		t.Fatalf("an invalid session ID must fall back to a fresh task session: %q", invalid.Args)
	}
}

func TestCodexBrainResumesLatestSessionOnlyWhenRequested(t *testing.T) {
	installHarnessStatus(t, true)
	brain := &agent.ProviderAccount{ID: "acct_codex", Provider: agent.ProviderOpenAI, ModelID: "gpt-test"}
	fresh, ok := interactiveHarnessForBrain(brain, "continue approved work", "/workspace")
	if !ok || !fresh.Codex {
		t.Fatal("Codex must use its interactive task harness")
	}
	if strings.Contains(strings.Join(fresh.Args, " "), "resume") {
		t.Fatalf("first Codex attempt unexpectedly resumed a prior session: %q", fresh.Args)
	}

	continued, ok := interactiveHarnessForBrain(brain, "continue approved work", "/workspace", interactiveHarnessOptions{codexResumeLast: true})
	if !ok || !continued.Codex {
		t.Fatal("Codex continuation must use its interactive task harness")
	}
	joined := strings.Join(continued.Args, " ")
	if !strings.Contains(joined, " resume --last") {
		t.Fatalf("Codex retry did not select its native latest-session resume: %q", continued.Args)
	}
}

func TestCodexResumeStubExecutesWithIsolatedWorkspaceAndEnv(t *testing.T) {
	installHarnessStatus(t, true)
	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "codex-calls.log")
	wsA := filepath.Join(tmp, "ws-a")
	codexHome := filepath.Join(tmp, "codex-home")
	for _, dir := range []string{wsA, codexHome} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	stub := filepath.Join(tmp, "codex")
	script := "#!/bin/sh\nprintf 'cwd=%s|home=%s|args=%s\\n' \"$PWD\" \"$CODEX_HOME\" \"$*\" >> " + logFile + "\n"
	if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	brain := &agent.ProviderAccount{ID: "acct_codex", Provider: agent.ProviderOpenAI, ModelID: "gpt-test"}
	fresh, ok := interactiveHarnessForBrain(brain, "task prompt", wsA)
	if !ok {
		t.Fatal("expected Codex interactive harness")
	}
	continued, ok := interactiveHarnessForBrain(brain, "task prompt", wsA, interactiveHarnessOptions{codexResumeLast: true})
	if !ok {
		t.Fatal("expected Codex continuation harness")
	}
	for _, args := range [][]string{fresh.Args, continued.Args} {
		cmd := exec.Command(stub, args...)
		cmd.Dir = wsA
		cmd.Env = append(os.Environ(), "CODEX_HOME="+codexHome)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stub codex failed: %v (%s)", err, string(out))
		}
	}
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 stub invocations, got %d: %q", len(lines), string(data))
	}
	if strings.Contains(lines[0], "resume --last") {
		t.Fatalf("fresh attempt unexpectedly resumed prior session: %q", lines[0])
	}
	if !strings.Contains(lines[1], "cwd="+wsA+"|home="+codexHome+"|") || !strings.Contains(lines[1], "resume --last") {
		t.Fatalf("continuation did not preserve workspace/env or pass resume --last: %q", lines[1])
	}
}

// A missing harness must fall back, not spawn an empty path.
func TestInteractiveHarnessRequiresAnInstalledCLI(t *testing.T) {
	installHarnessStatus(t, false)
	for _, provider := range []string{agent.ProviderCommandCode, agent.ProviderOpenCode} {
		brain := &agent.ProviderAccount{ID: "byok_" + provider + "_1", Provider: provider}
		if _, ok := interactiveHarnessForBrain(brain, "do work", "/workspace"); ok {
			t.Fatalf("a missing %s CLI must not claim an interactive terminal", provider)
		}
	}
}

// A subscription brain takes the interactive path too: the lease already chose a
// model this account may run, and a quota hit still fails over to the next route.
func TestSubscriptionBrainAlsoRunsInteractively(t *testing.T) {
	installHarnessStatus(t, true)
	sub := &agent.ProviderAccount{ID: "acct_sub_1", Provider: agent.ProviderCommandCode, Label: "CommandCode", ModelID: "deepseek/deepseek-v4.1-flash"}
	harness, ok := interactiveHarnessForBrain(sub, "do work", "/workspace")
	if !ok {
		t.Fatal("a subscription brain must also get a real terminal")
	}
	joined := " " + strings.Join(harness.Args, " ") + " "
	if !strings.Contains(joined, " -m deepseek/deepseek-v4.1-flash ") {
		t.Fatalf("the leased model must be pinned, else the CLI's own default runs: %q", joined)
	}
}

// An account without a concrete model must not invent one; the CLI keeps its own
// default, and the lease still tracks quota per route.
func TestInteractiveHarnessOmitsTheProviderDefaultModel(t *testing.T) {
	installHarnessStatus(t, true)
	brain := &agent.ProviderAccount{ID: "acct_cc", Provider: agent.ProviderCommandCode, ModelID: "commandcode-default"}
	harness, ok := interactiveHarnessForBrain(brain, "do work", "/workspace")
	if !ok {
		t.Fatal("commandcode must still run interactively")
	}
	if strings.Contains(strings.Join(harness.Args, " "), "-m commandcode-default") {
		t.Fatal("the provider default must not be pinned explicitly")
	}
}
