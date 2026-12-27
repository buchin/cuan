package server

import (
	"testing"
	"time"
)

// waitUntil polls cond every 10ms until it returns true or timeout elapses,
// avoiding fixed time.Sleep delays in tests while keeping failure messages clear.
func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for: %s", timeout, desc)
		}
	}
}
