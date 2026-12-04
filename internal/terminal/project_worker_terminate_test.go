package terminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// A dedicated "Terminal ·" task runs its own worker keyed
// project-term-<proj>--<taskID>, and records its pid as project_<safeID>.pid.
// TerminateTaskScopedProjectWorker used to read <safeID>.pid (no "project_"
// prefix), so it never found the pid and never signalled the process: Stop
// marked the task cancelled and Refresh reconnected, but the same shell kept
// answering. This pins the kill to the real filename the worker writes.
func TestTerminateTaskScopedProjectWorkerKillsRecordedPid(t *testing.T) {
	statusDir := filepath.Join(socketDir(), "cuan-workers")
	if err := os.MkdirAll(statusDir, 0o755); err != nil {
		t.Fatal(err)
	}

	projectID := "test_proj_scope_kill"
	ownerTaskID := "task_scope_kill"

	// A real, long-lived process to stand in for the detached PTY worker.
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	// Reap the child as soon as it exits: a killed-but-unreaped child stays a
	// zombie and kill(pid,0) keeps succeeding, which would hide a real kill.
	exited := make(chan struct{})
	go func() { _, _ = cmd.Process.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		select {
		case <-exited:
		case <-time.After(time.Second):
		}
	})

	key := ProjectSessionKey(projectID, ownerTaskID)
	safeID := safeSocketNameRegex.ReplaceAllString(key, "_")
	// Match the writer in startDetached exactly.
	pidFile := filepath.Join(statusDir, "project_"+safeID+".pid")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(pid)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := TerminateTaskScopedProjectWorker(projectID, ownerTaskID); err != nil {
		t.Fatalf("terminate failed: %v", err)
	}

	select {
	case <-exited:
		return // the worker process really exited
	case <-time.After(3 * time.Second):
		t.Fatalf("scoped worker pid %d survived TerminateTaskScopedProjectWorker (pid file %s was not honoured)", pid, pidFile)
	}
}

// TerminateProjectWorker must stop task-scoped workers, not merely unlink their
// sockets: an orphaned shell keeps the project checkout busy and answers a later
// attach, which is exactly what "refresh" and "stop" appeared to ignore.
func TestTerminateProjectWorkerStopsTaskScopedWorkers(t *testing.T) {
	statusDir := filepath.Join(socketDir(), "cuan-workers")
	if err := os.MkdirAll(statusDir, 0o755); err != nil {
		t.Fatal(err)
	}

	projectID := "test_proj_scope_all"
	ownerTaskID := "task_scope_all"

	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	exited := make(chan struct{})
	go func() { _, _ = cmd.Process.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		select {
		case <-exited:
		case <-time.After(time.Second):
		}
	})

	key := ProjectSessionKey(projectID, ownerTaskID)
	safeID := safeSocketNameRegex.ReplaceAllString(key, "_")
	pidFile := filepath.Join(statusDir, "project_"+safeID+".pid")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(pid)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := TerminateProjectWorker(projectID); err != nil {
		t.Fatalf("terminate project worker failed: %v", err)
	}

	select {
	case <-exited:
		return
	case <-time.After(3 * time.Second):
		t.Fatalf("task-scoped worker pid %d survived TerminateProjectWorker", pid)
	}
}
