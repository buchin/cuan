package server

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const managedInboxTaskInstructionsPrefix = "Cuan managed delegation v1.\n"

func (s *Server) watchdogTaskStatusReferences(ctx context.Context, status string) ([]task.TaskStatusReference, error) {
	if s == nil || s.taskSvc == nil {
		return nil, nil
	}
	if reader, ok := s.taskSvc.Store().(task.TaskStatusReader); ok {
		return reader.TaskStatusReferences(ctx, status, managedInboxTaskInstructionsPrefix)
	}
	items, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: status})
	if err != nil {
		return nil, err
	}
	refs := make([]task.TaskStatusReference, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		refs = append(refs, task.TaskStatusReference{
			ID:                item.ID,
			SourceRoomID:      item.SourceRoomID,
			ManagedDelegation: strings.HasPrefix(item.Instructions, managedInboxTaskInstructionsPrefix),
		})
	}
	return refs, nil
}

var (
	watchdogAlertMu      sync.Mutex
	lastStorageAlertTime time.Time
	lastPlatformBugCheck time.Time
	lastIdleGitSync      time.Time
	watchdogTaskCooldown = make(map[string]time.Time)
)

// launchStillActive reports whether a launch genuinely blocks new work.
// A queued launch carrying a SafeError is a deferred candidate the launcher
// already refused to start (for example "already has an active attempt");
// the claimer will never run it for a blocked task (blocked tasks are
// excluded from claim candidates), yet treating it as active parked the
// task forever behind every watchdog gate (production: a routine task
// blocked for hours behind its own stale queued candidate). An expired
// queued launch is likewise dead: the claimer requires expires_at > now.
func launchStillActive(l *task.TaskLaunch) bool {
	if l == nil {
		return false
	}
	switch l.State {
	case "claimed", "started":
		return true
	case "queued":
		return l.SafeError == "" && l.ExpiresAt.After(time.Now())
	default:
		return false
	}
}

// watchdogDiagnosticActivity records why the watchdog skipped or refused a
// task. The per-task loop historically continued silently at several gates
// (missing attempt map entry, request lookup failure, unresolved root
// authorization, suppressed card), which made production parks invisible:
// the task sat blocked for hours with no assessment, no launch and no card
// and no diagnosable trace. Recording the gate as a task activity keeps one
// durable, owner-auditable line per (task, attempt, code); later cycles find
// it and stay quiet.
const watchdogDiagnosticActivity = "watchdog_diagnostic"

func (s *Server) recordWatchdogDiagnostic(ctx context.Context, taskID, attemptID, code string) {
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil || taskID == "" || code == "" {
		return
	}
	activities, err := s.taskSvc.Store().ListActivities(ctx, taskID)
	if err != nil {
		return
	}
	for _, a := range activities {
		if a == nil || a.ActivityType != watchdogDiagnosticActivity {
			continue
		}
		if a.Message == code && (attemptID == "" || (a.AttemptID != nil && *a.AttemptID == attemptID)) {
			return
		}
	}
	var attemptRef *string
	if attemptID != "" {
		attemptRef = &attemptID
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           taskActivityID("watchdog-diagnostic", taskID, attemptID, code),
		TaskID:       taskID,
		AttemptID:    attemptRef,
		ActivityType: watchdogDiagnosticActivity,
		Author:       "watchdog",
		Message:      code,
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		log.Printf("[watchdog] task=%s code=%s record diagnostic failed: %v", taskID, code, err)
	}
}

// StartProactiveWatchdog starts a periodic background watchdog daemon to proactively
// monitor disk pressure, background task queue health, and perform autonomous self-healing.
func (s *Server) StartProactiveWatchdog(ctx context.Context) {
	go func() {
		// Run first inspection cycle immediately upon startup
		s.RunProactiveWatchdogCycle(ctx)

		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.RunProactiveWatchdogCycle(ctx)
			}
		}
	}()
}

