package server

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestStorageWatchdogLeaseSerializesProcessesForSameHostPath(t *testing.T) {
	storagePath := filepath.Join(t.TempDir(), "workspaces")
	first := &Server{}
	second := &Server{}
	firstRuns := 0
	secondRuns := 0

	if !first.withStorageWatchdogLeaseFor(context.Background(), storagePath, 20*time.Millisecond, func() {
		firstRuns++
		if second.withStorageWatchdogLease(context.Background(), storagePath, func() { secondRuns++ }) {
			t.Fatal("second process acquired the same host storage lease")
		}
	}) {
		t.Fatal("first process did not acquire the storage lease")
	}
	if firstRuns != 1 || secondRuns != 0 {
		t.Fatalf("runs while lease held = %d/%d, want 1/0", firstRuns, secondRuns)
	}
	if second.withStorageWatchdogLease(context.Background(), storagePath, func() { secondRuns++ }) {
		t.Fatal("second process acquired the lease before the watchdog cooldown ended")
	}
	time.Sleep(30 * time.Millisecond)
	if !second.withStorageWatchdogLease(context.Background(), storagePath, func() { secondRuns++ }) {
		t.Fatal("second process could not acquire the storage lease after cooldown")
	}
	if secondRuns != 1 {
		t.Fatalf("second process run count = %d, want 1", secondRuns)
	}
}

func TestStorageWatchdogLeaseKeySeparatesHostsAndStoragePaths(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces")
	base := storageWatchdogLeaseKey("host-a", path)
	if got := storageWatchdogLeaseKey("host-a", path+"/."); got != base {
		t.Fatalf("equivalent path generated different lease keys: %q != %q", got, base)
	}
	if storageWatchdogLeaseKey("host-b", path) == base {
		t.Fatal("different hosts shared a storage watchdog lease")
	}
	if storageWatchdogLeaseKey("host-a", filepath.Join(filepath.Dir(path), "other")) == base {
		t.Fatal("different storage paths shared a storage watchdog lease")
	}
}
