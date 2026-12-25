package runner

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

// defaultDetachedWorkerMaxRuntime bounds a single detached worker process tree.
// Execution deadlines exist at the attempt level, but a worker that outlives
// its attempt keeps the whole agent/compiler tree resident on the host. The
// watchdog is the last line of defence for that leak.
const defaultDetachedWorkerMaxRuntime = 90 * time.Minute

func detachedWorkerMaxRuntime() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CUAN_WORKER_MAX_RUNTIME"))
	if raw == "" {
		return defaultDetachedWorkerMaxRuntime
	}
	limit, err := time.ParseDuration(raw)
	if err != nil || limit < 5*time.Minute {
		return defaultDetachedWorkerMaxRuntime
	}
	return limit
}

func workerRuntimeExceeded(startedAt, now time.Time, limit time.Duration) bool {
	return limit > 0 && !startedAt.IsZero() && now.Sub(startedAt) > limit
}

// ReconcileStartup discovers and tracks active detached workers across supervisor restarts.
func (r *Runner) ReconcileStartup(ctx context.Context) error {
	if r.registry == nil {
		return nil
	}

	records, err := r.registry.List()
	if err != nil {
		return err
	}

	keepScopes := make(map[string]struct{}, len(records))
	for _, rec := range records {
		if r.registry.IsProcessAlive(rec.PID) {
			log.Printf("[Runner %s] Reconciliation: Detached worker PID %d is actively executing attempt %s (Task: '%s', Lane: %s)",
				r.cfg.RunnerID, rec.PID, rec.AttemptID, rec.TaskID, rec.Lane)
			if rec.ScopeUnit != "" {
				keepScopes[rec.ScopeUnit] = struct{}{}
			}
			r.registerReconciledWorker(rec)
		} else {
			log.Printf("[Runner %s] Reconciliation: Cleaning up stale worker record for dead PID %d (attempt %s)",
				r.cfg.RunnerID, rec.PID, rec.AttemptID)
			if rec.ScopeUnit != "" {
				// The launcher process is gone but descendants that called
				// setsid() may still hold memory in the scope.
				_ = terminal.KillWorkerScope(rec.ScopeUnit)
			}
			_ = r.registry.Delete(rec.AttemptID)
		}
	}

	// A scope can outlive its registry record entirely (supervisor crash, an
	// attempt marked interrupted by the server, self-update). Kill those trees
	// so a leaked build cannot keep the host in memory pressure forever.
	cfg := terminal.WorkerScopeAvailability()
	if killed := terminal.ReapOrphanWorkerScopes(cfg.Slice, terminal.WorkerScopeUnitPrefix(terminal.WorkerScopeKindTask), keepScopes, terminal.DefaultWorkerScopeGrace); len(killed) > 0 {
		log.Printf("[Runner %s] Reconciliation: reaped %d orphan worker scope(s): %v", r.cfg.RunnerID, len(killed), killed)
	}
	return nil
}

func (r *Runner) registerReconciledWorker(rec *DetachedWorkerRecord) {
	lane := task.NormalizeExecutionCategory(rec.Lane)
	if lane == "" {
		lane = task.ExecutionCategoryCode
	}

	// Acquire lane lock to protect against duplicate task claim
	switch lane {
	case task.ExecutionCategoryCode:
		r.gitDeployMu.Lock()
	case task.ExecutionCategoryOps:
		r.opsMu.Lock()
	case task.ExecutionCategoryReadOnly:
		r.readersMu.RLock()
	}

	r.mu.Lock()
	if r.activeAttempts == nil {
		r.activeAttempts = make(map[string]*activeAttempt)
	}
	r.activeAttempts[rec.AttemptID] = &activeAttempt{
		attempt: &task.TaskAttempt{
			ID:     rec.AttemptID,
			TaskID: rec.TaskID,
		},
		lane:     lane,
		detached: true,
		pid:      rec.PID,
	}
	if r.currentAttempt == nil {
		r.currentAttempt = r.activeAttempts[rec.AttemptID].attempt
	}
	r.mu.Unlock()

	// Monitor detached worker in background until it finishes
	go r.monitorDetachedWorker(rec.AttemptID, rec.PID, lane, rec.StartedAt)
}

