package runner

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/task"
)

type MemoryStore struct {
	mu        sync.Mutex
	runners   map[string]*RunnerInfo
	taskStore task.Store
}

func NewMemoryStore(taskStore task.Store) *MemoryStore {
	return &MemoryStore{
		runners:   make(map[string]*RunnerInfo),
		taskStore: taskStore,
	}
}

func (m *MemoryStore) RegisterOrUpdateHeartbeat(ctx context.Context, info *RunnerInfo) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, exists := m.runners[info.ID]
	now := time.Now().UTC()
	if !exists {
		info.CreatedAt = now
		info.UpdatedAt = now
		if info.LastHeartbeatAt.IsZero() {
			info.LastHeartbeatAt = now
		}
		if info.Status == "" {
			info.Status = StatusIdle
		}
		cp := *info
		m.runners[info.ID] = &cp
		return nil
	}

	existing.RuntimeEvidence = info.RuntimeEvidence
	existing.Hostname = info.Hostname
	existing.Status = info.Status
	if info.LastHeartbeatAt.IsZero() {
		existing.LastHeartbeatAt = now
	} else {
		existing.LastHeartbeatAt = info.LastHeartbeatAt
	}
	existing.CurrentTaskID = info.CurrentTaskID
	existing.CurrentAttemptID = info.CurrentAttemptID
	existing.CPUPercent = info.CPUPercent
	existing.MemoryUsedBytes = info.MemoryUsedBytes
	existing.MemoryTotalBytes = info.MemoryTotalBytes
	existing.DiskUsedBytes = info.DiskUsedBytes
	existing.DiskTotalBytes = info.DiskTotalBytes
	existing.UpdatedAt = now

	return nil
}

func (m *MemoryStore) GetRunner(ctx context.Context, id string) (*RunnerInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, exists := m.runners[id]
	if !exists {
		return nil, ErrRunnerNotFound
	}
	cp := *r
	return &cp, nil
}

func (m *MemoryStore) ListRunners(ctx context.Context) ([]*RunnerInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var list []*RunnerInfo
	now := time.Now().UTC()
	for _, r := range m.runners {
		cp := *r
		// Mark runner as offline if last heartbeat > 30s ago
		if now.Sub(cp.LastHeartbeatAt) > 30*time.Second {
			cp.Status = StatusOffline
		}
		list = append(list, &cp)
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].ID < list[j].ID
	})
	return list, nil
}

// preferredTaskWaitingOnBackoff reports whether the preferred task's latest
// attempt ended on a capacity refusal (exit 75) or a silence death (exit 124
// watchdog stall or adaptive timeout) and no newer attempt is queued yet:
// its next runnable work sits behind a future launch, so lane affinity must
// not hold the lane for it. A preferred task mid-review or mid-transition
// (no terminal attempt, or a queued successor already created) keeps the
// hold exactly as before.
func preferredTaskWaitingOnBackoff(ctx context.Context, store task.Store, taskID string) bool {
	attempts, err := store.ListAttempts(ctx, taskID)
	if err != nil || len(attempts) == 0 {
		return false
	}
	var latest *task.TaskAttempt
	for _, a := range attempts {
		if a.Status == task.AttemptStatusQueued {
			return false
		}
		if latest == nil || a.AttemptNumber > latest.AttemptNumber {
			latest = a
		}
	}
	if latest == nil || latest.ExitCode == nil {
		return false
	}
	if *latest.ExitCode == 75 {
		return true
	}
	return *latest.ExitCode == 124 && (task.ProgressStalledAttempt(latest) ||
		strings.HasPrefix(latest.ErrorMessage, "Execution timed out after adaptive timeout"))
}

