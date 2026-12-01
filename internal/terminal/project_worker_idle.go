package terminal

import (
	"context"
	"log"
	"os"
	"strings"
	"time"
)

const (
	// DefaultProjectTerminalIdleTimeout is how long a detached project worker may
	// run with nobody attached and nothing happening on its terminal.
	//
	// A project terminal is persistent on purpose: it outlives any single browser
	// connection so reconnecting restores the scrollback. Nothing owned it after
	// that, though. A worker whose tab was closed kept running for days, holding
	// its agent (and whatever build it had started) against the host that also
	// serves production. Reattaching spawns a fresh worker, so releasing an idle
	// one costs scrollback only.
	DefaultProjectTerminalIdleTimeout = 12 * time.Hour

	// projectWorkerIdleCheckInterval is how often a worker asks whether it still
	// has an owner. It scales with the window so a short timeout stays responsive
	// without polling a long one.
	projectWorkerIdleCheckInterval = time.Minute
)

// projectWorkerIdleCheckIntervalFor returns how often to check a worker with the
// given idle window: at most a minute, and never more than a quarter of the
// window itself.
func projectWorkerIdleCheckIntervalFor(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	if quarter := limit / 4; quarter < projectWorkerIdleCheckInterval {
		return quarter
	}
	return projectWorkerIdleCheckInterval
}

// ProjectTerminalIdleTimeout reads CUAN_PROJECT_TERMINAL_IDLE_TIMEOUT. A duration
// such as "2h" sets the window; "0", "off" or "none" keeps detached workers
// alive indefinitely, which is only appropriate for a single-user machine.
func ProjectTerminalIdleTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CUAN_PROJECT_TERMINAL_IDLE_TIMEOUT"))
	if raw == "" {
		return DefaultProjectTerminalIdleTimeout
	}
	switch strings.ToLower(raw) {
	case "0", "0s", "off", "none", "never", "infinity", "infinite":
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return DefaultProjectTerminalIdleTimeout
}

// projectWorkerIsIdle reports whether a detached worker has lost its owner: no
// client is attached and the terminal has been silent for longer than limit. A
// worker with a client attached is never idle, however quiet the agent is, and
// any terminal activity (output or input) restarts the clock.
func projectWorkerIsIdle(now, lastActivity time.Time, clients int, limit time.Duration) bool {
	if limit <= 0 || clients > 0 {
		return false
	}
	return now.Sub(lastActivity) > limit
}

// runProjectWorkerIdleReaper reports idle workers through onIdle so the caller can
// release the session and let the worker exit through its normal cleanup.
func runProjectWorkerIdleReaper(ctx context.Context, sess *Session, bridge *SocketBridge, limit, interval time.Duration, onIdle func(idle time.Duration)) {
	if sess == nil || bridge == nil || limit <= 0 || onIdle == nil {
		return
	}
	if interval <= 0 {
		interval = projectWorkerIdleCheckIntervalFor(limit)
	}
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			last := sess.LastActivity()
			if !projectWorkerIsIdle(time.Now().UTC(), last, bridge.ClientCount(), limit) {
				continue
			}
			onIdle(time.Since(last))
			return
		}
	}
}

// releaseIdleProjectWorker ends the select in RunProjectWorker. Cleanup (killing
// the PTY group, removing the socket, pid and meta files) is the same path as an
// explicit termination, so nothing is left behind for the next attach to trip on.
func releaseIdleProjectWorker(projectID string, idle time.Duration) {
	log.Printf("[ProjectWorker] Releasing idle project %s after %s with no client and no terminal activity",
		projectID, idle.Round(10*time.Millisecond))
}
