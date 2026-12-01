package terminal

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A detached worker that nobody attaches to must be released, and with it the
// agent it started.
func TestProjectWorkerIdleReaperReleasesSilentWorker(t *testing.T) {
	bridge, _ := quietBridge(t, "task-idle-release")
	sess := bridge.session

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	released := make(chan time.Duration, 1)
	start := time.Now()
	go runProjectWorkerIdleReaper(ctx, sess, bridge, 150*time.Millisecond, 20*time.Millisecond, func(idle time.Duration) {
		released <- idle
	})

	select {
	case idle := <-released:
		if idle < 150*time.Millisecond {
			t.Fatalf("released before the idle window elapsed: %s", idle)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("idle worker was never released")
	}
	t.Logf("released after %s, past the 150ms idle window", time.Since(start).Round(10*time.Millisecond))
}

// An attached client owns the worker however quiet the agent is, so the reaper
// must never fire while somebody is connected.
func TestProjectWorkerIdleReaperWaitsForAttachedClient(t *testing.T) {
	bridge, sockPath := quietBridge(t, "task-idle-attached")

	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial socket: %v", err)
	}
	defer conn.Close()
	waitForClientCount(t, bridge, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	released := make(chan time.Duration, 1)
	go runProjectWorkerIdleReaper(ctx, bridge.session, bridge, 100*time.Millisecond, 20*time.Millisecond, func(idle time.Duration) {
		released <- idle
	})

	select {
	case <-released:
		t.Fatal("released a worker that still had a client attached")
	case <-time.After(500 * time.Millisecond):
	}

	// Once the client goes away the same worker becomes releasable.
	if err := conn.Close(); err != nil {
		t.Fatalf("close client: %v", err)
	}
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("attached client left but the worker was not released afterwards")
	}
}

// Terminal activity restarts the idle clock: a shell that is still printing is
// working, not abandoned.
func TestProjectWorkerIsIdleRequiresSilence(t *testing.T) {
	now := time.Now().UTC()
	limit := time.Hour

	if projectWorkerIsIdle(now, now.Add(-2*limit), 1, limit) {
		t.Fatal("a worker with an attached client was considered idle")
	}
	if projectWorkerIsIdle(now, now.Add(-limit/2), 0, limit) {
		t.Fatal("a silent worker was reaped before the idle window elapsed")
	}
	if !projectWorkerIsIdle(now, now.Add(-2*limit), 0, limit) {
		t.Fatal("a worker with no client and no activity was not considered idle")
	}
	if projectWorkerIsIdle(now, now.Add(-2*limit), 0, 0) {
		t.Fatal("a disabled idle timeout still reaped a worker")
	}
}

func TestProjectTerminalIdleTimeout(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", DefaultProjectTerminalIdleTimeout},
		{"2h", 2 * time.Hour},
		{"90s", 90 * time.Second},
		{"0", 0},
		{"off", 0},
		{"none", 0},
		{"nonsense", DefaultProjectTerminalIdleTimeout},
	} {
		t.Setenv("CUAN_PROJECT_TERMINAL_IDLE_TIMEOUT", tc.value)
		if got := ProjectTerminalIdleTimeout(); got != tc.want {
			t.Errorf("CUAN_PROJECT_TERMINAL_IDLE_TIMEOUT=%q: got %s, want %s", tc.value, got, tc.want)
		}
	}
}

// A detached worker that nobody attaches to must run its own cleanup instead of
// living for days: the socket, pid and meta files disappear with it, so the next
// attach starts a fresh worker.
func TestProjectWorker_ReleasesItselfWhenIdle(t *testing.T) {
	projectID := "test_proj_idle_self_release"
	t.Setenv("CUAN_PROJECT_TERMINAL_IDLE_TIMEOUT", "400ms")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- RunProjectWorker(ctx, ProjectWorkerPayload{
			ProjectID: projectID,
			WorkDir:   t.TempDir(),
			Shell:     "/bin/sh",
			Cols:      80,
			Rows:      24,
		})
	}()

	sockPath := ProjectSocketPath(projectID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !ProjectSocketExists(projectID) {
		time.Sleep(20 * time.Millisecond)
	}
	if !ProjectSocketExists(projectID) {
		t.Fatal("worker never started serving its socket")
	}

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("idle worker exited with an error: %v", err)
		}
	case <-time.After(15 * time.Second):
		_ = TerminateProjectWorker(projectID)
		t.Fatal("idle worker never released itself")
	}

	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket file outlived the idle worker: %v", err)
	}
	statusDir := filepath.Join(socketDir(), "cuan-workers")
	safeID := safeSocketNameRegex.ReplaceAllString(projectID, "_")
	for _, name := range []string{
		filepath.Join(statusDir, "project_"+safeID+".pid"),
		filepath.Join(statusDir, "project-meta-"+safeID+".json"),
	} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("%s outlived the idle worker: %v", filepath.Base(name), err)
		}
	}
}