func (m *MemoryStore) ClaimNextQueuedAttempt(ctx context.Context, runnerID string, leaseDuration time.Duration, availableLanes ...[]string) (*task.TaskAttempt, *task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()

	// Check if this runner already has a running attempt
	runner, exists := m.runners[runnerID]
	if !exists {
		runner = &RunnerInfo{
			ID:              runnerID,
			Name:            runnerID,
			Status:          StatusIdle,
			LastHeartbeatAt: now,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		m.runners[runnerID] = runner
	}

	tasks, err := m.taskStore.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		return nil, nil, err
	}

	// 1. Calculate active executions per lane for this runner
	activeCodeCount := 0
	activeOpsCount := 0
	activeReadCount := 0

	for _, t := range tasks {
		attempts, err := m.taskStore.ListAttempts(ctx, t.ID)
		if err != nil {
			continue
		}
		tLane := t.ExecutionCategory
		if tLane == "" {
			tLane = task.ExecutionCategoryCode
		}
		// A running read-only observation borrows the task's code category but
		// never writes the repository, so it occupies a reader slot instead.
		observationOnly := false
		if tLane == task.ExecutionCategoryCode {
			observationOnly = taskObservationRunning(ctx, m.taskStore, t.ID)
		}
		for _, a := range attempts {
			if a.RunnerID == runnerID && a.Status == task.AttemptStatusRunning {
				switch {
				case observationOnly:
					activeReadCount++
				case tLane == task.ExecutionCategoryCode:
					activeCodeCount++
				case tLane == task.ExecutionCategoryOps:
					activeOpsCount++
				case tLane == task.ExecutionCategoryReadOnly:
					activeReadCount++
				}
			}
		}
	}

	canClaimCode := activeCodeCount < task.MaxCodeSlots()
	canClaimOps := activeOpsCount == 0
	canClaimRead := activeReadCount < task.MaxObservationSlots()

	// If caller specified availableLanes, filter by that
	if len(availableLanes) > 0 && len(availableLanes[0]) > 0 {
		requested := make(map[string]bool)
		for _, l := range availableLanes[0] {
			requested[task.NormalizeExecutionCategory(l)] = true
		}
		canClaimCode = canClaimCode && requested[task.ExecutionCategoryCode]
		canClaimOps = canClaimOps && requested[task.ExecutionCategoryOps]
		canClaimRead = canClaimRead && requested[task.ExecutionCategoryReadOnly]
	}

	if !canClaimCode && !canClaimOps && !canClaimRead {
		return nil, nil, nil
	}

	// 2. Find the oldest queued attempt matching lane and project lock rules
	var oldestQueued *task.TaskAttempt
	var matchedTask *task.Task

	preferredTaskID, _ := ctx.Value(preferredTaskClaimKey{}).(string)
	grace, _ := ctx.Value(codeClaimGraceKey{}).(codeClaimGrace)
	transport, external := ctx.Value(verificationTransportClaimKey{}).(externalVerification)
	preferredExternalRunner, _ := ctx.Value(preferredExternalRunnerKey{}).(string)

	for _, t := range tasks {
		candidateLane := task.NormalizeExecutionCategory(t.ExecutionCategory)
		if preferredTaskID != "" && t.ID != preferredTaskID {
			if prefT, err := m.taskStore.GetTask(ctx, preferredTaskID); err == nil && prefT != nil {
				prefLane := task.NormalizeExecutionCategory(prefT.ExecutionCategory)
				if prefT.ProjectID == t.ProjectID && prefLane == candidateLane && !isTerminalTaskStatus(prefT.Status) && time.Since(prefT.UpdatedAt) < 15*time.Minute {
					// Full sticky affinity on active task bundle: hold only matching project+lane until preferred task reaches terminal status.
					// A preferred task whose latest attempt died on capacity or
					// silence has no runnable work until its backoff launch
					// fires, so the hold is released: idling beside ready
					// queued work is pure waste (production: a quota failure
					// held the lane for the full 15 minutes). The DB store
					// expresses the same exemption through its future launch
					// row; this store has no launch rows, so the terminal
					// attempt outcome is the signal.
					if !preferredTaskWaitingOnBackoff(ctx, m.taskStore, prefT.ID) {
						continue
					}
				}
			}
		}

		switch candidateLane {
		case task.ExecutionCategoryCode:
			if !canClaimCode {
				continue
			}
		case task.ExecutionCategoryOps:
			if !canClaimOps {
				continue
			}
		case task.ExecutionCategoryReadOnly:
			if !canClaimRead {
				continue
			}
		}

		// External runners (e.g. InstaBox) are scoped to their configured project
		// and writable code tasks (transferable verifications are handled by the DB store).
		if external {
			if transport.projectID != "" && t.ProjectID != transport.projectID {
				continue
			}
			if candidateLane != task.ExecutionCategoryCode {
				continue
			}
		}

		// Project Concurrency Lock separation:
		// - Git deployment lock: serializes code tasks
		// - Operational lock: serializes ops tasks
		// - Shared reader pool: permits concurrent readonly tasks
		// - Schema migration: exclusive barrier blocking all lanes
		if t.ProjectID != "" {
			projectBusy := false
			isCandidateMigration := task.IsTaskSchemaMigration(t)

			for _, otherTask := range tasks {
				if task.IsDedicatedTerminalTitle(otherTask.Title) {
					continue
				}
				if otherTask.ID != t.ID && (otherTask.ProjectID == t.ProjectID || containsString(otherTask.ProjectIDs, t.ProjectID)) {
					isOtherActive := false
					if otherTask.Status == task.TaskStatusDoing || otherTask.Status == "working" {
						isOtherActive = true
					} else if !isTerminalTaskStatus(otherTask.Status) && otherTask.Status != task.TaskStatusBacklog && otherTask.Status != "todo" && otherTask.Status != task.TaskStatusQueued && time.Since(otherTask.UpdatedAt) < 15*time.Minute {
						// Full task affinity: in-progress tasks retain lock across review and staging until terminal status
						isOtherActive = true
					} else {
						otherAttempts, _ := m.taskStore.ListAttempts(ctx, otherTask.ID)
						for _, oa := range otherAttempts {
							if oa.Status == task.AttemptStatusRunning {
								isOtherActive = true
								break
							}
						}
					}
					if !isOtherActive && candidateLane == task.ExecutionCategoryCode && task.WorkflowPrecedes(otherTask, t) {
						attempts, attemptErr := m.taskStore.ListAttempts(ctx, otherTask.ID)
						events, eventErr := m.taskStore.ListActivities(ctx, otherTask.ID)
						if attemptErr != nil {
							return nil, nil, attemptErr
						}
						if eventErr != nil {
							return nil, nil, eventErr
						}
						isOtherActive = task.WorkflowHandoffPending(otherTask, attempts, events, time.Now().UTC())
					}
					if !isOtherActive {
						continue
					}

					otherLane := otherTask.ExecutionCategory
					if otherLane == "" {
						otherLane = task.ExecutionCategoryCode
					}

					// Active schema migration blocks ALL lanes
					if task.IsTaskSchemaMigration(otherTask) {
						projectBusy = true
						break
					}

					// If candidate is schema migration, any active task blocks it
					if isCandidateMigration {
						projectBusy = true
						break
					}

					// External runners (e.g. InstaBox) run in isolated remote workspaces on
					// their own task branch, so they may code concurrently with local code
					// tasks unless a schema migration (checked above) is active.
					if candidateLane == task.ExecutionCategoryCode && otherLane == task.ExecutionCategoryCode && external {
						continue
					}
					// Symmetrically, an active code attempt owned by the preferred external
					// runner does not block the local runner from claiming another code task
					// unless a schema migration (checked above) or native-release intent is active.
					if candidateLane == task.ExecutionCategoryCode && otherLane == task.ExecutionCategoryCode && !external && preferredExternalRunner != "" {
						otherAttempts, err := m.taskStore.ListAttempts(ctx, otherTask.ID)
						if err != nil {
							return nil, nil, err
						}
						hasRunning := false
						onlyPreferredExternal := true
						reader, hasLaunchStore := m.taskStore.(task.AttemptLaunchStore)
						for _, oa := range otherAttempts {
							if oa.Status == task.AttemptStatusRunning {
								hasRunning = true
								if oa.RunnerID != preferredExternalRunner {
									onlyPreferredExternal = false
									break
								}
								if hasLaunchStore {
									launch, lerr := reader.LaunchForAttempt(ctx, oa.ID)
									if lerr != nil {
										return nil, nil, lerr
									}
									if launch != nil && strings.Contains(launch.Revision, "Cuan native-release intent") {
										onlyPreferredExternal = false
										break
									}
								}
							}
						}
						candidateIsNativeRelease := false
						if hasRunning && onlyPreferredExternal && hasLaunchStore {
							candAttempts, err := m.taskStore.ListAttempts(ctx, t.ID)
							if err != nil {
								return nil, nil, err
							}
							for _, ca := range candAttempts {
								if ca.Status == task.AttemptStatusQueued {
									launch, lerr := reader.LaunchForAttempt(ctx, ca.ID)
									if lerr != nil {
										return nil, nil, lerr
									}
									if launch != nil && strings.Contains(launch.Revision, "Cuan native-release intent") {
										candidateIsNativeRelease = true
										break
									}
								}
							}
						}
						if hasRunning && onlyPreferredExternal && !candidateIsNativeRelease {
							continue
						}
					}
					// Git deployment lock: code tasks cannot run concurrently with
					// another code task that writes the repository. A read-only
					// observation lends the lane back instead of holding it, and also
					// never waits behind an implementation lock of its own.
					candidateObservation := false
					if candidateAttempts, err := m.taskStore.ListAttempts(ctx, t.ID); err == nil {
						for _, a := range candidateAttempts {
							if a.Status == task.AttemptStatusQueued && attemptReadOnly(ctx, m.taskStore, a.ID) {
								candidateObservation = true
								break
							}
						}
					}
					if !candidateObservation && candidateLane == task.ExecutionCategoryCode && otherLane == task.ExecutionCategoryCode && !taskObservationRunning(ctx, m.taskStore, otherTask.ID) && task.MaxCodeSlots() <= 1 {
						projectBusy = true
						break
					}

					// Operational lock: ops tasks cannot run concurrently with other ops tasks
					if candidateLane == task.ExecutionCategoryOps && otherLane == task.ExecutionCategoryOps {
						projectBusy = true
						break
					}
				}
			}
			if projectBusy {
				continue
			}
		}

		attempts, err := m.taskStore.ListAttempts(ctx, t.ID)
		if err != nil {
			continue
		}
		for _, a := range attempts {
			if a.Status == task.AttemptStatusQueued {
				nativeRelease := false
				if reader, ok := m.taskStore.(task.AttemptLaunchStore); ok {
					launch, err := reader.LaunchForAttempt(ctx, a.ID)
					if err != nil {
						return nil, nil, err
					}
					if external && launch != nil && task.ReadOnlyLaunchRevision(launch.Revision) {
						proof, err := task.VerificationIntentForLaunch(t, launch)
						if !transport.supported || t.ProjectID != transport.projectID || err != nil || proof == nil ||
							!proof.IsolatedWorkspace || proof.FinalizeAttemptID != "" || proof.RecoveryCause == "snapshot_unavailable" {
							continue
						}
					}
					if launch != nil && strings.Contains(launch.Revision, "Cuan native-release intent") {
						nativeRelease = true
						if ctx.Value(nativeReleaseClaimKey{}) != true {
							continue
						}
						_, err := task.NativeReleaseIntentForLaunch(t, launch)
						if err != nil {
							return nil, nil, err
						}
					}
				}
				if grace.project != "" && t.ProjectID == grace.project && candidateLane == task.ExecutionCategoryCode &&
					a.AttemptNumber <= 1 && a.CreatedAt.After(grace.cutoff) && !nativeRelease && !attemptReadOnly(ctx, m.taskStore, a.ID) {
					continue
				}
				if ctx.Value(verificationFinalizationClaimKey{}) != true || ctx.Value(dependencyPreparationClaimKey{}) != true || ctx.Value(managedPHPClaimKey{}) != true {
					proof, err := task.VerificationIntentForAttempt(ctx, m.taskStore, t, a.ID)
					if err != nil {
						return nil, nil, err
					}
					if proof != nil && ((proof.FinalizeAttemptID != "" && ctx.Value(verificationFinalizationClaimKey{}) != true) || (proof.RecoveryCause == "php_preparation" && ctx.Value(dependencyPreparationClaimKey{}) != true) || (proof.RecoveryCause == task.VerificationPHPRecoveryCause && ctx.Value(managedPHPClaimKey{}) != true)) {
						continue
					}
				}
				if ctx.Value(liveInspectionClaimKey{}) != true || ctx.Value(liveInspectionRecoveryClaimKey{}) != true || ctx.Value(currentOutcomeClaimKey{}) != true || ctx.Value(evidenceRevalidationClaimKey{}) != true {
					proof, err := task.LiveInspectionForAttempt(ctx, m.taskStore, t, a.ID)
					if err != nil {
						return nil, nil, err
					}
					if proof != nil && (ctx.Value(liveInspectionClaimKey{}) != true || (proof.PreviousAttemptID != "" && ctx.Value(liveInspectionRecoveryClaimKey{}) != true) || (proof.Purpose == task.CurrentOutcomeInspection && ctx.Value(currentOutcomeClaimKey{}) != true) || (proof.RevalidationKind == task.EvidenceRevalidation && ctx.Value(evidenceRevalidationClaimKey{}) != true)) {
						continue
					}
				}

				isBetterCandidate := false
				if oldestQueued == nil {
					isBetterCandidate = true
				} else {
					aIsPreferred := preferredTaskID != "" && a.TaskID == preferredTaskID
					bestIsPreferred := preferredTaskID != "" && oldestQueued.TaskID == preferredTaskID
					if aIsPreferred && !bestIsPreferred {
						isBetterCandidate = true
					} else if !aIsPreferred && bestIsPreferred {
						isBetterCandidate = false
					} else if QueueOrderTime(a.CreatedAt, a.AttemptNumber).Before(QueueOrderTime(oldestQueued.CreatedAt, oldestQueued.AttemptNumber)) {
						// A continuation gets a bounded head start, not an absolute
						// priority, so compare the instant each attempt competes on.
						isBetterCandidate = true
					}
				}

				if isBetterCandidate {
					oldestQueued = a
					matchedTask = t
				}
			}
		}
	}

	if oldestQueued == nil {
		return nil, nil, nil
	}

	var revision string
	if launches, ok := m.taskStore.(task.AttemptLaunchStore); ok {
		launch, err := launches.LaunchForAttempt(ctx, oldestQueued.ID)
		if err != nil {
			return nil, nil, err
		}
		if launch != nil {
			revision = launch.Revision
		}
	}
	// Atomically claim the attempt
	leaseExpires := now.Add(leaseDuration)
	oldestQueued.Status = task.AttemptStatusRunning
	oldestQueued.RunnerID = runnerID
	oldestQueued.StartedAt = &now
	oldestQueued.LeaseExpiresAt = &leaseExpires
	deadline := claimExecutionDeadline(matchedTask, oldestQueued, now, revision)
	oldestQueued.ExecutionDeadline = &deadline

	if err := m.taskStore.UpdateAttempt(ctx, oldestQueued); err != nil {
		return nil, nil, err
	}

	// Update task status to doing
	matchedTask.Status = task.TaskStatusDoing
	matchedTask.UpdatedAt = now
	_ = m.taskStore.UpdateTask(ctx, matchedTask)

	// Update runner status to busy
	runner.Status = StatusBusy
	runner.CurrentTaskID = matchedTask.ID
	runner.CurrentAttemptID = oldestQueued.ID
	runner.UpdatedAt = now

	// Log activity
	act := &task.TaskActivity{
		ID:           fmt.Sprintf("act_%d", time.Now().UnixNano()),
		TaskID:       matchedTask.ID,
		AttemptID:    &oldestQueued.ID,
		ActivityType: task.ActivityTypeAttempt,
		Author:       runnerID,
		OldStatus:    task.AttemptStatusQueued,
		NewStatus:    task.AttemptStatusRunning,
		Message:      fmt.Sprintf("Attempt %s diklaim secara eksklusif oleh %s.", oldestQueued.ID, runnerID),
		CreatedAt:    now,
	}
	_ = m.taskStore.CreateActivity(ctx, act)

	return oldestQueued, matchedTask, nil
}

