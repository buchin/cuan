package runner

import (
	"testing"
	"time"
)

func TestWorkerRuntimeExceeded(t *testing.T) {
	started := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		now    time.Time
		limit  time.Duration
		expect bool
	}{
		{"under limit", started.Add(30 * time.Minute), time.Hour, false},
		{"exactly at limit", started.Add(time.Hour), time.Hour, false},
		{"over limit", started.Add(61 * time.Minute), time.Hour, true},
		{"zero limit disabled", started.Add(72 * time.Hour), 0, false},
		{"zero started at is ignored", time.Time{}, time.Hour, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := workerRuntimeExceeded(started, tc.now, tc.limit); got != tc.expect {
				t.Fatalf("workerRuntimeExceeded() = %v, want %v", got, tc.expect)
			}
		})
	}
}

func TestDetachedWorkerMaxRuntimeReadsEnvironment(t *testing.T) {
	t.Setenv("CUAN_WORKER_MAX_RUNTIME", "45m")
	if got := detachedWorkerMaxRuntime(); got != 45*time.Minute {
		t.Fatalf("got %s, want 45m", got)
	}

	t.Setenv("CUAN_WORKER_MAX_RUNTIME", "not-a-duration")
	if got := detachedWorkerMaxRuntime(); got != defaultDetachedWorkerMaxRuntime {
		t.Fatalf("invalid value should fall back to default, got %s", got)
	}

	// A tiny limit would kill healthy compiles, so it is rejected.
	t.Setenv("CUAN_WORKER_MAX_RUNTIME", "30s")
	if got := detachedWorkerMaxRuntime(); got != defaultDetachedWorkerMaxRuntime {
		t.Fatalf("below-minimum value should fall back to default, got %s", got)
	}
}
