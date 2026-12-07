package terminal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/agent"
)

// writeFakeCLI installs a stub agent binary that records its own argv so tests
// can assert exactly what the project terminal launches.
func writeFakeCLI(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$(dirname \"$0\")/" + name + ".args\"\nexit 0\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// OpenCode v2 rejects --add-dir and --model and exits with status 1, which is
// how an OpenCode test terminal ended up dead while agy kept answering.
func TestResolveProjectTerminalExecutableOpenCodeGetsNoUnsupportedFlags(t *testing.T) {
	bin := t.TempDir()
	writeFakeCLI(t, bin, "opencode")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	workDir := t.TempDir()
	execPath, args, env := ResolveProjectTerminalExecutable(workDir, "", []string{
		"CUAN_AGENT_HARNESS=opencode",
		"CUAN_AGENT_MODEL=deepseek-flash",
	})

	if !strings.HasSuffix(execPath, "opencode") {
		t.Fatalf("opencode harness did not launch opencode: %q", execPath)
	}
	for _, arg := range args {
		if arg == "--add-dir" || arg == "--model" {
			t.Fatalf("opencode rejected flag passed to opencode: %v", args)
		}
	}
	if len(args) != 1 || args[0] != workDir {
		t.Fatalf("expected the workspace as the only positional argument, got %v", args)
	}

	// The selected model must still reach the CLI, through the environment the
	// generated config is built from.
	foundModel := false
	for _, e := range env {
		if e == "CUAN_AGENT_MODEL=deepseek-flash" {
			foundModel = true
		}
	}
	if !foundModel {
		t.Fatalf("chosen model was dropped from the terminal environment: %v", env)
	}
}

// agy and commandcode do support --add-dir/--model; they must keep receiving
// them so a previous fix is not regressed.
func TestResolveProjectTerminalExecutableKeepsSupportedAgentFlags(t *testing.T) {
	bin := t.TempDir()
	writeFakeCLI(t, bin, "commandcode")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	workDir := t.TempDir()
	execPath, args, _ := ResolveProjectTerminalExecutable(workDir, "", []string{
		"CUAN_AGENT_HARNESS=commandcode",
		"CUAN_AGENT_MODEL=cc-model",
	})
	if !strings.HasSuffix(execPath, "commandcode") {
		t.Fatalf("commandcode harness did not launch commandcode: %q", execPath)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--add-dir "+workDir) || !strings.Contains(joined, "--model cc-model") {
		t.Fatalf("commandcode lost its supported flags: %v", args)
	}
}

// Without CUAN_AGENT_HARNESS, agy still wins auto-discovery: the project
// terminal's default harness must stay intact.
func TestResolveProjectTerminalExecutableDefaultsToAgY(t *testing.T) {
	bin := t.TempDir()
	writeFakeCLI(t, bin, "opencode")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if agy, err := agent.ResolveAGYBinaryPath(); err != nil || agy == "" {
		t.Skip("agy is not installed in this environment")
	}

	_, args, _ := ResolveProjectTerminalExecutable(t.TempDir(), "", nil)
	if len(args) == 0 {
		t.Fatalf("expected agy arguments, got none")
	}
	if args[0] != "--dangerously-skip-permissions" {
		t.Fatalf("default harness is no longer agy: %v", args)
	}
}

// Every Cuan launch used to restore OpenCode's own tab strip for the project
// directory, so old sessions piled up as tabs in a pane Cuan already manages.
// The launch must carry a single-session CLI override.
func TestResolveProjectTerminalExecutableOpenCodeDisablesSessionTabs(t *testing.T) {
	bin := t.TempDir()
	writeFakeCLI(t, bin, "opencode")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	_, _, env := ResolveProjectTerminalExecutable(t.TempDir(), "", []string{
		"CUAN_AGENT_HARNESS=opencode",
	})

	value := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, "OPENCODE_CLI_CONFIG_CONTENT=") {
			value = strings.TrimPrefix(entry, "OPENCODE_CLI_CONFIG_CONTENT=")
		}
	}
	if value == "" {
		t.Fatalf("opencode launch did not carry %s, so it would restore its tab strip: %v", "OPENCODE_CLI_CONFIG_CONTENT", env)
	}
	var cfg struct {
		Tabs struct {
			Mode string `json:"mode"`
		} `json:"tabs"`
	}
	if err := json.Unmarshal([]byte(value), &cfg); err != nil {
		t.Fatalf("override is not valid JSON %q: %v", value, err)
	}
	if cfg.Tabs.Mode != "off" {
		t.Fatalf("tabs.mode = %q, want off", cfg.Tabs.Mode)
	}
}