// RunProactiveWatchdogCycle performs one inspection and self-healing sweep:
// 1. Proactive Disk Health: check free space; request automatic maintenance if > 85% full.
// 2. Autonomous Task Self-Healing: sweep blocked inbox tasks and recover unstarted or missing-workspace launches.
// 3. Queue Saturation Check: kick pending task launches to ensure no tasks linger in queue.
func (s *Server) RunProactiveWatchdogCycle(ctx context.Context) {
	if s.inboxStopping.Load() {
		return
	}

	// The chat worker does not start the scheduler. Let the API process own
	// disk checks and maintenance requests so a worker cannot claim the shared
	// watchdog lease and send a request to a scheduler that will never run.
	if s.ownsStorageMaintenanceScheduler() {
		// 1. Disk Health & Proactive Prune
		storagePath := "/"
		if s.cfg != nil && s.cfg.WorkspacesDir != "" {
			storagePath = s.cfg.WorkspacesDir
		}
		s.withStorageWatchdogLease(ctx, storagePath, func() {
			telemetry := s.getServerTelemetry(ctx, storagePath)
			if telemetry.DiskWarning || telemetry.DiskUsedPercent > 85.0 {
				log.Printf("[Watchdog] Proactive maintenance requested: disk space at %.1f%% used (%s free)",
					telemetry.DiskUsedPercent, formatBytes(telemetry.DiskFreeBytes))
				if taskStorageCritical(telemetry) {
					_ = s.scheduler.Request(storageMaintenanceJob, 10*time.Second)
				} else {
					s.requestStorageMaintenanceForPressure(telemetry)
				}
				s.checkProactiveStorageAlert(ctx, telemetry)
			}
		})
	}

	// 1b. Service Health: memory pressure, cgroup throttling and database
	// responsiveness. This is the signal that predicted the outage, when
	// /healthz stayed green while /readyz timed out.
	if s.projectStudioRepo != nil {
		snap, latency, dbErr := s.sampleServiceHealth(ctx)
		s.checkServiceHealthAlert(ctx, snap, latency, dbErr)
		s.maybeAutoscaleInstaboxRunner(ctx, snap)
	}

	// 2. Autonomous Self-Healing for Stuck/Blocked/Review Inbox Tasks & Queued Requests Sweeper (Heartbeat)
	if s.taskSvc != nil && s.projectStudioRepo != nil && s.executesInbox() {
		// Share the lifecycle dispatcher's reconcile throttle. Both this watchdog
		// and kickInboxTaskUpdates run on a 30s cadence at different phase
		// offsets; without a shared gate they each ran a full 7-11s delivery scan
		// every 30s (two per window, ~44% of a core on a two-core host). Whoever
		// claims the interval first does the one scan the safety net needs.
		if s.inboxReconcileDue(time.Now().Unix()) {
			s.deliverInboxTaskUpdates(ctx)
		}
		s.heartbeatSweepQueuedInboxRequests(ctx)
		s.reconcileVerifiedPublicationTasks(ctx)
		s.sweepReleaseReEvaluations(ctx)
		s.sweepDeferredVerificationAdmissions(ctx)
		s.orchestrateBlockedInboxTasks(ctx)
		s.orchestrateOwnerLaunchedInterruptions(ctx)
		s.autoResolveCompletedConversations(ctx)
		s.checkPlatformBugWatchdog(ctx)
	}

	// 3. Ensure queue launches are drained and orphan launches reconciled
	if s.taskSvc != nil {
		if err := s.taskSvc.ReconcileOrphanLaunches(ctx, time.Now().UTC(), s.isTaskActiveOnHost); err != nil {
			log.Printf("[watchdog] reconcile orphan launches failed: %v", err)
		}
	}
	s.evaluateIdleRunnerQueues(ctx)
	s.kickTaskLaunches()

	// 4. Background Watchdog Git Sync saat Idle:
	// Memeriksa origin/dev secara berkala saat tidak ada runner yang aktif (lock bebas)
	// dan dev lokal bersih, lalu menyelaraskan commit secara hening.
	s.syncIdleProjectsGit(ctx)

	// 5. Deployment Lane Queue Drain:
	// Memproses antrean deployment yang tertunda (queued) saat idle dan memulihkan build yang macet.
	s.drainQueuedProjectDeployments(ctx)
}

func (s *Server) ownsStorageMaintenanceScheduler() bool {
	return s != nil && s.scheduler != nil && (s.cfg == nil || s.cfg.InboxExecutionRole != "worker")
}

const storageMaintenancePressureThreshold = 16 * 1024 * 1024 * 1024
const storageMaintenancePressureInterval = 5 * time.Minute

// requestStorageMaintenanceForPressure shortens the maintenance cadence below
// the free-space reserve, before the host approaches its smaller task-admission
// floor. It still coalesces requests through the single registered worker.
func (s *Server) requestStorageMaintenanceForPressure(resources ServerTelemetry) {
	if s.scheduler == nil {
		return
	}
	interval := storageMaintenanceInterval
	if resources.DiskTotalBytes > 0 && resources.DiskFreeBytes < storageMaintenancePressureThreshold {
		interval = storageMaintenancePressureInterval
	}
	_ = s.scheduler.RequestAfterLastRun(storageMaintenanceJob, 10*time.Second, interval)
}

