package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The task/brain terminal must launch the CommandCode CLI with the interactive
// contract: `--yolo` (the TUI's write permission), the workspace as `--add-dir`,
// and the selected model via `-m`. A wrong flag makes the CLI exit at startup and
// the terminal dies before the owner sees why.
func TestManager_RunTaskAgentCommandCodeContract(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	recorded := filepath.Join(home, "commandcode-args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + recorded + "\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "commandcode"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	mgr := NewManager(ManagerConfig{WorkspacesDir: t.TempDir()})
	defer mgr.CloseAll()

	workspace := t.TempDir()
	sess, err := mgr.RunTaskAgent(context.Background(), TaskAgentRunConfig{
		TaskID:              "task-commandcode",
		AgentID:             "agent_cc",
		AgentName:           "CommandCode",
		Command:             "commandcode",
		WorkDir:             workspace,
		Model:               "deepseek/deepseek-v4.1-flash",
		IsDedicatedTerminal: true,
	})
	if err != nil {
		t.Fatalf("RunTaskAgent failed: %v", err)
	}
	if sess == nil {
		t.Fatal("no session was created")
	}

	// Let the supervisor re-exec the fake CLI and write its argv.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(recorded); err == nil && len(data) > 0 {
			args := strings.Fields(string(data))
			joined := " " + strings.Join(args, " ") + " "
			for _, required := range []string{" --yolo ", " --add-dir " + workspace + " ", " -m deepseek/deepseek-v4.1-flash "} {
				if !strings.Contains(joined, required) {
					t.Fatalf("commandcode task terminal lost required flag %q: %v", required, args)
				}
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the commandcode harness was never executed for the task terminal")
}
