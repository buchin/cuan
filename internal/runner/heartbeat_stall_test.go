package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
)

func heartbeatTestRunner(t *testing.T, url string) *Runner {
	t.Helper()
	base := t.TempDir()
	r := NewRunner(&config.Config{
		RunnerID:                "heartbeat-test",
		RunnerServerURL:         url,
		WorkspacesDir:           base + "/workspaces",
		RunnerWorkerRegistryDir: base + "/workers",
	}, &detachedTestAdapter{})
	r.browserNextProbe = time.Now().Add(time.Hour)
	return r
}

func heartbeatFailures(r *Runner) int {
	r.heartbeatMu.Lock()
	defer r.heartbeatMu.Unlock()
	return r.heartbeatFailures
}

// A heartbeat request that never answers used to freeze the renewal loop for
// good: the ticker dropped every tick, the lease expired and the server killed
// an attempt that was still working. The cycle must end on its own and say so.
func TestStalledHeartbeatCannotFreezeLeaseRenewal(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		select {
		case <-release:
		case <-q.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	r := heartbeatTestRunner(t, server.URL)
	r.heartbeatTimeout = 80 * time.Millisecond

	started := time.Now()
	r.sendHeartbeat(context.Background(), "fixture")
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("stalled heartbeat blocked the loop for %s", elapsed)
	}
	if got := heartbeatFailures(r); got != 1 {
		t.Fatalf("stalled heartbeat recorded %d failures, want 1", got)
	}
}

// A rejected heartbeat renews nothing. It must count as a failure instead of
// looking like a healthy cycle.
func TestRejectedHeartbeatCountsAsFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	r := heartbeatTestRunner(t, server.URL)
	r.heartbeatTimeout = time.Second
	r.sendHeartbeat(context.Background(), "fixture")

	if got := heartbeatFailures(r); got != 1 {
		t.Fatalf("rejected heartbeat recorded %d failures, want 1", got)
	}
}

func TestHeartbeatSuccessClearsFailureStreak(t *testing.T) {
	var healthy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(HeartbeatResponse{Status: "ok", LeaseDurationSec: 120})
	}))
	defer server.Close()

	r := heartbeatTestRunner(t, server.URL)
	r.heartbeatTimeout = time.Second

	r.sendHeartbeat(context.Background(), "fixture")
	if got := heartbeatFailures(r); got != 1 {
		t.Fatalf("first heartbeat recorded %d failures, want 1", got)
	}

	healthy.Store(true)
	r.sendHeartbeat(context.Background(), "fixture")
	if got := heartbeatFailures(r); got != 0 {
		t.Fatalf("recovered heartbeat kept %d failures, want 0", got)
	}
	r.heartbeatMu.Lock()
	lastOK := r.lastHeartbeatOK
	r.heartbeatMu.Unlock()
	if lastOK.IsZero() {
		t.Fatal("successful heartbeat did not record its time")
	}
}

// Evidence collection must never queue the heartbeat behind browser work.
func TestHeartbeatEvidenceNeverWaitsForBrowserLock(t *testing.T) {
	r := &Runner{browserNextProbe: time.Now().Add(time.Hour)}
	r.browserMu.Lock()
	defer r.browserMu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if evidence := r.browserRuntimeEvidence(context.Background()); evidence != nil {
			t.Error("busy browser lock must not invent evidence")
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("browser evidence waited for the browser lock")
	}
}