func (m *MemoryStore) RenewLease(ctx context.Context, attemptID, runnerID string, leaseDuration time.Duration) (bool, error) {
	canceled, _, err := m.RenewLeaseWithActivity(ctx, attemptID, runnerID, leaseDuration, false, 0, 0)
	return canceled, err
}

func (m *MemoryStore) RenewLeaseWithActivity(ctx context.Context, attemptID, runnerID string, leaseDuration time.Duration, activeProgress bool, deadlineExtension, maxCeiling time.Duration) (bool, *time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	att, err := m.taskStore.GetAttempt(ctx, attemptID)
	if err != nil {
		return false, nil, err
	}

	now := time.Now().UTC()
	if att.RunnerID != runnerID || att.Status != task.AttemptStatusRunning || (att.LeaseExpiresAt != nil && !att.LeaseExpiresAt.After(now)) {
		return false, nil, task.ErrAttemptFinal
	}
	if att.CancelRequested || att.Status == task.AttemptStatusCanceled {
		return true, nil, nil
	}

	leaseExpires := now.Add(leaseDuration)
	att.LeaseExpiresAt = &leaseExpires

	var extended *time.Time
	if activeProgress && deadlineExtension > 0 {
		anchor := att.CreatedAt
		if att.StartedAt != nil && !att.StartedAt.IsZero() {
			anchor = *att.StartedAt
		}
		if anchor.IsZero() {
			anchor = now
		}
		candidate := now.Add(deadlineExtension)
		if maxCeiling > 0 {
			hardCap := anchor.Add(maxCeiling)
			if att.ExecutionDeadline != nil && att.ExecutionDeadline.After(hardCap) {
				hardCap = *att.ExecutionDeadline
			}
			if candidate.After(hardCap) {
				candidate = hardCap
			}
		}
		if att.ExecutionDeadline == nil || candidate.After(*att.ExecutionDeadline) {
			att.ExecutionDeadline = &candidate
			cp := candidate
			extended = &cp
		}
	}

	if err := m.taskStore.UpdateAttempt(ctx, att); err != nil {
		return false, nil, err
	}

	if r, exists := m.runners[runnerID]; exists {
		r.LastHeartbeatAt = now
		r.UpdatedAt = now
	}

	return false, extended, nil
}

