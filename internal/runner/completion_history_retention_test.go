package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/terminal"
)

// Resolved completion history used to accumulate forever: acknowledged records
// and lock files were never removed after delivery. A pending record is the only
// file that still carries an undelivered result, so retention must delete history
// without ever touching the outbox root.
func TestPruneCompletionHistoryKeepsPendingRecords(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{
		RunnerID:                "runner-prune",
		RunnerServerURL:         "http://127.0.0.1:8080",
		RunnerWorkerRegistryDir: filepath.Join(root, "workers"),
	}
	r := NewRunner(cfg, nil)

	dir, err := r.openCompletionOutbox()
	if err != nil {
		t.Fatalf("open outbox: %v", err)
	}
	dir.Close()

	base := r.completionDirectory()
	old := time.Now().Add(-30 * 24 * time.Hour)

	cases := []struct {
		path string
		mod  time.Time
		keep bool
	}{
		{filepath.Join(base, "acknowledged", "att_old.json"), old, false},
		{filepath.Join(base, "rejected", "att_old.json"), old, false},
		{filepath.Join(base, "locks", "att_old.lock"), old, false},
		{filepath.Join(base, "acknowledged", "att_recent.json"), time.Now(), true},
		{filepath.Join(base, "pending-attempt.json"), old, true},
	}
	for _, c := range cases {
		if err := os.WriteFile(c.path, []byte("{}"), 0o600); err != nil {
			t.Fatalf("seed %s: %v", c.path, err)
		}
		if err := os.Chtimes(c.path, c.mod, c.mod); err != nil {
			t.Fatalf("age %s: %v", c.path, err)
		}
	}

	r.pruneCompletionHistory(7 * 24 * time.Hour)

	for _, c := range cases {
		_, statErr := os.Stat(c.path)
		exists := statErr == nil
		if exists != c.keep {
			t.Errorf("%s: exists=%t want %t", c.path, exists, c.keep)
		}
	}
}

// A test binary must never reap host-wide worker scopes: its keep set only holds
// the records it created, so every live production worker looks orphaned. The
// in-worker guard covers a suite that runs inside a worker scope; when the suite
// runs from a plain shell that guard is empty, and only the test-binary check
// stands between `go test` and a live production worker.
func TestReapOrphanWorkerScopesRefusesTestBinaries(t *testing.T) {
	if killed := terminal.ReapOrphanWorkerScopes("cuan-agents.slice", "cuan-task-", nil, 0); len(killed) != 0 {
		t.Fatalf("a test binary must not reap host worker scopes, killed=%v", killed)
	}
	if terminal.CurrentWorkerScope() != "" {
		t.Skip("suite runs inside a worker scope; the in-worker guard already refuses, so this asserts nothing extra here")
	}
	if terminal.HostScopeReapingAllowed() {
		t.Fatal("a test binary outside a worker scope must not be allowed to reap host worker scopes")
	}
}