func storageWatchdogLeaseKey(host, storagePath string) string {
	if storagePath == "" {
		storagePath = "/"
	}
	if absolute, err := filepath.Abs(storagePath); err == nil {
		storagePath = absolute
	}
	return "cuan:storage-watchdog:" + host + ":" + filepath.Clean(storagePath)
}

const storageWatchdogLeaseCooldown = 31 * time.Second

// withStorageWatchdogLease keeps the per-host disk scan and maintenance request
// to one server process per watchdog interval while allowing other hosts with
// their own storage to inspect their local paths independently.
func (s *Server) withStorageWatchdogLease(ctx context.Context, storagePath string, run func()) bool {
	return s.withStorageWatchdogLeaseFor(ctx, storagePath, storageWatchdogLeaseCooldown, run)
}

func (s *Server) withStorageWatchdogLeaseFor(ctx context.Context, storagePath string, cooldown time.Duration, run func()) bool {
	if run == nil {
		return false
	}
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown-host"
	}
	release, ok := s.acquireWatchdogLease(ctx, storageWatchdogLeaseKey(host, storagePath))
	if !ok {
		return false
	}
	keepUntilCooldown := false
	defer func() {
		if !keepUntilCooldown {
			release()
		}
	}()
	run()
	if cooldown > 0 {
		keepUntilCooldown = true
		time.AfterFunc(cooldown, release)
	}
	return true
}

// syncIdleProjectsGit checks origin/dev (or default branch) periodically when no
// runner is active (lock free) and working tree is clean, silently fast-forwarding local commits.
func (s *Server) syncIdleProjectsGit(ctx context.Context) {
	if s.projectSvc == nil {
		return
	}

	watchdogAlertMu.Lock()
	if time.Since(lastIdleGitSync) < 3*time.Minute {
		watchdogAlertMu.Unlock()
		return
	}
	lastIdleGitSync = time.Now().UTC()
	watchdogAlertMu.Unlock()

	// 1. Invariant check: only sync when no runner is actively executing
	if s.taskSvc != nil {
		if reader, ok := s.taskSvc.Store().(task.TaskStatusReader); ok {
			if hasDoing, err := reader.HasTasksByStatus(ctx, task.TaskStatusDoing); err != nil || hasDoing {
				return
			}
		} else if doingTasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusDoing}); err == nil && len(doingTasks) > 0 {
			return
		}
	}

	projects, err := s.projectSvc.Store().ListProjectsFiltered(ctx, project.ArchivedFilterActive)
	if err != nil || len(projects) == 0 {
		return
	}

	for _, p := range projects {
		if p == nil || p.RepoURL == "" || p.LocalPath == "" || p.IsArchived {
			continue
		}

		// 2. Safe check: directory must exist and contain git metadata
		gitDir := filepath.Join(p.LocalPath, ".git")
		if fi, err := os.Stat(gitDir); err != nil || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			continue
		}

		// 3. Acquire verification lease non-blockingly (lock bebas)
		lease, err := git.TryAcquireVerificationLease(ctx, p.LocalPath)
		if err != nil {
			// Lock is busy (held by runner/verifier/task) or unavailable; skip silently
			continue
		}

		// 4. Preflight sync silently (safe fallback non-blocking on network / dirty working tree)
		_ = s.projectSvc.PreflightSyncStoredProject(ctx, p)
		_ = lease.Close()
	}
}

// heartbeatSweepQueuedInboxRequests ensures rooms with queued inbox requests
// are promptly woken up and dispatched (PaperclipAI Heartbeat pattern).
func (s *Server) heartbeatSweepQueuedInboxRequests(ctx context.Context) {
	if !s.executesInbox() || s.projectStudioRepo == nil {
		return
	}
	if dispatch, ok := s.projectStudioRepo.(db.InboxDispatchRepository); ok {
		rooms, err := dispatch.ListInboxDispatchRooms(ctx, time.Now().UTC())
		if err == nil {
			for _, roomID := range rooms {
				if ctx.Err() != nil {
					return
				}
				s.kickInboxRoom(roomID)
			}
		}
	}
}

