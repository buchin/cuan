package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// realHome is the machine's real HOME captured before any test isolates it.
var realHome = os.Getenv("HOME")

func liveCommandCodeSignIn(t *testing.T) {
	t.Helper()
	if os.Getenv("CUAN_LIVE_COMMANDCODE") != "1" {
		t.Skip("set CUAN_LIVE_COMMANDCODE=1 to run the live CommandCode terminal test")
	}
	if _, err := os.Stat(filepath.Join(realHome, ".commandcode", "auth.json")); err != nil {
		t.Skipf("no real CommandCode sign-in: %v", err)
	}
}

func seedLiveCommandCodeHome(t *testing.T) string {
	t.Helper()
	liveCommandCodeSignIn(t)
	source, err := os.ReadFile(filepath.Join(realHome, ".commandcode", "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".commandcode"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".commandcode", "auth.json"), source, 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

func waitForOutput(t *testing.T, sess *Session, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out := string(sess.Scrollback())
		if strings.Contains(out, want) {
			return out
		}
		time.Sleep(100 * time.Millisecond)
	}
	return string(sess.Scrollback())
}

// The task/brain terminal must actually launch the CommandCode CLI, not just
// record its argv: the TUI banner ("Command Code") proves the real harness is
// running in the spawned PTY.
func TestLiveCommandCodeTaskTerminalLaunches(t *testing.T) {
	home := seedLiveCommandCodeHome(t)
	mgr := NewManager(ManagerConfig{WorkspacesDir: t.TempDir()})
	defer mgr.CloseAll()
	workDir := t.TempDir()

	sess, err := mgr.RunTaskAgent(context.Background(), TaskAgentRunConfig{
		TaskID:              "live-cc-terminal",
		AgentID:             "agent_cc",
		AgentName:           "CommandCode",
		Command:             "commandcode",
		WorkDir:             workDir,
		Env:                 []string{"HOME=" + home, "TERM=xterm-256color"},
		IsDedicatedTerminal: true,
		Cols:                120,
		Rows:                40,
	})
	if err != nil {
		t.Fatalf("RunTaskAgent failed: %v", err)
	}
	defer sess.Close()

	out := waitForOutput(t, sess, "Command Code", 45*time.Second)
	if !strings.Contains(out, "Command Code") {
		t.Fatalf("the CommandCode TUI did not launch in the task terminal; output:\n%s", out)
	}
	if strings.Contains(out, "not installed") || strings.Contains(out, "command not found") {
		t.Fatalf("the task terminal did not run a real CommandCode binary; output:\n%s", out)
	}
	t.Logf("task terminal output (first 400 bytes): %.400s", out)
}

// The project terminal resolves and launches the CommandCode CLI with a real
// PTY. The TUI banner proves the terminal is serving the brain.
func TestLiveCommandCodeProjectTerminalLaunches(t *testing.T) {
	home := seedLiveCommandCodeHome(t)
	mgr := NewManager(ManagerConfig{WorkspacesDir: t.TempDir()})
	defer mgr.CloseAll()
	workDir := t.TempDir()
	projectID := "live-cc-project"

	sess, err := mgr.GetOrCreateProjectSession(context.Background(), projectID, workDir, "",
		120, 40,
		"HOME="+home,
		"TERM=xterm-256color",
		"CUAN_AGENT_HARNESS=commandcode",
	)
	if err != nil {
		t.Fatalf("GetOrCreateProjectSession failed: %v", err)
	}
	defer mgr.CloseProjectSession(projectID)

	out := waitForOutput(t, sess, "Command Code", 45*time.Second)
	if !strings.Contains(out, "Command Code") {
		t.Fatalf("the CommandCode TUI did not launch in the project terminal; output:\n%s", out)
	}
}