func (r *Runner) monitorDetachedWorker(attemptID string, pid int, lane string, startedAt time.Time) {
	if r.registry == nil {
		return
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	maxRuntime := detachedWorkerMaxRuntime()
	killDeadline := time.Time{}
	for range ticker.C {
		if !r.registry.IsProcessAlive(pid) {
			// The launcher is gone. If the scope still exists, descendants that
			// detached with setsid() survived the worker and are exactly the
			// kind of leaked build that keeps the host under memory pressure.
			if rec, err := r.registry.Get(attemptID); err == nil && rec != nil && rec.ScopeUnit != "" {
				if terminal.WorkerScopeActive(rec.ScopeUnit) {
					log.Printf("[Runner %s] Watchdog: worker PID %d exited but scope %s still holds processes; killing leaked tree",
						r.cfg.RunnerID, pid, rec.ScopeUnit)
					_ = terminal.KillWorkerScope(rec.ScopeUnit)
				}
			}
			break
		}
		if killDeadline.IsZero() && workerRuntimeExceeded(startedAt, time.Now(), maxRuntime) {
			unit := ""
			if rec, err := r.registry.Get(attemptID); err == nil && rec != nil {
				unit = rec.ScopeUnit
			}
			log.Printf("[Runner %s] Watchdog: detached worker PID %d for attempt %s exceeded %s (started %s); terminating scope %q",
				r.cfg.RunnerID, pid, attemptID, maxRuntime, startedAt.UTC().Format(time.RFC3339), unit)
			terminal.TerminateWorkerScopeOrGroup(unit, pid)
			killDeadline = time.Now().Add(30 * time.Second)
		}
		if !killDeadline.IsZero() && time.Now().After(killDeadline) {
			log.Printf("[Runner %s] Watchdog: detached worker PID %d for attempt %s still alive after kill deadline; releasing lane", r.cfg.RunnerID, pid, attemptID)
			break
		}
	}

	// Detached worker process has exited; release lane concurrency lock and update active attempts
	switch lane {
	case task.ExecutionCategoryCode:
		r.gitDeployMu.Unlock()
	case task.ExecutionCategoryOps:
		r.opsMu.Unlock()
	case task.ExecutionCategoryReadOnly:
		r.readersMu.RUnlock()
	}

	r.mu.Lock()
	if act, ok := r.activeAttempts[attemptID]; ok && act.attempt != nil {
		r.setLaneAffinityLocked(lane, act.attempt.TaskID)
	}
	delete(r.activeAttempts, attemptID)
	if r.currentAttempt != nil && r.currentAttempt.ID == attemptID {
		r.currentAttempt = nil
		for _, rem := range r.activeAttempts {
			r.currentAttempt = rem.attempt
			break
		}
	}
	remaining := len(r.activeAttempts)
	r.mu.Unlock()

	// If the worker exited while its registry record still exists, it died
	// before RunDetachedAttempt's defer could clean up (for example log.Fatalf,
	// panic, missing binary, or SIGKILL). Upload the stderr tail and report a
	// terminal failure right away instead of letting the attempt hang for the
	// full lease window with zero logs.
	if rec, err := r.registry.Get(attemptID); err == nil && rec != nil {
		r.reportAbandonedDetachedWorker(attemptID, rec)
	}

	_ = r.registry.Delete(attemptID)

	log.Printf("[Runner %s] Detached worker PID %d for attempt %s finished; lane '%s' released (remaining active: %d).",
		r.cfg.RunnerID, pid, attemptID, lane, remaining)

	// If the runner is in graceful drain mode and all in-flight workers have finished,
	// exit cleanly (code 0) so systemd restarts the supervisor daemon on the new release binary.
	if r.IsDraining() && remaining == 0 {
		log.Printf("[Runner %s] Graceful drain completed: all in-flight workers finished. Exiting for clean restart...", r.cfg.RunnerID)
		os.Exit(0)
	}

	// Trigger an immediate poll after detached worker finishes, with a short delay (1.5s) to allow coordinator review to queue the continuation attempt
	go func() {
		time.Sleep(1500 * time.Millisecond)
		r.pollAndExecute(context.Background())
	}()
}

// reportAbandonedDetachedWorker uploads the tail of a crashed detached
// worker's local log file and sends a best-effort failed completion so the
// server shows the actual stderr instead of waiting for lease expiry with zero
// logs. If the worker had already finalized on the server before dying, the
// server ignores this fallback via ErrAttemptFinal.
func (r *Runner) reportAbandonedDetachedWorker(attemptID string, rec *DetachedWorkerRecord) {
	if r == nil || r.baseURL == "" || attemptID == "" {
		return
	}
	tail := readDetachedWorkerLogTail(rec.LogFile, 4096, 40)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if tail != "" {
		for _, line := range strings.Split(tail, "\n") {
			if strings.TrimSpace(line) != "" {
				r.streamLogLine(ctx, attemptID, "stderr", line)
			}
		}
	}

	errMsg := "Detached worker exited without reporting completion"
	if last := lastNonEmptyLine(tail); last != "" {
		if len(last) > 300 {
			last = last[:300]
		}
		errMsg = fmt.Sprintf("%s: %s", errMsg, last)
	}
	payload := CompleteAttemptRequest{
		RunnerID:     r.cfg.RunnerID,
		Status:       task.AttemptStatusFailed,
		ExitCode:     1,
		ErrorMessage: errMsg,
	}
	resp, err := r.doRequest(ctx, "POST", "/api/v1/runner/attempts/"+attemptID+"/complete", payload)
	if err != nil {
		log.Printf("[Runner %s] Watchdog: failed to report abandoned worker %s: %v", r.cfg.RunnerID, attemptID, err)
		return
	}
	_ = resp.Body.Close()
}

func readDetachedWorkerLogTail(path string, maxBytes int64, maxLines int) string {
	if strings.TrimSpace(path) == "" || maxBytes <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return ""
	}
	offset := int64(0)
	if info.Size() > maxBytes {
		offset = info.Size() - maxBytes
	}
	buf := make([]byte, info.Size()-offset)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\r\n"), "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// RunDetachedAttempt executes a claimed attempt inside an isolated detached worker process.
func (r *Runner) RunDetachedAttempt(ctx context.Context, claim ClaimTaskResponse) error {
	if claim.Attempt == nil || claim.Task == nil {
		return fmt.Errorf("invalid claim payload: attempt and task required")
	}

	attID := claim.Attempt.ID
	defer func() {
		if r.registry != nil {
			_ = r.registry.Delete(attID)
		}
	}()

	// Periodic registry heartbeat update
	heartbeatDone := make(chan struct{})
	defer close(heartbeatDone)
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatDone:
				return
			case <-ticker.C:
				if r.registry != nil {
					_ = r.registry.UpdateHeartbeat(attID)
				}
			}
		}
	}()

	// This process owns the attempt, so it also owns the lease. Relying on the
	// supervisor to renew it made the attempt depend on an adoption that had to
	// win a race against the lease window after every deploy; losing that race
	// marked a working attempt "heartbeat lost". The local registry heartbeat
	// above only helps the next supervisor find us - it renews nothing on the
	// server. Renew the lease here, and honour a cancellation directive directly
	// since no supervisor goroutine is relaying it.
	stopSelfLease := r.startOwnLeaseKeepAliveWithSignal(ctx, attID, func(string) {
		if r.registry != nil {
			if rec, err := r.registry.Get(attID); err == nil && rec != nil {
				terminal.TerminateWorkerScopeOrGroup(rec.ScopeUnit, rec.PID)
			}
		}
	})
	if stopSelfLease != nil {
		defer stopSelfLease()
	}

	r.runAttempt(ctx, claim)
	return nil
}
