package server

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

const (
	instaboxAutoscaleCooldown  = 5 * time.Minute
	instaboxAutoscaleIdleAfter = 15 * time.Minute
	instaboxAutoscaleWorkerPct = 85.0
	instaboxAutoscaleMinTasks  = 2
)

type instaboxAutoscaleInput struct {
	MachineState        string
	RunnerBusy          bool
	QueuedOrActiveTasks int
	LocalWorkerPct      float64
}

type instaboxAutoscaleState struct {
	mu         sync.Mutex
	idleSince  time.Time
	lastAction time.Time
}

var instaboxAutoscaler instaboxAutoscaleState

// decideInstaboxAutoscale is a pure policy function for wake-on-demand
// overflow scaling of the configured Instabox runner:
//   - Wake when suspended/stopped and local queue has >= 2 active/queued tasks
//     or local worker cgroup memory >= 85%.
//   - Pause when running, not busy, zero queued/active tasks, and idle >= 15m.
//   - Enforce a 5m cooldown between actions to prevent wake/suspend flapping.
func decideInstaboxAutoscale(in instaboxAutoscaleInput, idleSince, lastAction, now time.Time) (string, time.Time) {
	if in.QueuedOrActiveTasks > 0 || in.RunnerBusy || in.LocalWorkerPct >= instaboxAutoscaleWorkerPct {
		idleSince = time.Time{}
	} else if idleSince.IsZero() {
		idleSince = now
	}

	if !lastAction.IsZero() && now.Sub(lastAction) < instaboxAutoscaleCooldown {
		return "", idleSince
	}

	wantWake := in.QueuedOrActiveTasks >= instaboxAutoscaleMinTasks || in.LocalWorkerPct >= instaboxAutoscaleWorkerPct
	if wantWake && (in.MachineState == "suspended" || in.MachineState == "stopped") {
		return "wake", time.Time{}
	}

	if in.MachineState == "running" && !in.RunnerBusy && in.QueuedOrActiveTasks == 0 && !idleSince.IsZero() && now.Sub(idleSince) >= instaboxAutoscaleIdleAfter {
		return "pause", idleSince
	}
	return "", idleSince
}

// maybeAutoscaleInstaboxRunner wakes the configured Instabox runner on burst
// demand and pauses it after an idle window. Any provider failure is logged and
// ignored so the local runner queue never stalls.
func (s *Server) maybeAutoscaleInstaboxRunner(ctx context.Context, snap servicePressureSnapshot) {
	if s == nil || !s.instaboxLifecycleConfigured() || s.db == nil || s.taskSvc == nil {
		return
	}
	now := time.Now().UTC()

	queuedOrActive := 0
	for _, status := range []string{task.TaskStatusQueued, task.TaskStatusDoing} {
		if items, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: status}); err == nil {
			for _, item := range items {
				if item == nil || task.IsDedicatedTerminalTitle(item.Title) {
					continue
				}
				queuedOrActive++
			}
		}
	}
	var workerPct float64
	if snap.Valid && snap.AgentsMaxLimit > 0 {
		workerPct = float64(snap.AgentsCurrent) * 100 / float64(snap.AgentsMaxLimit)
	}

	instaboxAutoscaler.mu.Lock()
	idleSince := instaboxAutoscaler.idleSince
	lastAction := instaboxAutoscaler.lastAction
	if queuedOrActive > 0 || workerPct >= instaboxAutoscaleWorkerPct {
		idleSince = time.Time{}
	} else if idleSince.IsZero() {
		idleSince = now
	}
	instaboxAutoscaler.idleSince = idleSince
	inCooldown := !lastAction.IsZero() && now.Sub(lastAction) < instaboxAutoscaleCooldown
	wantWake := queuedOrActive >= instaboxAutoscaleMinTasks || workerPct >= instaboxAutoscaleWorkerPct
	wantPauseCheck := queuedOrActive == 0 && !idleSince.IsZero() && now.Sub(idleSince) >= instaboxAutoscaleIdleAfter
	instaboxAutoscaler.mu.Unlock()

	if inCooldown || (!wantWake && !wantPauseCheck) {
		return
	}

	actionCtx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	client, err := s.instaboxLifecycleClient(actionCtx)
	if err != nil {
		return
	}
	path := "/machines/" + s.cfg.InstaboxMachineID
	machine, err := client.machine(actionCtx, path)
	if err != nil || machine.OperationID != "" {
		return
	}

	action, nextIdle := decideInstaboxAutoscale(instaboxAutoscaleInput{
		MachineState:        machine.State,
		QueuedOrActiveTasks: queuedOrActive,
		LocalWorkerPct:      workerPct,
	}, idleSince, lastAction, now)

	instaboxAutoscaler.mu.Lock()
	instaboxAutoscaler.idleSince = nextIdle
	instaboxAutoscaler.mu.Unlock()
	if action == "" {
		return
	}

	err = runner.NewDBStore(s.db).UpdateClaimPause(actionCtx, s.cfg.PreferredCodeRunnerID, func(paused, busy bool) (bool, error) {
		recheck, _ := decideInstaboxAutoscale(instaboxAutoscaleInput{
			MachineState:        machine.State,
			RunnerBusy:          busy,
			QueuedOrActiveTasks: queuedOrActive,
			LocalWorkerPct:      workerPct,
		}, idleSince, lastAction, now)
		if recheck == "" {
			return paused, nil
		}
		return changeInstaboxRunner(actionCtx, client, path, recheck, paused, busy)
	})
	if err != nil {
		log.Printf("instabox autoscale action=%s skipped err=%v", action, err)
		return
	}
	instaboxAutoscaler.mu.Lock()
	instaboxAutoscaler.lastAction = now
	if action == "wake" {
		instaboxAutoscaler.idleSince = time.Time{}
	}
	instaboxAutoscaler.mu.Unlock()
	log.Printf("instabox autoscale action=%s tasks=%d worker_pct=%.1f", action, queuedOrActive, workerPct)
}
