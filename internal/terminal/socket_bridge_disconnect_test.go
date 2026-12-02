package terminal

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

// quietBridge starts a real shell and exposes it over a Unix socket without any
// client attached, so the terminal stays silent.
func quietBridge(t *testing.T, taskID string) (*SocketBridge, string) {
	t.Helper()
	sockPath := SocketPath(taskID)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)

	proc, err := SpawnPTY(ctx, PTYConfig{
		TaskID:      taskID,
		WorkDir:     t.TempDir(),
		Shell:       "/bin/sh",
		InitialCols: 80,
		InitialRows: 24,
	})
	if err != nil {
		t.Fatalf("spawn pty: %v", err)
	}
	t.Cleanup(func() { _ = proc.Close() })

	sess := NewSession("sess-"+taskID, taskID, proc, ModeInteractive)
	t.Cleanup(func() { _ = sess.Close() })

	bridge, err := NewSocketBridge(sess, sockPath)
	if err != nil {
		t.Fatalf("new socket bridge: %v", err)
	}
	t.Cleanup(func() {
		_ = bridge.Close()
		_ = os.Remove(sockPath)
	})
	return bridge, sockPath
}

func waitForClientCount(t *testing.T, bridge *SocketBridge, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if bridge.ClientCount() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d attached client(s), still %d after 3s", want, bridge.ClientCount())
}

// A client that disconnects while the PTY is silent must release its connection
// and subscriber. The writer goroutine parks on the session's output channel, so
// the reader waiting for it to finish deadlocked both loops: every closed quiet
// terminal leaked one connection and two goroutines, which is how a worker
// accumulated thousands of established connections to its own socket.
func TestSocketBridge_SilentClientDisconnectReleasesConnection(t *testing.T) {
	bridge, sockPath := quietBridge(t, "task-silent-disconnect")

	// Repeated attach/detach cycles must not accumulate anything.
	for cycle := 0; cycle < 5; cycle++ {
		conn, err := net.Dial("unix", sockPath)
		if err != nil {
			t.Fatalf("cycle %d: dial socket: %v", cycle, err)
		}
		waitForClientCount(t, bridge, 1)

		if err := conn.Close(); err != nil {
			t.Fatalf("cycle %d: close client: %v", cycle, err)
		}
		waitForClientCount(t, bridge, 0)
	}
}
