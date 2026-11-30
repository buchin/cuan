package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A chat turn on an OpenCode brain must run the CLI's own message subcommand.
// Before this, the task launcher had no opencode branch and the agent's chat
// room stayed empty: nothing could start the harness.
func TestRunTaskAgentOpenCodeUsesRunSubcommand(t *testing.T) {
	binDir := t.TempDir()
	record := filepath.Join(binDir, "args.txt")
	// A fixture that looks like the real CLI and records how it was invoked.
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'opencode v2.4.3'; exit 0; fi\nprintf '%s\\n' \"$@\" > " + record + "\necho OPENCODE_RAN\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	workDir := t.TempDir()
	mgr := NewManager(ManagerConfig{WorkspacesDir: t.TempDir()})
	defer mgr.CloseAll()

	exitCh := make(chan *TaskRunHistory, 1)
	sess, err := mgr.RunTaskAgent(context.Background(), TaskAgentRunConfig{
		TaskID:    "task-opencode-chat",
		AgentID:   "agent_opencode",
		AgentName: "OpenCode (@opencode)",
		Command:   "opencode",
		Model:     "deepseek-flash",
		Prompt:    "halo, cek repo ini",
		WorkDir:   workDir,
		OnExit:    func(h *TaskRunHistory) { exitCh <- h },
	})
	if err != nil {
		t.Fatalf("RunTaskAgent(opencode) failed: %v", err)
	}
	if sess == nil {
		t.Fatal("no session")
	}

	deadline := time.After(20 * time.Second)
	for {
		select {
		case <-exitCh:
			raw, readErr := os.ReadFile(record)
			if readErr != nil {
				t.Fatalf("opencode was never invoked: %v", readErr)
			}
			args := strings.Fields(strings.TrimSpace(string(raw)))
			if len(args) < 2 || args[0] != "run" {
				t.Fatalf("expected `opencode run <message>`, got %v", args)
			}
			if !strings.Contains(strings.Join(args[1:], " "), "halo, cek repo ini") {
				t.Fatalf("prompt missing from argv: %v", args)
			}
			for _, unsupported := range []string{"--add-dir", "--model"} {
				for _, a := range args {
					if a == unsupported {
						t.Fatalf("opencode rejects %s, but it was passed: %v", unsupported, args)
					}
				}
			}
			return
		case <-deadline:
			t.Fatal("opencode fixture did not finish")
		}
	}
}