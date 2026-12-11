package terminal

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Real CLI contract check: the flags Cuan passes to an interactive harness must
// be accepted by the installed binary. OpenCode v2 rejects --add-dir/--model,
// which silently killed an OpenCode test terminal while agy answered instead.
func TestAgentArgsAcceptedByInstalledOpenCodeCLI(t *testing.T) {
	path, err := exec.LookPath("opencode")
	if err != nil || path == "" {
		t.Skip("opencode CLI is not installed")
	}

	workDir := t.TempDir()
	_, args, _ := ResolveProjectTerminalExecutable(workDir, "", []string{
		"CUAN_AGENT_HARNESS=opencode",
		"CUAN_AGENT_MODEL=deepseek-flash",
	})
	for _, arg := range args {
		if arg == "--add-dir" || arg == "--model" {
			t.Fatalf("opencode would reject %q and exit: %v", arg, args)
		}
	}
	if strings.Join(args, " ") != "--standalone "+workDir {
		t.Fatalf("expected --standalone plus a single positional workspace argument, got %v", args)
	}

	// The CLI must parse these arguments without falling back to its usage text.
	cmd := exec.Command(path, append(args, "--version")...)
	cmd.Dir = filepath.Dir(workDir)
	out, runErr := cmd.CombinedOutput()
	text := string(out)
	if strings.Contains(text, "USAGE") || strings.Contains(text, "DESCRIPTION") {
		t.Fatalf("opencode rejected the launch arguments %v: %s", args, text)
	}
	if runErr != nil {
		t.Fatalf("opencode launch failed: %v (%s)", runErr, text)
	}
}