func (m *MemoryStore) MarkInterruptedLeases(ctx context.Context) ([]*task.TaskAttempt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	var interrupted []*task.TaskAttempt

	tasks, err := m.taskStore.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		return nil, err
	}

	for _, t := range tasks {
		attempts, err := m.taskStore.ListAttempts(ctx, t.ID)
		if err != nil {
			continue
		}
		for _, a := range attempts {
			if a.Status == task.AttemptStatusRunning && a.LeaseExpiresAt != nil && a.LeaseExpiresAt.Before(now) {
				if t.Status == task.TaskStatusDone {
					if retire, ok := m.taskStore.(task.AcceptedAttemptRetirer); ok {
						retired, err := retire.RetireExpiredAcceptedAttempt(ctx, a.ID, a.RunnerID)
						if err != nil {
							return nil, err
						}
						if retired {
							a.Status = task.AttemptStatusInterrupted
							a.ErrorMessage = task.AcceptedTaskLeaseCleanup
							a.FinishedAt = &now
							a.InterruptedAt = &now
							interrupted = append(interrupted, a)
						}
					}
					continue
				}
				// Expired lease! Mark interrupted and recoverable
				a.Status = task.AttemptStatusInterrupted
				a.FinishedAt = &now
				a.InterruptedAt = &now
				exitErr := 137
				a.ExitCode = &exitErr
				a.ErrorMessage = "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun."

				expected := t.UpdatedAt
				nextStatus := task.TaskStatusBlocked
				if ls, ok := m.taskStore.(task.LaunchStore); ok {
					if latestLaunch, lErr := ls.LatestLaunch(ctx, t.ID); lErr == nil && latestLaunch != nil && latestLaunch.State == "queued" && latestLaunch.InstructionsHash == task.LaunchInstructionsHash(t.Instructions) {
						nextStatus = task.TaskStatusQueued
					}
				}
				t.Status = nextStatus
				t.UpdatedAt = now
				completion, ok := m.taskStore.(task.CompletionStore)
				if !ok {
					continue
				}
				if err := completion.CompleteExecution(ctx, a, t, nil, expected, a.RunnerID, false); err != nil {
					continue
				}

				if ls, ok := m.taskStore.(task.LaunchStore); ok {
					_ = ls.StopActiveLaunches(ctx, t.ID, "stopped")
				}

				// Update runner
				if r, exists := m.runners[a.RunnerID]; exists && r.CurrentAttemptID == a.ID {
					r.Status = StatusOffline
					r.CurrentAttemptID = ""
					r.CurrentTaskID = ""
					r.UpdatedAt = now
				}

				// Log activity
				act := &task.TaskActivity{
					ID:           fmt.Sprintf("act_%d", time.Now().UnixNano()),
					TaskID:       t.ID,
					AttemptID:    &a.ID,
					ActivityType: task.ActivityTypeInterrupted,
					Author:       "system",
					OldStatus:    task.AttemptStatusRunning,
					NewStatus:    task.AttemptStatusInterrupted,
					Message:      fmt.Sprintf("Attempt %s interrupted (lease expired). Task is in status '%s' and can be retried explicitly.", a.ID, t.Status),
					CreatedAt:    now,
				}
				_ = m.taskStore.CreateActivity(ctx, act)

				interrupted = append(interrupted, a)
			}
		}
	}

	return interrupted, nil
}

func containsString(slice []string, val string) bool {
	for _, item := range slice {
		if item == val {
			return true
		}
	}
	return false
}

func isTerminalTaskStatus(status string) bool {
	switch status {
	case string(task.TaskStatusDone),
		string(task.TaskStatusCancelled), "canceled",
		"failed",
		string(task.TaskStatusBlocked):
		return true
	default:
		return false
	}
}

func (m *MemoryStore) ReleaseAssignment(_ context.Context, runnerID, attemptID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runners[runnerID]; ok && r.CurrentAttemptID == attemptID {
		r.Status = StatusIdle
		r.CurrentTaskID = ""
		r.CurrentAttemptID = ""
		r.UpdatedAt = time.Now().UTC()
	}
	return nil
}
