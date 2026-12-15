package terminal

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Production 2026-12-14: an explicitly launched dedicated Codex terminal
// (attempts att_08ab6ace / att_8b477c5b) was terminated by the first browser
// attach ~0.4s after spawn — attach saw LaunchGitEnabled=false, judged the
// fresh session stale, closed it, and the approved replacement never became
// visible ("Preparing terminal…" forever). The dedicated launch must carry
// the same approval block as the project-terminal worker when its env arms
// the Git capability; scoped task executions must not gain it.
func TestRunTaskAgentDedicatedCodexGitLaunchCapability(t *testing.T) {
	bin, home, workDir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cli := "#!/bin/sh\n[ -t 0 ] || exit 1\nwhile read message; do printf 'processed: %s\\n' \"$message\"; done\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(ManagerConfig{WorkspacesDir: workDir, DefaultShell: "/bin/sh"})
	t.Cleanup(func() { _ = manager.CloseAll() })

	launch := func(t *testing.T, taskID string, dedicated bool, env ...string) *Session {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := manager.RunTaskAgent(ctx, TaskAgentRunConfig{
			TaskID: taskID, ProjectID: "projgit1", AttemptID: "att-" + taskID,
			Command: "codex", WorkDir: workDir, Mode: ModeInteractive,
			IsDedicatedTerminal: dedicated,
			Env:                 append([]string{"HOME=" + home}, env...),
		})
		if err != nil {
			t.Fatalf("dedicated=%v env=%v: %v", dedicated, env, err)
		}
		return sess
	}

	armed := []string{"CUAN_PROJECT_TERMINAL_GIT=1", "CUAN_AUTH_TOKEN=tok", "CUAN_API_URL=http://127.0.0.1:1"}
	if sess := launch(t, "taskgit-armed", true, armed...); !sess.LaunchGitEnabled() {
		t.Fatal("dedicated Codex launch with Git capability armed does not record approvals in argv; attach would terminate it as stale")
	}
	if sess := launch(t, "taskgit-unarmed", true); sess.LaunchGitEnabled() {
		t.Fatal("dedicated Codex launch without capability env claims Git approvals it never granted argv")
	}
	if sess := launch(t, "taskgit-scoped", false, armed...); sess.LaunchGitEnabled() {
		t.Fatal("scoped task execution gained terminal-wide Git approvals from env alone")
	}
}

func TestRunTaskAgentDedicatedTerminalDeliversOwnerAuthAndMCPConfig(t *testing.T) {
	bin, workDir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Echo argv + CUAN_AUTH_TOKEN on stdout so we verify exact runtime delivery.
	cli := "#!/bin/sh\n[ -t 0 ] || exit 1\nprintf 'AUTH=%s ARGS=%s\\n' \"${CUAN_AUTH_TOKEN:-}\" \"$*\"\nwhile read message; do printf 'ok: %s\\n' \"$message\"; done\n"
	for _, name := range []string{"codex", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(cli), 0700); err != nil {
			t.Fatal(err)
		}
	}

	readOutput := func(t *testing.T, sess *Session, want string) string {
		t.Helper()
		sub, history, err := sess.Subscribe("test", ModeInteractive)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Unsubscribe("test")
		out := string(history)
		deadline := time.After(3 * time.Second)
		for !strings.Contains(out, want) {
			select {
			case chunk := <-sub.SendChan:
				out += string(chunk)
			case <-deadline:
				t.Fatalf("timed out waiting for %q; got %q", want, out)
			}
		}
		return out
	}

	manager := NewManager(ManagerConfig{WorkspacesDir: workDir, DefaultShell: "/bin/sh"})
	t.Cleanup(func() { _ = manager.CloseAll() })

	t.Run("codex dedicated terminal passes env_vars via argv without writing token to config.toml", func(t *testing.T) {
		home := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := manager.RunTaskAgent(ctx, TaskAgentRunConfig{
			TaskID: "task-codex-owner", ProjectID: "proj1", AttemptID: "att-1",
			Command: "codex", WorkDir: workDir, Mode: ModeInteractive,
			IsDedicatedTerminal: true,
			Env: []string{
				"HOME=" + home,
				"CUAN_AUTH_TOKEN=owner-tok-codex",
				"CUAN_API_URL=http://127.0.0.1:8080",
				"CUAN_PROJECT_TERMINAL_ID=proj1",
				"CUAN_PROJECT_TERMINAL_GIT=1",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := readOutput(t, sess, "AUTH=owner-tok-codex")
		if !strings.Contains(out, "mcp_servers.cuan-inspect.env_vars=") || !strings.Contains(out, "CUAN_AUTH_TOKEN") {
			t.Fatalf("expected CodexMCPArgs env_vars in argv, got: %s", out)
		}
		if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
			t.Fatalf("dedicated Codex launch must not persist CUAN_AUTH_TOKEN to config.toml: %v", err)
		}
	})

	t.Run("non-codex dedicated terminal writes MCP config and receives CUAN_AUTH_TOKEN", func(t *testing.T) {
		home := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := manager.RunTaskAgent(ctx, TaskAgentRunConfig{
			TaskID: "task-claude-owner", ProjectID: "proj1", AttemptID: "att-2",
			Command: "claude", WorkDir: workDir, Mode: ModeInteractive,
			IsDedicatedTerminal: true,
			Env: []string{
				"HOME=" + home,
				"CUAN_AUTH_TOKEN=owner-tok-claude",
				"CUAN_API_URL=http://127.0.0.1:8080",
				"CUAN_PROJECT_TERMINAL_ID=proj1",
				"CUAN_PROJECT_TERMINAL_GIT=1",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = readOutput(t, sess, "AUTH=owner-tok-claude")
		raw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
		if err != nil {
			t.Fatalf("expected .claude.json MCP config: %v", err)
		}
		var cfg struct {
			MCPServers map[string]struct {
				Env map[string]string `json:"env"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		mcpEnv := cfg.MCPServers["cuan-inspect"].Env
		if mcpEnv["CUAN_AUTH_TOKEN"] != "owner-tok-claude" || mcpEnv["CUAN_PROJECT_TERMINAL_ID"] != "proj1" || mcpEnv["CUAN_PROJECT_TERMINAL_GIT"] != "1" {
			t.Fatalf("unexpected non-codex MCP env: %+v", mcpEnv)
		}
	})

	t.Run("scoped non-dedicated task never inherits CUAN_AUTH_TOKEN", func(t *testing.T) {
		home := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := manager.RunTaskAgent(ctx, TaskAgentRunConfig{
			TaskID: "task-codex-scoped", ProjectID: "proj1", AttemptID: "att-3",
			Command: "codex", WorkDir: workDir, Mode: ModeInteractive,
			IsDedicatedTerminal: false,
			Env: []string{
				"HOME=" + home,
				"CUAN_AUTH_TOKEN=must-not-pass",
				"CUAN_TASK_CAPABILITY_FILE=/tmp/cap.json",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := readOutput(t, sess, "AUTH=")
		if strings.Contains(out, "must-not-pass") {
			t.Fatalf("scoped task unexpectedly received CUAN_AUTH_TOKEN: %s", out)
		}
	})
}
