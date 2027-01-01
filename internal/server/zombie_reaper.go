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
	if _, starting := s.taskLaunches.Load(taskID); starting {
		return true
	}
	if s.terminalManager == nil {
		return false
	}
	// GetSession already follows an explicit attach, so a task driving a live
	// terminal (in-process or project) is answered here.
	if sess, exists := s.terminalManager.GetSession(taskID); exists && sess != nil && !sess.IsClosed() && sessionProcessAlive(sess) {
		return true
	}
	// An explicit alias identifies an attachment. A dedicated worker can
	// also be found by its canonical key when the alias was never saved.
	if key, ok := s.terminalManager.TaskAlias(taskID); ok && terminal.SocketExists(key) {
		return true
	}
	if terminal.SocketExists(taskID) {
		return true
	}
	if s.taskSvc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if t, err := s.taskSvc.Store().GetTask(ctx, taskID); err == nil && t != nil {
			if s.liveTaskProjectSocket(t) != "" {
				return true
			}
			if a, err := s.taskSvc.Store().GetLatestAttempt(ctx, taskID); err == nil &&
				a != nil && a.RunnerID == "local_terminal" && a.Status == task.AttemptStatusRunning && terminal.SocketExists(a.ID) {
				return true
			}
		}
	}
	active, err := s.terminalManager.TaskExecutionActive(taskID)
	if err != nil {
		return false
	}
	return active
}

// liveTaskProjectSocket resolves a terminal belonging to this task. A shared
// project shell is evidence only when the terminal manager recorded an attach.
func (s *Server) liveTaskProjectSocket(t *task.Task) string {
	if task.IsDedicatedTerminalTitle(t.Title) {
		if projectID := taskProjID(t); projectID != "" && terminal.ProjectSocketExists(projectID, t.ID) {
			return terminal.ProjectSessionKey(projectID, t.ID)
		}
	}
	if key, ok := s.terminalManager.TaskAlias(t.ID); ok && terminal.SocketExists(key) {
		return key
	}
	return ""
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
					if err := s.taskSvc.RenewLocalAttemptLease(ctx, h.AttemptID); err != nil {
						log.Printf("[zombie-reaper] renew lease failed attempt=%s: %v", h.AttemptID, err)
					}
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
					if err := s.taskSvc.RenewLocalAttemptLease(ctx, a.ID); err != nil {
						log.Printf("[zombie-reaper] renew alias lease failed task=%s attempt=%s: %v", taskID, a.ID, err)
					}
				} else if a == nil {
					if a, err := s.taskSvc.Store().GetLatestAttempt(ctx, taskID); err == nil && a != nil && a.RunnerID == "local_terminal" && a.Status == task.AttemptStatusRunning {
						if err := s.taskSvc.RenewLocalAttemptLease(ctx, a.ID); err != nil {
							log.Printf("[zombie-reaper] renew alias lease failed task=%s attempt=%s: %v", taskID, a.ID, err)
						}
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
			if err := s.taskSvc.RenewLocalAttemptLease(ctx, a.ID); err != nil {
				log.Printf("[zombie-reaper] renew dedicated lease failed task=%s attempt=%s: %v", t.ID, a.ID, err)
			}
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
