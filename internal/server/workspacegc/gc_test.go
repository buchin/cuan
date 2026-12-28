package workspacegc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/taskprocess"
)

func TestPruneRotatedWorkspaces_HonorsKeepAgeAndVerificationLock(t *testing.T) {
	root := t.TempDir()
	now := time.Now()

	mkDir := func(name string, age time.Duration) string {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(p, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}

	newest := mkDir("ws-newest", 10*time.Minute)
	second := mkDir("ws-second", 2*time.Hour)
	oldUnlocked := mkDir("ws-old-unlocked", 48*time.Hour)
	oldLocked := mkDir("ws-old-locked", 72*time.Hour)
	freshBeyondKeep := mkDir("ws-fresh-beyond-keep", 3*time.Hour)

	lock, err := taskprocess.Acquire(filepath.Join(oldLocked, ".git", "cuan-verification.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	var r Runner
	r.pruneRotatedWorkspaces(root, 2, 24*time.Hour, "verification-workspaces")

	for _, keepPath := range []string{newest, second, oldLocked, freshBeyondKeep} {
		if _, err := os.Stat(keepPath); err != nil {
			t.Fatalf("expected %s to be preserved, got: %v", keepPath, err)
		}
	}
	if _, err := os.Stat(oldUnlocked); !os.IsNotExist(err) {
		t.Fatalf("expected old unlocked workspace %s to be pruned, got err=%v", oldUnlocked, err)
	}
}
