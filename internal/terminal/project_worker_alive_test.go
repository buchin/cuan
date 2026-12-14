package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func writeWorkerPIDFileForTest(t *testing.T, sessionKey string, pid int) string {
	t.Helper()
	safeID := safeSocketNameRegex.ReplaceAllString(sessionKey, "_")
	dir := filepath.Join(socketDir(), "cuan-workers")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("project_%s.pid", safeID))
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	return path
}

func TestProjectWorkerAliveAndPID(t *testing.T) {
	key := "project-term-testalive--task-alive1"

	if got := ProjectWorkerPID("testalive", "task-alive1"); got != 0 {
		t.Fatalf("missing pidfile: got pid %d, want 0", got)
	}
	if ProjectWorkerAlive("testalive", "task-alive1") {
		t.Fatal("missing pidfile must report not alive")
	}
	_ = key

	writeWorkerPIDFileForTest(t, ProjectSessionKey("testalive", "task-alive1"), os.Getpid())
	if !ProjectWorkerAlive("testalive", "task-alive1") {
		t.Fatal("own pid must report alive")
	}
	if got := ProjectWorkerPID("testalive", "task-alive1"); got != os.Getpid() {
		t.Fatalf("pid = %d, want %d", got, os.Getpid())
	}

	writeWorkerPIDFileForTest(t, ProjectSessionKey("testalive", "task-alive1"), 999999999)
	if ProjectWorkerAlive("testalive", "task-alive1") {
		t.Fatal("nonexistent pid must report not alive")
	}
}

func TestWaitForPIDExit(t *testing.T) {
	if waitForPIDExit(os.Getpid(), 60*time.Millisecond) {
		t.Fatal("running pid must not report exited")
	}
	if !waitForPIDExit(999999999, time.Second) {
		t.Fatal("nonexistent pid must report exited")
	}
}