// orchestrateOwnerLaunchedInterruptions resumes owner-launched work (scheduled
// routines, direct owner runs) whose attempt the platform interrupted. That work
// has no Inbox message for the launch path to revalidate, so it never enters
// orchestrateBlockedInboxTasks. Without this pass a stalled routine task would
// stay blocked forever and its routine would never create the next instance.
//
// It likewise drives owner-launched tasks parked in review: the managed
// watchdog loop skips them (no delegation prefix) and the completion funnel
// defers to a settled visual verdict, so a review task whose saved verdict no
// longer settles against the current evidence (acceptance bookkeeping changed
// the digest after the verdict was saved) had no actor at all — production
// flipped a routine audit task done -> review via the visual audit and it
// stranded there across releases. Queueing the review is authorized by the
// same recorded launch lineage the queue synthesizes its origin from.
//
// The resume is authorized by the launch Cuan itself recorded (same owner, room,
// project and instruction scope); no consent is invented. An active launch or
// attempt is never duplicated. Transient admission failures (busy lane, provider
// capacity) are retried on the next cycle with a short per-task cooldown.
func (s *Server) orchestrateOwnerLaunchedInterruptions(ctx context.Context) {
	if s.taskSvc == nil || !s.executesInbox() {
		return
	}
	blocked, err := s.watchdogTaskStatusReferences(ctx, task.TaskStatusBlocked)
	if err != nil {
		return
	}
	review, err := s.watchdogTaskStatusReferences(ctx, task.TaskStatusReview)
	if err != nil {
		return
	}
	candidates := append(blocked, review...)
	if len(candidates) == 0 {
		return
	}
	for _, item := range candidates {
		if item.ID == "" || item.SourceRoomID == "" {
			continue
		}
		// Inbox delegations have an owner message and are handled by the Inbox
		// watchdog, which can revalidate it.
		if item.ManagedDelegation {
			continue
		}
		watchdogAlertMu.Lock()
		cooldown, inCooldown := watchdogTaskCooldown[item.ID]
		watchdogAlertMu.Unlock()
		if inCooldown && time.Now().Before(cooldown) {
			continue
		}
		detail, dErr := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if dErr != nil || detail == nil || detail.LatestAttempt == nil {
			code := "detail_missing"
			if dErr != nil {
				code = "detail_error:" + dErr.Error()
			}
			s.recordWatchdogDiagnostic(ctx, item.ID, "", code)
			continue
		}
		latest := detail.LatestAttempt
		if latest.Status == task.AttemptStatusRunning || latest.Status == task.AttemptStatusQueued || latest.CancelRequested || latest.CanceledAt != nil {
			continue
		}
		// An owner-launched task whose native_release succeeded with healthy
		// deployment receipt and complete DoD closes deterministically without
		// an extra LLM review call or waiting for a nonexistent Inbox message.
		if latest.Kind == "native_release" && latest.Status == task.AttemptStatusSucceeded && s.tryDeterministicNativeReleaseCompletion(ctx, detail) {
			watchdogAlertMu.Lock()
			delete(watchdogTaskCooldown, item.ID)
			watchdogAlertMu.Unlock()
			log.Printf("[Watchdog AI Orchestrator] Deterministically completed owner-launched native_release task %s", detail.ID)
			continue
		}
		// An owner-launched task with a settled pending-publication verdict and
		// a valid native release handoff must advance directly to publication
		// instead of parking in review or blocked waiting for a nonexistent
		// Inbox message.
		if latest.Status == task.AttemptStatusSucceeded {
			if launch, lErr := s.taskSvc.LatestLaunch(ctx, item.ID); lErr == nil && launch != nil && launchStillActive(launch) {
				continue
			}
			if assessment, found := reviewAssessment(detail, ""); found &&
				(pendingPublicationFromAssessment(assessment) || (assessment.SourceReview == "pass" && (assessment.RemainingWork == "publication" || assessment.RemainingWork == "none"))) &&
				!s.visualAcceptancePending(ctx, detail) {
				var requests []db.InboxRequest
				if repo, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
					requests, _ = repo.ListInboxRequests(ctx, detail.SourceRoomID)
				}
				if s.recoverNativeReleaseHandoff(ctx, detail, requests) {
					s.kickTaskLaunches()
					watchdogAlertMu.Lock()
					delete(watchdogTaskCooldown, item.ID)
					watchdogAlertMu.Unlock()
					log.Printf("[Watchdog AI Orchestrator] Autonomously recovered native release handoff for owner-launched task %s", detail.ID)
					continue
				}
			}
		}
		if detail.Status == task.TaskStatusReview {
			// A settled verdict leaves the task to the completion funnel and
			// the release sweeps, which own acceptance. Without one, nobody
			// else ever reviews owner-launched work parked in review.
			if reviewAssessmentSettled(detail) {
				continue
			}
			if s.queueInboxTaskReviewWithRelease(ctx, detail, s.activePlatformRelease()) {
				log.Printf("[Watchdog AI Orchestrator] Autonomously queued review evaluation for owner-launched review task %s (attempt=%s)", detail.ID, latest.Status)
			}
			watchdogAlertMu.Lock()
			watchdogTaskCooldown[item.ID] = time.Now().Add(30 * time.Second)
			watchdogAlertMu.Unlock()
			continue
		}
		if !interruptedInboxTaskCanResume(detail) && !providerLimitedInboxTaskCanResume(detail) {
			s.recordWatchdogDiagnostic(ctx, item.ID, latest.ID, "owner_launched_not_resumable")
			continue
		}
		if latest.Status == task.AttemptStatusRunning || latest.Status == task.AttemptStatusQueued || latest.CancelRequested || latest.CanceledAt != nil {
			continue
		}
		launch, lErr := s.taskSvc.LatestLaunch(ctx, item.ID)
		if lErr != nil || launch == nil || launch.OwnerID == "" {
			s.recordWatchdogDiagnostic(ctx, item.ID, latest.ID, "owner_launched_launch_missing")
			continue
		}
		if launchStillActive(launch) {
			s.recordWatchdogDiagnostic(ctx, item.ID, latest.ID, "active_launch:"+launch.State)
			continue
		}
		origin := db.InboxRequest{OwnerID: launch.OwnerID, AgentID: detail.AssignedAgent, RoomID: detail.SourceRoomID}
		if s.recoverInterruptedInboxTask(ctx, detail, origin) {
			watchdogAlertMu.Lock()
			delete(watchdogTaskCooldown, item.ID)
			watchdogAlertMu.Unlock()
			continue
		}
		s.recordWatchdogDiagnostic(ctx, item.ID, latest.ID, "owner_launched_recovery_refused")
		watchdogAlertMu.Lock()
		watchdogTaskCooldown[item.ID] = time.Now().Add(30 * time.Second)
		watchdogAlertMu.Unlock()
	}
}


