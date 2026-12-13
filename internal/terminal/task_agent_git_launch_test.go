package terminal

import (
	"context"
	"os"
	"path/filepath"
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
