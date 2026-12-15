package server

import (
	"context"
	"errors"
	"log"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

// isTaskActiveOnHost checks whether this task's own execution is alive on the
// host. A project terminal is shared infrastructure, so its liveness proves
// nothing about a task that was started as its own process. Only evidence owned
// by the task counts: its session, the terminal it is explicitly attached to,
// its per-task socket, or its execution lock.
func (s *Server) isTaskActiveOnHost(taskID string) bool {
	if s.terminalManager == nil {
		return false
	}
	// GetSession already follows an explicit attach, so a task driving a live
	// terminal (in-process or project) is answered here.
	if sess, exists := s.terminalManager.GetSession(taskID); exists && sess != nil && !sess.IsClosed() {
		return sessionProcessAlive(sess)
	}
	// A task attached to a decoupled project worker has no in-memory session;
	// the alias is what proves the attach. Only this task's own scoped socket
	// counts: the project-wide socket belongs to other sessions and kept every
	// dead "Terminal ·" attempt alive for as long as anyone had a shell open.
	// A closed shell must still fall through: the task's own agent process may
	// be alive on a different socket.
	if key, ok := s.terminalManager.TaskAlias(taskID); ok {
		if sess, exists := s.terminalManager.GetSession(key); exists && sess != nil && !sess.IsClosed() {
			if sessionProcessAlive(sess) {
				return true
			}
		} else if terminal.SocketExists(key) {
			return true
		}
	}
	if terminal.SocketExists(taskID) {
		return true
	}
	active, err := s.terminalManager.TaskExecutionActive(taskID)
	if err != nil {
		return false
	}
	return active
}

// sessionProcessAlive reports whether a session's PTY process still exists.
func sessionProcessAlive(sess *terminal.Session) bool {
	pty := sess.PTY()
	if pty == nil {
		return true
	}
	pid := pty.PID()
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && errors.Is(err, syscall.ESRCH) {
		return false
	}
	return true
}

// ReconcileZombies reconciles zombie task attempts and launches whose OS process is dead
// or has exceeded the hard execution timeout, freeing the project lane automatically.
func (s *Server) ReconcileZombies(ctx context.Context) error {
	timeout := task.DefaultMaxCapTimeout + task.GetGracePeriod()
	deadlines := map[string]time.Time{}
	var recoveryTasks []*task.Task
	var latestMap map[string]*task.TaskAttempt
	if s.taskSvc != nil {
		if tasks, e := s.taskSvc.RecoveryTasks(ctx); e == nil {
			recoveryTasks = tasks
			latestMap = s.taskSvc.LatestAttemptsMap(ctx, tasks)
			for _, t := range tasks {
				if a := latestMap[t.ID]; a != nil && a.Status == task.AttemptStatusRunning {
					deadlines[t.ID] = task.AttemptDeadline(t, a).Add(task.GetGracePeriod())
				}
			}
		}
	}

	if s.terminalManager != nil {
		s.terminalManager.ReconcileZombieSessions(timeout, deadlines)
	}

	if s.taskSvc != nil {
		if err := s.taskSvc.ReconcileZombieAttemptTasks(ctx, recoveryTasks, timeout, s.isTaskActiveOnHost); err != nil {
			log.Printf("[ZombieReaper] ReconcileZombieAttempts error: %v", err)
		}
		if err := s.taskSvc.ReconcileOrphanLaunches(ctx, time.Now().UTC(), s.isTaskActiveOnHost); err != nil {
			log.Printf("[ZombieReaper] ReconcileOrphanLaunches error: %v", err)
		}
	}

	// Renew local attempt leases for all live local terminal and project sessions before lease reconciliation
	if s.taskSvc != nil && s.terminalManager != nil {
		for _, sess := range s.terminalManager.ActiveSessions() {
			if sess == nil || sess.IsClosed() {
				continue
			}
			// 1. Regular task history
			for _, h := range s.terminalManager.GetTaskHistory(sess.TaskID()) {
				if h != nil && h.SessionID == sess.ID() && h.AttemptID != "" && h.Status == "running" {
					_ = s.taskSvc.RenewLocalAttemptLease(ctx, h.AttemptID)
				}
			}
			// 2. Project terminal session or aliased tasks. A task's attempt is a
			// process launch, so only that process keeps its lease alive. The
			// shell it is attached to is a viewer target and outlives the run;
			// renewing on the alias alone kept fabricated "running" attempts
			// alive long past their deadline.
			sessionKey := sess.TaskID()
			for _, taskID := range s.terminalManager.AliasedTasks(sessionKey) {
				if !s.isTaskActiveOnHost(taskID) {
					continue
				}
				if a := latestMap[taskID]; a != nil && a.RunnerID == "local_terminal" && a.Status == task.AttemptStatusRunning {
					_ = s.taskSvc.RenewLocalAttemptLease(ctx, a.ID)
				} else if a == nil {
					if a, err := s.taskSvc.Store().GetLatestAttempt(ctx, taskID); err == nil && a != nil && a.RunnerID == "local_terminal" && a.Status == task.AttemptStatusRunning {
						_ = s.taskSvc.RenewLocalAttemptLease(ctx, a.ID)
					}
				}
			}
		}

		// Renew local attempt leases only while the attempt's own execution is
		// alive. A project terminal being open is not a heartbeat for a task that
		// ran its own process: renewing on that proxy kept dead "Terminal ·"
		// attempts "running" forever even after their deadline had passed.
		for _, t := range recoveryTasks {
			if !task.IsDedicatedTerminalTitle(t.Title) {
				continue
			}
			a := latestMap[t.ID]
			if a == nil || a.RunnerID != "local_terminal" || a.Status != task.AttemptStatusRunning {
				continue
			}
			if !s.isTaskActiveOnHost(t.ID) {
				continue
			}
			_ = s.taskSvc.RenewLocalAttemptLease(ctx, a.ID)
		}
	}

	if s.runnerSvc != nil {
		if _, err := s.runnerSvc.ReconcileExpiredLeases(ctx); err != nil {
			log.Printf("[ZombieReaper] ReconcileExpiredLeases error: %v", err)
		}
	}

	s.evaluateIdleRunnerQueues(ctx)
	s.kickTaskLaunches()
	return nil
}

// StartZombieReaper starts a periodic background worker for zombie task reconciliation.
func (s *Server) StartZombieReaper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.ReconcileZombies(ctx)
			}
		}
	}()
}