// drainQueuedProjectDeployments inspects each project's deployment lane:
// 1. If any deployment has been in "building" for > 30 minutes (e.g. host restart interrupted it), marks it failed.
// 2. If the project currently has no active building deployment, claims and executes the next queued deployment.
func (s *Server) drainQueuedProjectDeployments(ctx context.Context) {
	if s.projectDeploymentRepo == nil || s.projectSvc == nil {
		return
	}

	// Reconcile any interrupted Cuan self-deployments whose commit is already active
	// in /opt/cuan/current before checking for >30m stale timeouts.
	s.ReconcileActiveProjectDeployments(ctx)

	projects, err := s.projectSvc.List(ctx)
	if err != nil {
		return
	}

	for _, p := range projects {
		if p == nil || (p.IsArchived && !project.IsSystemProjectID(p.ID)) {
			continue
		}

		// Check if active building deployment exists
		building, err := s.projectDeploymentRepo.GetActiveBuilding(ctx, p.ID)
		if err == nil && building != nil {
			// If stuck in building for > 50 minutes, mark failed so queue doesn't block forever
			if time.Since(building.StartedAt) > 50*time.Minute {
				log.Printf("[Watchdog] Stale building deployment %s timed out (>50m), marking failed", building.ID)
				building.Status = db.DeploymentStatusFailed
				building.ErrorMessage = "Deployment timed out or interrupted by server restart"
				now := time.Now().UTC()
				building.CompletedAt = &now
				if err := s.projectDeploymentRepo.Update(ctx, building); err == nil {
					s.publishDeploymentExtensionEvent(ctx, p.ID, building.ID, db.DeploymentStatusFailed)
					s.DispatchDeploymentFailurePush(ctx, p.Name, building)
				}
			} else {
				continue
			}
		}

		// Check if there is a queued deployment in the FIFO lane
		queued, err := s.projectDeploymentRepo.GetNextQueued(ctx, p.ID)
		if err == nil && queued != nil {
			proj, repoDir, err := s.resolveProjectDeployRepoDir(ctx, p.ID)
			if err == nil && proj != nil {
				log.Printf("[Watchdog] Draining queued deployment %s for project %s (%s)", queued.ID, p.ID, p.Name)
				s.processNextQueuedDeployment(p.ID, repoDir, proj)
			}
		}
	}
}
