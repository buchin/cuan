package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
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
	_ = s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           taskActivityID("watchdog-diagnostic", taskID, attemptID, code),
		TaskID:       taskID,
		AttemptID:    attemptRef,
		ActivityType: watchdogDiagnosticActivity,
		Author:       "watchdog",
		Message:      code,
		CreatedAt:    time.Now().UTC(),
	})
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
	}

	// 3. Ensure queue launches are drained and orphan launches reconciled
	if s.taskSvc != nil {
		_ = s.taskSvc.ReconcileOrphanLaunches(ctx, time.Now().UTC(), s.isTaskActiveOnHost)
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
		if detail.Status == task.TaskStatusReview {
			if latest.Status == task.AttemptStatusRunning || latest.Status == task.AttemptStatusQueued || latest.CancelRequested || latest.CanceledAt != nil {
				continue
			}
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
			watchdogTaskCooldown[item.ID] = time.Now().Add(2 * time.Minute)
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
		watchdogTaskCooldown[item.ID] = time.Now().Add(2 * time.Minute)
		watchdogAlertMu.Unlock()
	}
}

// orchestrateBlockedInboxTasks inspects tasks in status 'blocked' and 'review', and performs:
//  1. Autonomous Self-Healing: If within attempt budget (< 5 attempts) and actionable revision
//     is available with manager continuation allowed, queues a correction attempt immediately.
//  2. Autonomous Publication Reconciliation: If task changes are verified on an auto_deploy project,
//     triggers auto-apply and deploy autonomously without freezing idle.
//  3. 1-Click Action Card (cuan-approval): If human input/decision is needed (or budget threshold reached),
//     posts a clean, deduplicated continuation proposal card in the conversation room so the user
//     can unblock work with a single tap (Zero Cognitive Fatigue).
func (s *Server) orchestrateBlockedInboxTasks(ctx context.Context) {
	if s.taskSvc == nil || s.projectStudioRepo == nil || !s.executesInbox() {
		return
	}

	blockedTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusBlocked)
	reviewTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusReview)
	var tasks []task.TaskStatusReference
	tasks = append(tasks, blockedTasks...)
	tasks = append(tasks, reviewTasks...)
	if len(tasks) == 0 {
		return
	}

	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return
	}

	candidateIDs := make([]string, 0, len(tasks))
	for _, t := range tasks {
		if t.SourceRoomID != "" && t.ManagedDelegation {
			candidateIDs = append(candidateIDs, t.ID)
		}
	}
	if len(candidateIDs) == 0 {
		return
	}
	latestMap := s.taskSvc.LatestAttemptsMapForIDs(ctx, candidateIDs)

	requestsByRoom := make(map[string][]db.InboxRequest)
	for _, t := range tasks {
		if t.SourceRoomID == "" || !t.ManagedDelegation {
			continue
		}

		watchdogAlertMu.Lock()
		cooldown, inCooldown := watchdogTaskCooldown[t.ID]
		watchdogAlertMu.Unlock()
		if inCooldown && time.Now().Before(cooldown) {
			continue
		}

		// Don't interfere if an attempt is currently running or queued
		latest := latestMap[t.ID]
		if latest == nil {
			s.recordWatchdogDiagnostic(ctx, t.ID, "", "latest_attempt_missing")
			continue
		}
		if latest.Status == task.AttemptStatusRunning || latest.Status == task.AttemptStatusQueued {
			continue
		}
		if latest.CancelRequested || latest.CanceledAt != nil {
			continue
		}

		// Check if there is an active launch in progress
		if launch, e := s.taskSvc.LatestLaunch(ctx, t.ID); e == nil && launch != nil {
			if launchStillActive(launch) {
				s.recordWatchdogDiagnostic(ctx, t.ID, latest.ID, "active_launch:"+launch.State)
				continue
			}
		}

		detail, err := s.taskSvc.GetTaskDetail(ctx, t.ID)
		if err != nil || detail == nil {
			code := "detail_missing"
			if err != nil {
				code = "detail_error:" + err.Error()
			}
			s.recordWatchdogDiagnostic(ctx, t.ID, latest.ID, code)
			continue
		}

		// Find the latest review assessment bound to the current attempt.
		// An assessment saved for a previous attempt (e.g. the developer attempt
		// that requested verification) must not count as a verdict on the newest
		// attempt: production parked a task in review for hours because the
		// watchdog saw the previous attempt's assessment and never queued a
		// review of the verification attempt that followed it.
		var latestAssessment *inboxReviewEvaluation
		var assessmentRequestID string
		for i := len(detail.Activities) - 1; i >= 0; i-- {
			act := detail.Activities[i]
			if act == nil || detail.LatestAttempt == nil || act.ActivityType != reviewAssessmentActivity || act.Author != "coordinator" || act.AttemptID == nil || *act.AttemptID != detail.LatestAttempt.ID {
				continue
			}
			var record reviewAssessmentRecord
			if err := json.Unmarshal([]byte(act.Message), &record); err == nil && record.Assessment.Decision != "" {
				latestAssessment = &record.Assessment
				assessmentRequestID = record.RequestID
				break
			}
		}
		// A blocked task whose terminal attempt has no saved verdict has no
		// driver at all: continuation needs an assessment, the card needs an
		// assessment, and the queue paths above need an interrupted or
		// provider-limited attempt. Record the gap once per attempt instead
		// of parking silently (production shape behind several stalls).
		if latestAssessment == nil && detail.LatestAttempt != nil && detail.Status == task.TaskStatusBlocked &&
			(detail.LatestAttempt.Status == task.AttemptStatusFailed || detail.LatestAttempt.Status == task.AttemptStatusInterrupted) {
			s.recordWatchdogDiagnostic(ctx, detail.ID, detail.LatestAttempt.ID, "assessment_missing")
		}

		requests, ok := requestsByRoom[detail.SourceRoomID]
		if !ok {
			var err error
			requests, err = repo.ListInboxRequests(ctx, detail.SourceRoomID)
			if err != nil {
				attemptID := ""
				if detail.LatestAttempt != nil {
					attemptID = detail.LatestAttempt.ID
				}
				s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "requests_error:"+err.Error())
				continue
			}
			requestsByRoom[detail.SourceRoomID] = requests
		}

		// Resolve the task's root owner authorization request.
		// System review turns create evaluation context, but never fresh consent.
		// All continuation paths require the original user authorization lineage.
		var rootRequest *db.InboxRequest
		for i := range requests {
			if matchMessageID(requests[i].MessageID, detail.SourceMessageID) && requests[i].State != "canceled" && requests[i].State != "cancelled" && requests[i].State != "cancelling" {
				rootRequest = &requests[i]
				break
			}
		}
		if rootRequest == nil {
			for i := range requests {
				if matchMessageID(requests[i].MessageID, detail.SourceMessageID) {
					rootRequest = &requests[i]
					break
				}
			}
		}
		if rootRequest == nil && len(requests) > 0 {
			for i := range requests {
				if requests[i].State != "canceled" && requests[i].State != "cancelled" && requests[i].State != "cancelling" {
					rootRequest = &requests[i]
					break
				}
			}
			if rootRequest == nil {
				rootRequest = &requests[0]
			}
		}
		if rootRequest == nil {
			attemptID := ""
			if detail.LatestAttempt != nil {
				attemptID = detail.LatestAttempt.ID
			}
			s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, fmt.Sprintf("root_request_missing:requests=%d", len(requests)))
			continue
		}

		origin := *rootRequest
		if origin.AgentID == "" {
			if detail.AssignedAgent != "" {
				origin.AgentID = detail.AssignedAgent
			} else {
				origin.AgentID = "agent_cuan"
			}
		}
		if origin.OwnerID == "" {
			for i := range requests {
				if requests[i].OwnerID != "" {
					origin.OwnerID = requests[i].OwnerID
					break
				}
			}
		}

		attemptCount := taskRevisionAttemptCount(detail)
		hasObservation := s.watchdogHasBoundObservation(ctx, detail)

		// 1. Autonomous publication reconciliation:
		// When code is verified but uncontained in running release on an auto_deploy project,
		// trigger auto-deploy autonomously. Never hijack an already-published native release
		// or live-inspection stage using an older attempt's publication assessment.
		if currentAssessment, hasCurrent := reviewAssessment(detail, ""); hasCurrent &&
			detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusSucceeded &&
			(currentAssessment.RemainingWork == "publication" || currentAssessment.RemainingWork == "none" || strings.HasPrefix(currentAssessment.Revision, "Native publication reconciliation:")) &&
			(currentAssessment.SourceReview == "pass" || currentAssessment.Decision == "pass" || strings.HasPrefix(currentAssessment.Revision, "Native publication reconciliation:")) &&
			!strings.Contains(detail.CompleteNote, "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis") &&
			s.projectSvc != nil && detail.ProjectID != "" {
			if obs := s.inboxReviewPublication(ctx, detail); obs == nil || !obs.Verified {
				if proj, err := s.projectSvc.Get(ctx, detail.ProjectID); err == nil && proj != nil {
					if project.SettingsFromMetadata(proj.Metadata).IsAutoDeployEnabled() {
						if s.autoApplyAndDeployTask(ctx, detail.ID, detail.ProjectID) {
							log.Printf("[Watchdog AI Orchestrator] Autonomously triggered auto-deploy for verified publication task %s", detail.ID)
							continue
						}
					}
				}
			}
		}

		// 1b. Autonomous merge-conflict reconciliation:
		// When verified code cannot be auto-applied due to a merge conflict on the target branch,
		// autonomously delegate conflict resolution back to the dev runner (bounded to once per attempt).
		if latestAssessment != nil &&
			latestAssessment.SourceReview == "pass" &&
			(latestAssessment.RemainingWork == "publication" || latestAssessment.RemainingWork == "none") &&
			detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusSucceeded &&
			len(detail.Attempts) < 6 &&
			isAutoApplyMergeConflict(detail.CompleteNote) {
			if policy, pErr := s.taskPublicationPolicy(ctx, detail); pErr == nil && !policy.ReadOnlyRepository && !policy.DenyPush {
				launchID := delegationMessageID(fmt.Sprintf("watchdog-conflict-reconcile:%s:%s", detail.ID, detail.LatestAttempt.ID))
				existingLaunch, lErr := s.taskSvc.GetLaunch(ctx, task.LaunchID(detail.ID, launchID))
				targetAttID := task.AttemptRequestID(detail.ID, launchID)
				alreadyAttempted := lErr == nil && existingLaunch != nil
				if !alreadyAttempted {
					for _, a := range detail.Attempts {
						if a != nil && a.ID == targetAttID {
							alreadyAttempted = true
							break
						}
					}
				}
				if !alreadyAttempted {
					conflictRevision := "Reconcile merge conflict with the latest target branch: fetch origin, merge or rebase the latest target branch into the task branch, resolve all merge conflicts while preserving the approved fix, run targeted verification tests to confirm everything passes, and commit/push the updated branch so auto-apply can merge cleanly."
					notice := s.startAuthorizedLaunch(ctx, origin, detail, launchID, origin.RequestID, conflictRevision)
					s.kickTaskLaunches()
					log.Printf("[Watchdog AI Orchestrator] Autonomously launched merge-conflict reconciliation for task %s (attempt %s, notice=%s)",
						detail.ID, detail.LatestAttempt.ID, notice)
					continue
				}
			}
		}

		// Autonomous review queueing for interrupted review/blocked tasks BEFORE generic continuation
		// so interrupted VerificationIntent/LiveInspection attempts hit recoverSourceVerifier/recoverInspectionVerifier
		// instead of being hijacked by ordinary startAuthorizedLaunch (when attemptCount < 3).
		// Provider-limited failures (usage limit / region / transport) are resumable
		// infrastructure stops recorded as failed, not interrupted: without this
		// branch no watchdog path ever retries them for delegation-lineage tasks
		// (production: a recovered attempt died instantly on a usage limit and
		// then parked blocked with no driver at all).
		if (t.Status == task.TaskStatusReview || t.Status == task.TaskStatusBlocked) && detail.LatestAttempt != nil && (detail.LatestAttempt.Status == task.AttemptStatusInterrupted || task.ProgressStalledAttempt(detail.LatestAttempt) || providerLimitedInboxTaskCanResume(detail)) {
			watchdogAlertMu.Lock()
			cooldownUntil := watchdogTaskCooldown[detail.ID]
			watchdogAlertMu.Unlock()
			if !time.Now().After(cooldownUntil) {
				continue
			}
			handled := false
			if detail.Launch != nil && detail.Launch.State == "stopped" && detail.Launch.SafeError == "The verification scope could not be validated." {
				log.Printf("[Watchdog AI Orchestrator] Re-queueing stopped verification recovery task %s (attempt=%s)", detail.ID, detail.LatestAttempt.ID)
				queued := task.TaskStatusQueued
				_, _ = s.taskSvc.UpdateTask(ctx, detail.ID, "runner", task.UpdateTaskRequest{Status: &queued})
				handled = true
			} else if s.queueInboxTaskReviewWithRelease(ctx, detail, s.activePlatformRelease()) {
				log.Printf("[Watchdog AI Orchestrator] Autonomously queueing interrupted %s task %s (attempt=%s)", t.Status, detail.ID, detail.LatestAttempt.ID)
				handled = true
			} else if s.recoverInterruptedInboxTask(ctx, detail, origin) {
				// The review queue refused (for example a typed-intent gate),
				// but direct interruption recovery with the authoritative
				// origin accepts. Never leave refusal as the only outcome.
				s.kickTaskLaunches()
				log.Printf("[Watchdog AI Orchestrator] Directly recovered interrupted task %s (attempt=%s) after review queueing refused", detail.ID, detail.LatestAttempt.ID)
				handled = true
			}
			watchdogAlertMu.Lock()
			watchdogTaskCooldown[detail.ID] = time.Now().Add(2 * time.Minute)
			watchdogAlertMu.Unlock()
			if handled {
				continue
			}
			if hasObservation {
				s.recordWatchdogDiagnostic(ctx, detail.ID, detail.LatestAttempt.ID, "typed_recovery_pending")
				continue
			}
			// Neither recovery path accepted the task. Parking here silently
			// was the production failure: every later cycle repeated the same
			// refusal behind a cooldown and the owner was never told. Record
			// a system recovery assessment bound to this attempt and fall
			// through, so autonomous continuation (within budget) or the
			// 1-click owner card below acts on it instead.
			if latestAssessment == nil {
				if record, ok := s.recordWatchdogRecoveryAssessment(ctx, detail); ok {
					latestAssessment = &record.Assessment
					assessmentRequestID = record.RequestID
				}
			}
			log.Printf("[Watchdog AI Orchestrator] Interrupted task %s (attempt=%s) refused by review queue and direct recovery; falling through to continuation/card handling", detail.ID, detail.LatestAttempt.ID)
		}

		// 2. Autonomous Self-Healing:
		// When within budget (< 3 attempts), manager indicates continue/replan, actionable revision is available,
		// and work is internal (not external).
		// Guard against policy conflicts (e.g. a code task locked to ReadOnlyRepository) and identical repeated blockers.
		policyConflict := false
		if task.NormalizeExecutionCategory(detail.ExecutionCategory) == task.ExecutionCategoryCode {
			if executionpolicy.FromInstructions(detail.Instructions).ReadOnlyRepository {
				policyConflict = true
				log.Printf("[Watchdog AI Orchestrator] Policy conflict on code task %s: ReadOnlyRepository=true; skipping autonomous retry", detail.ID)
			}
		}
		identicalBlocker := false
		if len(detail.Attempts) >= 2 {
			prev := detail.Attempts[len(detail.Attempts)-2]
			curr := detail.LatestAttempt
			if prev != nil && curr != nil && (curr.Status == task.AttemptStatusFailed || curr.Status == task.AttemptStatusInterrupted) && prev.Status == curr.Status {
				prevReason := strings.TrimSpace(prev.ErrorMessage)
				currReason := strings.TrimSpace(curr.ErrorMessage)
				if prevReason != "" && prevReason == currReason {
					identicalBlocker = true
					log.Printf("[Watchdog AI Orchestrator] Identical blocker across attempts on task %s; skipping autonomous retry", detail.ID)
				}
			}
		}
		retryAutoDeployScript := false
		if attemptCount >= 3 && attemptCount < 5 && s.projectSvc != nil && detail.ProjectID != "" {
			if proj, pErr := s.projectSvc.Get(ctx, detail.ProjectID); pErr == nil && proj != nil && project.EffectiveDeployScript(proj.Metadata, proj.LocalPath) != "" {
				for _, a := range detail.Attempts {
					if a != nil && strings.HasPrefix(a.ErrorMessage, "Kepatuhan auto_deploy:") {
						retryAutoDeployScript = true
						break
					}
				}
			}
		}
		retryReleaseVerification := hasReleaseReEvaluationSinceAttempt(detail, s.activePlatformRelease(), detail.LatestAttempt)
		// The correction budget is per owner cycle, and a verification attempt
		// never spends it. Judge this path by the same cycle-filtered count as
		// the review and delegation gates: a fresh review of a verification
		// attempt must not mint a new autonomous execution once the cycle has
		// already spent its budget, because every execution+verification cycle
		// produces a fresh review and would otherwise loop without bound. A
		// genuine owner continuation resets the cycle and launches normally.
		cycleAttemptCount := taskRevisionAttemptCount(s.reviewBudgetDetail(ctx, detail))
		// The cycle count alone is not the budget definition the review path
		// applies: past it, the manager arbiter authorizes a fresh in-scope
		// strategy (its anti-loop invariant is executed-revision repetition,
		// not an attempt total). Without this branch every past-budget task
		// fell through to the owner approval card even when the coordinator
		// had just prescribed a concrete correction that was never dispatched
		// (production: two managed tasks parked blocked for hours behind
		// repeated "continue" verdicts this loop would not launch).
		managerContinuation := false
		if latestAssessment != nil && assessmentRequestID != "" {
			for i := range requests {
				if requests[i].RequestID == assessmentRequestID {
					managerContinuation = s.managerContinuationAllowed(ctx, requests[i], detail, latestAssessment.Revision)
					break
				}
			}
		}
		infraCapReached := taskInfrastructureAttemptCount(detail) >= 5
		// Exact-source verification has its own admission, readiness and
		// retry identity. A stopped verifier or a saved code-review verdict
		// must never open a writable execution through the generic fallback.
		exactVerification := hasObservation ||
			(latestAssessment != nil && latestAssessment.RemainingWork == "verification" && s.independentCodeReviewMissing(ctx, detail))
		if exactVerification && (s.recoverSourceVerifier(ctx, detail, origin) ||
			s.recoverLiveResultInspection(ctx, detail, origin) ||
			s.recoverManagerVerificationHandoff(ctx, detail, origin, requests)) {
			s.kickTaskLaunches()
			continue
		}
		if !policyConflict && (!identicalBlocker || retryAutoDeployScript || retryReleaseVerification) && (!infraCapReached || retryReleaseVerification) && latestAssessment != nil && (cycleAttemptCount < 3 || retryAutoDeployScript || retryReleaseVerification || managerContinuation) &&
			!exactVerification &&
			latestAssessment.RemainingWork != "external" &&
			(!strings.HasPrefix(latestAssessment.Revision, "Native publication reconciliation:") || retryAutoDeployScript) &&
			(latestAssessment.ManagerAction == "continue" || latestAssessment.ManagerAction == "replan") &&
			latestAssessment.Decision == "revise" &&
			latestAssessment.RequestedOutcome != "needs_input" &&
			strings.TrimSpace(latestAssessment.Revision) != "" {

			sourceRequestID := origin.RequestID
			hasExistingAttempt := func(id string) bool {
				targetAttID := task.AttemptRequestID(detail.ID, id)
				for _, a := range detail.Attempts {
					if a != nil && a.ID == targetAttID {
						return true
					}
				}
				return false
			}
			baseKey := fmt.Sprintf("watchdog-continuation:%s:%s:%d", detail.ID, sourceRequestID, len(detail.Attempts)+1)
			launchID := delegationMessageID(baseKey)
			for retrySeq := 1; retrySeq <= 10; retrySeq++ {
				existingLaunch, lErr := s.taskSvc.GetLaunch(ctx, task.LaunchID(detail.ID, launchID))
				if (lErr == nil && existingLaunch != nil && (existingLaunch.State == "stopped" || existingLaunch.State == "cancelled")) || hasExistingAttempt(launchID) {
					launchID = delegationMessageID(fmt.Sprintf("%s:retry:%d", baseKey, retrySeq))
					continue
				}
				break
			}
			revision := latestAssessment.Revision
			if latestAssessment.RemainingWork == "verification" {
				revision = verificationReviewRevision(revision)
			}
			notice := s.startAuthorizedLaunch(ctx, origin, detail, launchID, sourceRequestID, revision)
			s.kickTaskLaunches()
			log.Printf("[Watchdog AI Orchestrator] Autonomously launched continuation for blocked task %s (attempt %d/3, notice=%s): %s",
				detail.ID, attemptCount+1, notice, latestAssessment.Revision)

			launched := false
			if launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(detail.ID, launchID)); err == nil && launchStillActive(launch) {
				launched = true
				watchdogAlertMu.Lock()
				delete(watchdogTaskCooldown, detail.ID)
				watchdogAlertMu.Unlock()
			} else {
				watchdogAlertMu.Lock()
				watchdogTaskCooldown[detail.ID] = time.Now().Add(5 * time.Minute)
				watchdogAlertMu.Unlock()
				// The launch did not start. Continuing here looped forever:
				// every cycle re-attempted the same start behind the
				// cooldown and the owner card below was never reached, so
				// the task parked silently although a saved assessment and
				// an actionable revision existed. Fall through so the card
				// offers the owner one tap instead.
				log.Printf("[Watchdog AI Orchestrator] Continuation launch did not start for task %s; falling through to owner card", detail.ID)
				attemptID := ""
				if detail.LatestAttempt != nil {
					attemptID = detail.LatestAttempt.ID
				}
				s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "continuation_start_failed")
			}
			if launched {
				continue
			}
		}

		// Autonomous native release handoff recovery:
		if latestAssessment != nil && latestAssessment.SourceReview == "pass" &&
			(latestAssessment.RemainingWork == "publication" || latestAssessment.RemainingWork == "none") {
			if s.recoverNativeReleaseHandoff(ctx, detail, requests) {
				s.kickTaskLaunches()
				log.Printf("[Watchdog AI Orchestrator] Autonomously recovered native release handoff for task %s", detail.ID)
				continue
			}
		}

		// Autonomous review queueing if attempt succeeded without a settled
		// verdict or was interrupted while in review. Settlement is the
		// digest-bound question (reviewAssessmentSettled): a raw assessment
		// activity can exist yet no longer match the current evidence (for
		// example acceptance completed the DoD checklist after the verdict
		// was saved under the legacy digest), and keying on the raw record
		// left such tasks in review with no actor at all (production: a
		// routine audit task the visual audit reopened after completion).
		if t.Status == task.TaskStatusReview && detail.LatestAttempt != nil &&
			((!reviewAssessmentSettled(detail) && detail.LatestAttempt.Status == task.AttemptStatusSucceeded) ||
				detail.LatestAttempt.Status == task.AttemptStatusInterrupted) {
			watchdogAlertMu.Lock()
			cooldownUntil := watchdogTaskCooldown[detail.ID]
			watchdogAlertMu.Unlock()
			if time.Now().After(cooldownUntil) {
				// Pass the active release so an exhausted review ladder can mint
				// exactly one fresh verdict per release. A platform fix (provider
				// routing, prompt contract) can make an unchanged review succeed,
				// and without the release key the ladder stayed dead forever.
				if s.queueInboxTaskReviewWithRelease(ctx, detail, s.activePlatformRelease()) {
					log.Printf("[Watchdog AI Orchestrator] Autonomously queued review evaluation for review task %s (attempt=%s)", detail.ID, detail.LatestAttempt.Status)
				}
				watchdogAlertMu.Lock()
				watchdogTaskCooldown[detail.ID] = time.Now().Add(2 * time.Minute)
				watchdogAlertMu.Unlock()
			}
			continue
		}

		// 2. 1-Click Action Card (Zero Cognitive Fatigue):
		// If autonomous continuation was not possible (needs owner decision, permission, or budget threshold reached),
		// present a 1-click continuation approval card in the conversation room so user can unblock in 1 tap.
		// ONLY for blocked tasks—never spam the room for internal review states.
		if t.Status == task.TaskStatusBlocked && latestAssessment != nil {
			s.postContinuationActionCard(ctx, detail, assessmentRequestID, *latestAssessment)
		}

		// 3. Converge a review task that can no longer advance. The latest
		// attempt already terminated abnormally and its review verdict for this
		// exact evidence is saved, yet no follow-up launch was started. Leaving
		// it in "review" claims an actor is still evaluating while the evidence
		// can never change, so the watchdog re-examines the same dead end every
		// cycle and the room can never resolve. Record the state the UI already
		// reports (EffectiveStatus maps a failed attempt to blocked) so the
		// blocked path offers one explicit decision instead of hot-looping.
		if t.Status == task.TaskStatusReview && detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed {
			assessedForAttempt := false
			for i := len(detail.Activities) - 1; i >= 0; i-- {
				act := detail.Activities[i]
				if act == nil || act.ActivityType != reviewAssessmentActivity || act.AttemptID == nil || *act.AttemptID != detail.LatestAttempt.ID {
					continue
				}
				var record reviewAssessmentRecord
				if json.Unmarshal([]byte(act.Message), &record) == nil && record.Assessment.Decision != "" {
					assessedForAttempt = true
					break
				}
			}
			if assessedForAttempt {
				blocked := task.TaskStatusBlocked
				if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err == nil {
					log.Printf("[Watchdog AI Orchestrator] Converged stalled review task %s to blocked: latest attempt %s failed and its review verdict is already saved", detail.ID, detail.LatestAttempt.ID)
				}
				watchdogAlertMu.Lock()
				watchdogTaskCooldown[detail.ID] = time.Now().Add(5 * time.Minute)
				watchdogAlertMu.Unlock()
			}
		}
	}
}

func (s *Server) watchdogHasBoundObservation(ctx context.Context, detail *task.TaskDetailResponse) bool {
	attempt := detail.LatestAttempt
	if !task.ReadOnlyObservationAttempt(attempt) {
		return false
	}
	if attempt.Kind == "verification" {
		proof, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &detail.Task, attempt.ID)
		return err == nil && proof != nil
	}
	proof, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &detail.Task, attempt.ID)
	return err == nil && proof != nil
}

func isAutoApplyMergeConflict(completeNote string) bool {
	if !strings.Contains(completeNote, "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis") {
		return false
	}
	lower := strings.ToLower(completeNote)
	return strings.Contains(lower, "merge conflict") ||
		strings.Contains(lower, "retained conflicts") ||
		strings.Contains(lower, "status 405")
}

// continuationPayloadPosted reports whether this exact continuation evidence is
// already in the room. A continuation card points at one attempt and one saved
// assessment, so dedupe is scoped to that attempt: the room renderer already
// dismisses a plan whose AttemptID is not the current one, and such a historical
// card must never suppress the card for the current failure. Otherwise a task
// that fails again after an earlier card was posted can never tell the owner it
// is blocked, and the room resolves nothing. The attempt-less external
// notification dedupes on identical text because it carries no attempt id.
func continuationPayloadPosted(messages []db.ProjectMessage, content, attemptID, taskPath string, cutoff time.Time) bool {
	for _, m := range messages {
		if m.AuthorType != "agent" {
			continue
		}
		if content != "" && m.Content == content {
			return true
		}
		if attemptID != "" && strings.Contains(m.Content, attemptID) &&
			(strings.Contains(m.Content, "```cuan-approval") || strings.Contains(m.Content, "Tandai Tuntas")) {
			return true
		}
		if attemptID == "" && taskPath != "" && strings.Contains(m.Content, taskPath) &&
			!strings.Contains(m.Content, "```cuan-approval") && (cutoff.IsZero() || !m.CreatedAt.Before(cutoff)) {
			return true
		}
	}
	return false
}

func (s *Server) postContinuationActionCard(ctx context.Context, detail *task.TaskDetailResponse, requestID string, assessment inboxReviewEvaluation) {
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, detail.SourceRoomID)
	if err != nil {
		log.Printf("[Watchdog AI Orchestrator] Failed to read room %s before posting continuation card for task %s: %v", detail.SourceRoomID, detail.ID, err)
		attemptID := ""
		if detail.LatestAttempt != nil {
			attemptID = detail.LatestAttempt.ID
		}
		s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "card_list_messages_error:"+err.Error())
		return
	}
	// attemptID scopes an executable card to the exact evidence it re-runs. A
	// notification or question is scoped by taskPath + latest attempt/user cutoff
	// so coordinator rewordings on the same blocked attempt do not spam the room.
	attemptID := ""
	var cutoff time.Time
	if detail.LatestAttempt != nil {
		attemptID = detail.LatestAttempt.ID
		if detail.LatestAttempt.FinishedAt != nil && !detail.LatestAttempt.FinishedAt.IsZero() {
			cutoff = *detail.LatestAttempt.FinishedAt
		} else if !detail.LatestAttempt.CreatedAt.IsZero() {
			cutoff = detail.LatestAttempt.CreatedAt
		}
	}
	for _, m := range messages {
		if m.AuthorType == "user" && m.CreatedAt.After(cutoff) {
			cutoff = m.CreatedAt
		}
	}
	taskPath := taskWebPath(detail.ProjectID, detail.ID)
	post := func(content, dedupeAttemptID, kind string) {
		if continuationPayloadPosted(messages, content, dedupeAttemptID, taskPath, cutoff) {
			s.recordWatchdogDiagnostic(ctx, detail.ID, dedupeAttemptID, "card_suppressed_duplicate:"+kind)
			return
		}
		msg := &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     detail.SourceRoomID,
			AuthorType: "agent",
			AuthorID:   detail.AssignedAgent,
			AuthorName: "Cuan",
			Content:    content,
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
		}
		if msg.AuthorID == "" {
			msg.AuthorID = "agent_cuan"
		}
		if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
			// A swallowed write failure here is indistinguishable from a
			// posted card: the watchdog believes the owner was told while
			// the room stays silent. Log it so the failure is diagnosable.
			log.Printf("[Watchdog AI Orchestrator] Failed to post %s for task %s to room %s: %v", kind, detail.ID, detail.SourceRoomID, err)
			s.recordWatchdogDiagnostic(ctx, detail.ID, dedupeAttemptID, "card_create_error:"+kind+":"+err.Error())
		} else {
			log.Printf("[Watchdog AI Orchestrator] Posted %s for task %s to room %s", kind, detail.ID, detail.SourceRoomID)
			s.publishInbox(detail.SourceRoomID)
		}
	}

	finding := strings.TrimSpace(assessment.Finding)
	if finding == "" {
		finding = strings.TrimSpace(assessment.Explanation)
	}
	if finding == "" {
		finding = "Pekerjaan memerlukan keputusan Anda untuk melanjutkan."
	}

	// 1. If blocked by external work (e.g. cuan-landing without VPS deployment, GitHub PR merge needed),
	// never fabricate a cuan-approval card because external actions cannot be performed by the local code runner.
	// Only state that code is ready on GitHub/repository when verified work or a commit exists; when blocked
	// before producing verified deliverables, report the blocker honestly without suggesting completion.
	if assessment.RemainingWork == "external" {
		hasPreparedResult := assessment.Decision != "blocked" && (strings.TrimSpace(detail.CommitSHA) != "" || assessment.SourceReview == "pass")
		if hasPreparedResult {
			content := fmt.Sprintf("%s\n\nPerubahan kode telah siap di GitHub/repositori. Anda dapat menandai tugas ini selesai jika deployment dilakukan terpisah, atau memeriksa konfigurasi deployment proyek:\n\n• [Tandai Tuntas](%s)\n• [Pengaturan Proyek](/projects/%s/settings)",
				finding, taskWebPath(detail.ProjectID, detail.ID), detail.ProjectID)
			post(content, "", "external blocker notification")
			return
		}
		explanation := strings.TrimSpace(assessment.Explanation)
		content := finding
		if explanation != "" && explanation != finding {
			content += "\n\n" + explanation
		}
		if detail.ProjectID != "" {
			content += fmt.Sprintf("\n\n• [Pengaturan Proyek](/projects/%s/settings)\n• [View work](%s)", detail.ProjectID, taskWebPath(detail.ProjectID, detail.ID))
		} else {
			content += fmt.Sprintf("\n\n[View work](%s)", taskWebPath(detail.ProjectID, detail.ID))
		}
		post(content, "", "external blocker notification")
		return
	}

	// 2. A blocked verdict is a question, never an execution request. It records
	// a business decision or external access only the owner can supply. Turning
	// its explanation into a synthetic revision made the card executable: one tap
	// re-ran the whole task with the question as its prompt and spent a full
	// attempt without any new information (production: a demo-hosting question
	// re-ran an hour of investigation). Ask the question and let the answer
	// arrive as the revision of a real continuation.
	if assessment.Decision != "revise" {
		explanation := strings.TrimSpace(assessment.Explanation)
		if explanation == "" || explanation == finding {
			explanation = ""
		}
		content := finding
		if explanation != "" {
			content += "\n\n" + explanation
		}
		if assessment.RemainingWork == "publication" && detail.ProjectID != "" {
			content += fmt.Sprintf("\n\nUntuk menyelesaikan bagian rilis, atur target publikasi di [Pengaturan Proyek](/projects/%s/settings) atau balas di sini dengan keputusan Anda.", detail.ProjectID)
		}
		content += fmt.Sprintf("\n\n[View work](%s)", taskWebPath(detail.ProjectID, detail.ID))
		post(content, "", "owner decision request")
		return
	}

	// 3. Internal work with a concrete revision: build the authentic continuation
	// plan matching continuationPresentation.
	planBlock := continuationPlan(detail, requestID, assessment)
	var content string
	if planBlock != "" {
		content = fmt.Sprintf("%s\n\nUntuk melanjutkan perbaikan, silakan konfirmasi melalui tombol di bawah:%s\n\n[View work](%s)", finding, planBlock, taskWebPath(detail.ProjectID, detail.ID))
	} else {
		content = fmt.Sprintf("%s\n\n[View work](%s)", finding, taskWebPath(detail.ProjectID, detail.ID))
	}
	post(content, attemptID, "1-click continuation action card")
}

const (
	storageAlertRoomTopic = "agent-topic:system:storage"
	storageAlertRoomTitle = "Peringatan Kapasitas Server"

	// Alerts fire above this usage and clear below it: the gap is hysteresis so
	// a value hovering at the threshold cannot flap the conversation open and
	// closed every cycle.
	storageAlertFirePercent  = 80.0
	storageAlertClearPercent = 75.0

	storageAlertCooldown = 6 * time.Hour
	// Cluster-wide lease key: the cooldown must be decided from persisted room
	// state, not process memory, because the server and the chat worker both run
	// this cycle. Process-local state alone posted two identical cards 12s apart.
	storageAlertClusterLockKey = "cuan:storage-alert"
)

func isStorageAlertRoom(r db.ProjectRoom) bool {
	return r.Topic == storageAlertRoomTopic || r.Title == storageAlertRoomTitle
}

func isStorageRecoveryMessage(content string) bool {
	return strings.Contains(content, "Kapasitas penyimpanan server kembali normal")
}

func (s *Server) checkProactiveStorageAlert(ctx context.Context, telemetry ServerTelemetry) {
	if s.projectStudioRepo == nil {
		return
	}

	// A recovered host closes the alert conversation. Without this the room
	// stayed open forever, so the inbox could never be "all done" even after the
	// disk was reclaimed.
	if telemetry.DiskUsedPercent > 0 && telemetry.DiskUsedPercent <= storageAlertClearPercent && !telemetry.DiskWarning {
		s.resolveStorageAlertRooms(ctx, telemetry)
		return
	}
	if telemetry.DiskUsedPercent <= storageAlertFirePercent && !telemetry.DiskWarning {
		return
	}

	watchdogAlertMu.Lock()
	seenRecently := !lastStorageAlertTime.IsZero() && time.Since(lastStorageAlertTime) < storageAlertCooldown
	watchdogAlertMu.Unlock()
	if seenRecently {
		return
	}

	release, ok := s.acquireWatchdogLease(ctx, storageAlertClusterLockKey)
	if !ok {
		return
	}
	defer release()

	// 1. Search for an existing unresolved system storage alert room
	var targetRoomID string
	// An alert about the installation belongs to the Ops project. Inheriting a
	// development project from an existing room would re-bind host work to that
	// repository's lane and progress.
	projID := project.ProjectIDOps

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err == nil {
		for _, r := range rooms {
			if r.ResolvedAt != nil || s.isCustomerRoom(ctx, r.ID) {
				continue
			}
			if isStorageAlertRoom(r) {
				targetRoomID = r.ID
				break
			}
		}
	}

	// The cooldown is the durable check: the newest card in the room must be
	// older than it before another one is posted.
	if targetRoomID != "" {
		if messages, msgErr := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, targetRoomID, 1); msgErr == nil && len(messages) > 0 {
			last := messages[len(messages)-1]
			if last.AuthorID == "agent_cuan" && !isStorageRecoveryMessage(last.Content) && time.Since(last.CreatedAt) < storageAlertCooldown {
				watchdogAlertMu.Lock()
				lastStorageAlertTime = last.CreatedAt
				watchdogAlertMu.Unlock()
				return
			}
		}
	}

	// 2. If no existing dedicated room found, create a new room specifically for storage alerts
	if targetRoomID == "" {
		now := time.Now().UTC()
		targetRoomID = db.GenerateUUID()
		newRoom := &db.ProjectRoom{
			ID:        targetRoomID,
			ProjectID: projID,
			Title:     storageAlertRoomTitle,
			Topic:     storageAlertRoomTopic,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := s.projectStudioRepo.CreateRoom(ctx, newRoom); err != nil {
			log.Printf("[Watchdog] Failed to create storage alert room: %v", err)
			return
		}
	}

	// Reclaiming host cache is operational work on the whole installation, not a
	// change to whichever repository happened to own the alert room. Binding the
	// card to that room's project made host maintenance inherit a development
	// project's lane, checkout and progress, so cleanup competed with unrelated
	// feature work. Host work belongs to the dedicated Ops project, which exists
	// only for installation-level operations and is separate from Default (the
	// owner's general work).
	hostProject := project.ProjectIDOps
	alertMsg := fmt.Sprintf("Halo, kapasitas penyimpanan server mulai menipis (penggunaan ruang disk mencapai %.1f%%, tersisa %s). Agar sistem tetap berjalan optimal dan terhindar dari kendala layanan, disarankan untuk menjalankan pembersihan berkala terhadap file cache dan arsip sementara.\n\n```cuan-approval\n{\"title\":\"Optimasi & Pembersihan Ruang Penyimpanan\",\"description\":\"Menjalankan pembersihan otomatis terhadap cache build compiler, artefak sementara, dan file log usang untuk memulihkan kapasitas disk server.\",\"project_id\":\"%s\",\"execution_category\":\"ops\",\"required_stages\":[]}\n```",
		telemetry.DiskUsedPercent, formatBytes(telemetry.DiskFreeBytes), hostProject)

	msg := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     targetRoomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "Cuan Watchdog",
		Content:    alertMsg,
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, msg); err == nil {
		watchdogAlertMu.Lock()
		lastStorageAlertTime = time.Now().UTC()
		watchdogAlertMu.Unlock()
		log.Printf("[Watchdog] Proactive proposal card posted to room %s for disk pressure %.1f%%", targetRoomID, telemetry.DiskUsedPercent)
		s.publishInbox(targetRoomID)
	}
}

// resolveStorageAlertRooms closes open storage alert conversations once the
// disk is back below the clear threshold. It only closes rooms whose newest
// message is still the watchdog alert: an owner reply or follow-up work in the
// room means the conversation belongs to someone else now.
func (s *Server) resolveStorageAlertRooms(ctx context.Context, telemetry ServerTelemetry) {
	release, ok := s.acquireWatchdogLease(ctx, storageAlertClusterLockKey)
	if !ok {
		return
	}
	defer release()

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		return
	}
	for _, r := range rooms {
		if r.ResolvedAt != nil || !isStorageAlertRoom(r) || s.isCustomerRoom(ctx, r.ID) {
			continue
		}
		messages, msgErr := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, r.ID, 1)
		if msgErr != nil || len(messages) == 0 {
			continue
		}
		last := messages[len(messages)-1]
		if last.AuthorID != "agent_cuan" || isStorageRecoveryMessage(last.Content) {
			continue
		}
		recovery := fmt.Sprintf("Kapasitas penyimpanan server kembali normal (penggunaan ruang disk %.1f%%, tersisa %s).", telemetry.DiskUsedPercent, formatBytes(telemetry.DiskFreeBytes))
		recoveryMsg := &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     r.ID,
			AuthorType: "agent",
			AuthorID:   "agent_cuan",
			AuthorName: "Cuan Watchdog",
			Content:    recovery,
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
		}
		if err := s.projectStudioRepo.CreateMessage(ctx, recoveryMsg); err != nil {
			continue
		}
		now := time.Now().UTC()
		if err := s.projectStudioRepo.SetRoomResolved(ctx, r.ID, &now); err == nil {
			watchdogAlertMu.Lock()
			lastStorageAlertTime = time.Time{}
			watchdogAlertMu.Unlock()
			s.publishInbox(r.ID)
		}
	}
}

// autoResolveCompletedConversations periodically scans conversations whose work has finished (all tasks completed/canceled)
// and autonomously archives them after a tranquil 24-hour grace period of inactivity without human intervention.
func (s *Server) autoResolveCompletedConversations(ctx context.Context) {
	if s.taskSvc == nil || s.projectStudioRepo == nil || !s.executesInbox() {
		return
	}

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil || len(rooms) == 0 {
		return
	}

	cutoff := time.Now().UTC().Add(-24 * time.Hour)

	var allRecentMessages map[string][]db.ProjectMessage
	if s.projectStudioRepo != nil {
		allRecentMessages, _ = s.projectStudioRepo.ListRecentMessages(ctx, 1)
	}

	preferences := itemPreferences{}
	if s.authSvc != nil {
		if ownerID, err := s.authSvc.OwnerID(ctx); err == nil && ownerID != "" {
			itemPreferencesMu.Lock()
			saved, _ := readItemPreferences(ownerID)
			itemPreferencesMu.Unlock()
			preferences = saved
		}
	}

	for _, room := range rooms {
		msgs := allRecentMessages[room.ID]
		if len(msgs) == 0 {
			continue
		}

		latestMsg := msgs[len(msgs)-1]
		if room.IsResolved(latestMsg.CreatedAt) {
			continue
		}

		// An owner or customer message that has not been answered must never
		// be auto-resolved, whether or not the room has tasks: resolving it
		// would hide the message that still needs a reply. This check used to
		// exist only on the task-free path, so a room with old tasks could be
		// closed while its last message was an unanswered customer question.
		if latestMsg.AuthorType != "agent" && latestMsg.AuthorType != "system" {
			continue
		}

		// Ensure there are no active, running, queued, or blocked tasks/launches/requests
		blocker, err := s.conversationResolutionBlocker(ctx, room.ID)
		if err != nil {
			continue
		}
		if blocker != "" {
			// A task that ended without success (blocked, failed) is not
			// executing and cannot finish by itself. Once the whole
			// conversation has been quiet past the grace period it must still
			// be able to leave the Inbox, otherwise the room is pinned there
			// forever. Only genuinely live work may keep it open.
			live, liveErr := s.conversationHasLiveWork(ctx, room.ID)
			if liveErr != nil || live {
				continue
			}
		}

		// Check if there are tasks for this room
		tasks, _ := s.taskSvc.Store().ListTasks(ctx, task.TaskFilter{SourceRoomID: room.ID})
		hasTasks := len(tasks) > 0
		if !hasTasks {
			legacy, _ := s.projectStudioRepo.ListTasksByRoomID(ctx, room.ID)
			hasTasks = len(legacy) > 0
		}

		if hasTasks {
			// All tasks must have completed > 24 hours ago
			allTasksOld := true
			for _, t := range tasks {
				if t.UpdatedAt.After(cutoff) {
					allTasksOld = false
					break
				}
			}
			if !allTasksOld {
				continue
			}
			// Do not auto-resolve if a recent message or unapproved proposal is waiting.
			if latestMsg.CreatedAt.After(cutoff) || strings.Contains(latestMsg.Content, "```cuan-approval") {
				continue
			}
		} else {
			// Fast path for non-task chats: check 24h cutoff
			if latestMsg.CreatedAt.After(cutoff) {
				continue
			}
			// Normal chat without tasks:
			// Unanswered customer messages must NEVER be auto-resolved
			if latestMsg.AuthorType != "agent" && latestMsg.AuthorType != "system" {
				continue
			}
		}

		// Enforce read-aware grace period: if the latest message was sent by an agent/system,
		// the grace countdown must only begin AFTER the operator has actually read it.
		// If unread, it must remain in the Inbox so the operator never misses the completed result.
		if latestMsg.AuthorType == "agent" || latestMsg.AuthorType == "system" {
			var readAt *time.Time

			if isSystemLifecycleNotice(latestMsg) {
				copied := latestMsg.CreatedAt
				readAt = &copied
			}

			// 1. Check message receipts for confirmed read
			if readAt == nil {
				if receiptRepo, ok := s.projectStudioRepo.(db.ChatReceiptRepository); ok {
					if receipts, err := receiptRepo.MessageReceipts(ctx, room.ID); err == nil {
						if r, exists := receipts[latestMsg.ID]; exists && r.ReadConfirmedAt != nil {
							copied := *r.ReadConfirmedAt
							readAt = &copied
						}
					}
				}
			}

			// 2. Check operator conversation item preferences
			state := preferences["conversation:"+room.ID]
			if state.Unread {
				// Operator explicitly marked conversation as unread; do not auto-resolve
				continue
			}
			if state.ReadAt != "" {
				if prefCutoff, err := time.Parse(time.RFC3339Nano, state.ReadAt); err == nil {
					if !latestMsg.CreatedAt.After(prefCutoff) {
						if readAt == nil || prefCutoff.After(*readAt) {
							readAt = &prefCutoff
						}
					}
				}
			}

			// If the completion message has never been read, keep it in Inbox!
			if readAt == nil {
				// If customer live chat and answered by system/agent > 24h ago with no visitor replies:
				if !hasTasks && latestMsg.CreatedAt.Before(cutoff) {
					readAt = &latestMsg.CreatedAt
				} else {
					continue
				}
			}

			// 24-hour grace period must elapse AFTER the message was read
			if readAt.After(cutoff) {
				continue
			}
		}

		now := time.Now().UTC()
		if err := s.projectStudioRepo.SetRoomResolved(ctx, room.ID, &now); err != nil {
			log.Printf("[Watchdog] Auto-resolve conversation %s failed: %v", room.ID, err)
			continue
		}

		s.publishInbox(room.ID)
		s.requestStorageMaintenance()
		log.Printf("[Watchdog] Proactively auto-resolved completed conversation %s after 24h grace period", room.ID)
	}
}

var (
	prePublicationGapRe = regexp.MustCompile(`(?im)\s*Remaining gap:\s*[^\n]*(?:not yet pushed|not yet merged|not yet deployed|belum di-push|belum di-merge|belum dirilis)[^\n]*\.?`)
	unconfirmedDeployRe = regexp.MustCompile(`(?im)\s*Verifikasi deployment production belum dikonfirmasi\.?`)
	multiNewlineRe      = regexp.MustCompile(`\n{3,}`)
)

// sanitizePostPublicationCompleteNote removes stale pre-publication gap notes
// once a task has been merged, pushed, and verified live.
func sanitizePostPublicationCompleteNote(note string) string {
	cleaned := prePublicationGapRe.ReplaceAllString(note, "")
	cleaned = unconfirmedDeployRe.ReplaceAllString(cleaned, "")
	cleaned = multiNewlineRe.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}

func extractNativeReleaseHandoffCommit(activities []*task.TaskActivity) string {
	for _, a := range activities {
		if a != nil && a.ActivityType == "native_release_handoff" {
			var p struct {
				SourceCommit string `json:"source_commit"`
			}
			if json.Unmarshal([]byte(a.Message), &p) == nil && releaseObjectID.MatchString(p.SourceCommit) {
				return p.SourceCommit
			}
		}
	}
	return ""
}

// codeTaskRequiresVerifiedPublication reports whether a task needs a verified,
// live-contained commit before the watchdog may mark it done. That is the case
// for a code task on a project with auto-deploy (or a repo-backed code project)
// unless the task explicitly forbids deploying or was declared read-only. It is
// evaluated from the task's policy and project settings alone - not from the
// presence of a well-formed CommitSHA - so a task whose commit metadata is
// missing, empty or malformed is still held in review instead of being completed
// with a fabricated "verified live" note.
func (s *Server) codeTaskRequiresVerifiedPublication(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if detail == nil || s.projectSvc == nil || detail.ProjectID == "" {
		return false
	}
	if detail.ExecutionCategory != "" && detail.ExecutionCategory != task.ExecutionCategoryCode {
		return false
	}
	basePolicy := executionpolicy.FromInstructions(detail.Instructions)
	if basePolicy.DenyDeploy || basePolicy.ReadOnlyRepository {
		return false
	}
	proj, err := s.projectSvc.Get(ctx, detail.ProjectID)
	if err != nil || proj == nil {
		return false
	}
	if project.SettingsFromMetadata(proj.Metadata).IsAutoDeployEnabled() {
		return true
	}
	return strings.TrimSpace(proj.RepoURL) != ""
}

// hasActiveInboxWorkReview reports whether an Inbox work review for this task
// is currently queued, running, or being claimed in-process, so the watchdog
// does not race with an active coordinator review by marking the task done
// underneath it.
func (s *Server) hasActiveInboxWorkReview(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if s == nil || detail == nil || detail.ID == "" {
		return false
	}
	if detail.LatestAttempt != nil && detail.LatestAttempt.ID != "" {
		if _, busy := s.inboxWorkers.Load("review-queue:" + detail.LatestAttempt.ID); busy {
			return true
		}
	}
	if detail.SourceRoomID == "" || s.projectStudioRepo == nil {
		return false
	}
	reqRepo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	requests, err := reqRepo.ListInboxRequests(ctx, detail.SourceRoomID)
	if err != nil {
		return false
	}
	taskMarker := "/tasks/" + detail.ID
	for _, q := range requests {
		if q.State != "queued" && q.State != "running" && q.State != "cancelling" {
			continue
		}
		msg, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if err != nil || msg == nil {
			continue
		}
		if msg.AuthorType == "system" && msg.AuthorID == "cuan_work_review" && strings.Contains(msg.Content, taskMarker) {
			return true
		}
	}
	return false
}

// reconcileTaskToDone approves a reconciled task without leaving it stranded.
//
// The task service only allows approval from review, so a reconciler that has
// completion evidence promotes the task to review first. When the service
// refuses the approval (no successful result, missing note, incomplete
// criteria) every previous caller discarded the error and left the task in
// review. Nothing was evaluating it, so the next cycle promoted it again and the
// task flipped blocked <-> review every five minutes (production
// msg_c848687d), guaranteeing neither state could ever resolve. Restore the
// honest previous state and record the refusal instead.
func (s *Server) reconcileTaskToDone(ctx context.Context, detail *task.TaskDetailResponse, req task.UpdateTaskRequest, reason string) (*task.Task, bool) {
	if detail == nil || s.taskSvc == nil {
		return nil, false
	}
	original := detail.Status
	if detail.Status != task.TaskStatusReview {
		reviewStatus := task.TaskStatusReview
		if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "scrum_master", task.UpdateTaskRequest{
			Status:       &reviewStatus,
			DoDChecklist: req.DoDChecklist,
		}); err != nil {
			log.Printf("[Watchdog AI Orchestrator] Could not promote task %s for completion: %v", detail.ID, err)
			return nil, false
		}
		detail.Status = task.TaskStatusReview
	}
	doneStatus := task.TaskStatusDone
	req.Status = &doneStatus
	updated, err := s.taskSvc.UpdateTask(ctx, detail.ID, "scrum_master", req)
	if err == nil && updated != nil {
		log.Printf("[Watchdog AI Orchestrator] Autonomously reconciled task %s -> DONE (%s)", detail.ID, reason)
		detail.Task = *updated
		return updated, true
	}
	if err != nil {
		log.Printf("[Watchdog AI Orchestrator] Reconciler could not complete task %s: %v", detail.ID, err)
	} else {
		log.Printf("[Watchdog AI Orchestrator] Reconciler could not complete task %s: no task was returned", detail.ID)
	}
	if original != task.TaskStatusReview {
		restore := original
		if _, restoreErr := s.taskSvc.UpdateTask(ctx, detail.ID, "scrum_master", task.UpdateTaskRequest{Status: &restore}); restoreErr != nil {
			log.Printf("[Watchdog AI Orchestrator] Could not restore task %s to %s: %v", detail.ID, restore, restoreErr)
		} else {
			detail.Status = restore
		}
	}
	return nil, false
}

// reconcileVerifiedPublicationTasks scans tasks in status 'review' or 'blocked'
// and checks if their applied or result commit is already verified and contained
// in the running live release. If so, it autonomously transitions the task to 'done',
// marks all DoD items completed, and posts the completion delivery report to the chat room.
func (s *Server) reconcileVerifiedPublicationTasks(ctx context.Context) {
	if s.taskSvc == nil || s.projectStudioRepo == nil {
		return
	}
	s.reopenWatchdogClosedInboxTasks(ctx)

	reviewTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusReview)
	blockedTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusBlocked)

	var candidates []task.TaskStatusReference
	candidates = append(candidates, reviewTasks...)
	candidates = append(candidates, blockedTasks...)
	if len(candidates) == 0 {
		return
	}

	for _, item := range candidates {
		if item.ID == "" {
			continue
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil || detail == nil || detail.Status == task.TaskStatusDone || detail.Status == "cancelled" || detail.Status == "canceled" {
			continue
		}
		// A current coordinator verdict is authoritative for every task type,
		// including code whose commit is already live. Recovery above may have
		// just reopened a prematurely closed task; allowing publication evidence
		// to close it again in this same pass creates an endless done/review loop
		// and queues the same review on every watchdog cycle.
		if _, unfinished := currentUnfinishedInboxReview(detail); unfinished {
			continue
		}
		// A reconciler must only complete work the service can approve. Golden
		// evidence on a task whose attempts all failed cannot be approved, and
		// promoting it to review anyway stranded it there every cycle.
		if !detail.Approvable() {
			continue
		}
		// Delivered screenshots are acceptance evidence the review still has to
		// read. Closing the task first only lets reconcileVisualAcceptances
		// reopen the exact same task, so both sides flip it forever and each
		// cycle holds the project's code lane. The visual gate owns this decision
		// until the images have actually been inspected.
		if s.visualAcceptancePending(ctx, detail) {
			continue
		}
		// Never let the watchdog race ahead of an active or queued coordinator
		// work review; let cuan_work_review finish judging the task and emit its
		// unified room response instead of stealing it mid-flight.
		if s.hasActiveInboxWorkReview(ctx, detail) {
			continue
		}

		// 1. Code tasks: Check if result commit, applied commit, or handoff commit is verified in live release
		if detail.ExecutionCategory == "" || detail.ExecutionCategory == task.ExecutionCategoryCode {
			// Never autonomously mark a code task done while its latest attempt
			// failed or its latest review assessment explicitly asked for
			// non-publication revision (e.g. failed live-inspection project checks).
			// The one exception is a native release lane that failed after the
			// reviewed source was already published by the concurrent webhook
			// lane: that is a bookkeeping loss on the activation lock, not
			// evidence about the code. The live-containment check below still has
			// to prove the exact commit shipped before anything is completed.
			if detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed && !nativeReleaseLaneFailure(detail.LatestAttempt) {
				continue
			}
			if latest, ok := reviewAssessment(detail, ""); ok && (latest.Decision == "revise" || latest.Decision == "blocked") && latest.RemainingWork != "" && latest.RemainingWork != "publication" {
				continue
			}
			handoffCommit := extractNativeReleaseHandoffCommit(detail.Activities)
			obs := s.inboxReviewPublication(ctx, detail)
			// A code task on a publish-capable auto-deploy project is only "done"
			// when a real commit is verified in the live release. Compute this
			// independently of CommitSHA: an empty or malformed SHA is precisely
			// the case where the DoD-only branch below used to fabricate a
			// "diverifikasi aktif pada rilis live (verified)" note and mark the
			// task done without any evidence the change shipped.
			autoDeployCodePending := s.codeTaskRequiresVerifiedPublication(ctx, detail)
			isVerified := false
			actuallyPublishedInLive := false
			verifiedCommit := ""

			if obs != nil && obs.Verified && obs.Provenance != "verified_current_project_snapshot" && (obs.ResultCommitContained == nil || *obs.ResultCommitContained) {
				isVerified = true
				actuallyPublishedInLive = true
				verifiedCommit = obs.Commit
			} else if s.projectSvc != nil && detail.ProjectID != "" {
				if running := s.runningProjectRelease(ctx, detail); running != nil && running.Commit != "" {
					checkList := []string{detail.CommitSHA, extractAppliedCommitSHA(detail.CompleteNote), handoffCommit}
					for _, cand := range checkList {
						if cand != "" && releaseObjectID.MatchString(cand) {
							if cand == running.Commit {
								isVerified = true
								actuallyPublishedInLive = true
								verifiedCommit = cand
								break
							}
							if contained, err := s.projectSvc.PublishedCommitContained(ctx, detail.ProjectID, cand, running.Commit); err == nil && contained {
								isVerified = true
								actuallyPublishedInLive = true
								verifiedCommit = cand
								break
							}
						}
					}
				}
				// No running release observed. An applied commit recorded in the
				// completion note is a merge fact, not evidence that the release
				// serving production contains it; the structured deployment
				// evidence above (and inboxReviewPublication) is the only proof.
			}

			// Autonomous reconciliation for tasks whose verification is confirmed or whose DoD is 100% satisfied.
			// A task parked in 'blocked' after its work actually succeeded (the runner
			// finished but publication/verification bookkeeping stalled) must converge
			// too, or it sits in the queue forever behind the one code lane. The
			// latestFailed/publication guards below still apply. Publication pending
			// is decided by codeTaskRequiresVerifiedPublication, never by prose in
			// the completion note: that text marker only exists after a merge, so
			// treating its presence as the gate stranded honest work when the note
			// was cleaned or written by another path.
			latestFailed := detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed
			reconcilableStatus := detail.Status == task.TaskStatusReview || detail.Status == task.TaskStatusBlocked
			if !isVerified && !latestFailed && !autoDeployCodePending && reconcilableStatus && (obs == nil || !obs.Required) {
				// A task may carry no DoD checklist at all (42 done tasks do). For
				// those, "every item complete" is vacuously true only when the task
				// actually delivered a report — otherwise the gate can never pass
				// and the task is stranded in review/blocked forever (production: a
				// Daily Ship Log drafting task with 0 DoD items and a complete
				// summary sat blocked for days).
				allDoDMet := true
				for _, item := range detail.DoDChecklist {
					if !item.Completed {
						allDoDMet = false
						break
					}
				}
				hasReport := strings.TrimSpace(detail.Summary) != "" && strings.TrimSpace(detail.CompleteNote) != ""
				delivered := allDoDMet && (len(detail.DoDChecklist) > 0 || hasReport)
				hasConclusiveVerification := strings.Contains(strings.ToLower(detail.CompleteNote), "verifikasi independen pass") ||
					strings.Contains(strings.ToLower(detail.CompleteNote), "verifikasi independen berhasil") ||
					strings.Contains(strings.ToLower(detail.Summary), "verifikasi independen berhasil") ||
					strings.Contains(strings.ToLower(detail.Summary), "verifikasi independen pass")

				if delivered || hasConclusiveVerification {
					if detail.CommitSHA != "" {
						isVerified = true
						verifiedCommit = detail.CommitSHA
					} else if applied := extractAppliedCommitSHA(detail.CompleteNote); applied != "" && releaseObjectID.MatchString(applied) {
						isVerified = true
						verifiedCommit = applied
					} else if running := s.runningProjectRelease(ctx, detail); running != nil && running.Commit != "" {
						isVerified = true
						verifiedCommit = running.Commit
					}
					// No real commit anywhere means there is no live publication
					// evidence. Leave isVerified false so the task stays in review
					// instead of being completed with the fabricated "verified" token.
				}
			}

			if isVerified {
				completedDoD := make([]task.DoDItem, len(detail.DoDChecklist))
				for i, itm := range detail.DoDChecklist {
					completedDoD[i] = task.DoDItem{
						ID:        itm.ID,
						Text:      itm.Text,
						Evidence:  itm.Evidence,
						Completed: true,
					}
				}
				note := sanitizePostPublicationCompleteNote(detail.CompleteNote)
				// A task that published nothing (read-only/ops, no commit) is
				// finished by its report, not by a release. Never claim a live
				// deployment for it — the old marker printed an empty SHA
				// ("...rilis live ().").
				publishedCommit := actuallyPublishedInLive && releaseObjectID.MatchString(verifiedCommit)
				if publishedCommit {
					displayCommit := verifiedCommit
					if len(displayCommit) > 8 {
						displayCommit = displayCommit[:8]
					}
					verifiedMarker := fmt.Sprintf("🚀 Perubahan telah diverifikasi aktif pada rilis live (%s).", displayCommit)
					if !strings.Contains(note, "telah diverifikasi aktif pada rilis live") && !strings.Contains(note, "Perubahan telah berhasil diterapkan") {
						if note != "" {
							note += "\n\n"
						}
						note += verifiedMarker
					}
				}
				summary := strings.TrimSpace(detail.Summary)
				if summary == "" {
					if publishedCommit {
						summary = fmt.Sprintf("Pekerjaan '%s' telah selesai dan diverifikasi aktif pada rilis produksi.", detail.Title)
					} else {
						summary = fmt.Sprintf("Pekerjaan '%s' telah selesai dengan seluruh kriteria terpenuhi.", detail.Title)
					}
				}

				updated, ok := s.reconcileTaskToDone(ctx, detail, task.UpdateTaskRequest{
					Summary:      &summary,
					CompleteNote: &note,
					DoDChecklist: &completedDoD,
				}, "verified commit "+verifiedCommit)
				if ok {
					_ = s.PostTaskCompletionMessage(ctx, updated)
					s.DispatchTaskCompletedPush(ctx, updated)
					if detail.SourceRoomID != "" {
						s.publishInbox(detail.SourceRoomID)
					}
					continue
				}
			}
		}

		// 2. Audit / non-code / ops tasks: a read-only or ops task publishes
		// nothing, so its completion is its report. Converge it when every DoD
		// item is met and a report exists — not on brittle wording. The old
		// check required the note to literally contain "berhasil", "lulus" or
		// "100%", so a finished audit with a clean Indonesian report stayed
		// blocked forever (production: msg_28fd0469 met 5/5 DoD, never done).
		isExplicitCodeTask := detail.ExecutionCategory == task.ExecutionCategoryCode
		isNonPublishing := (!isExplicitCodeTask && (isInvestigationOrNonCodeText(detail.Title) ||
			strings.Contains(strings.ToLower(detail.Title), "pemeliharaan") ||
			strings.Contains(strings.ToLower(detail.Title), "audit"))) ||
			detail.ExecutionCategory == task.ExecutionCategoryOps ||
			detail.ExecutionCategory == task.ExecutionCategoryReadOnly
		// A task with no DoD checklist at all cannot be judged by "every item
		// complete"; 42 tasks already reached done that way. Treat an empty
		// checklist as satisfied and let the report requirement below decide.
		allDoDComplete := true
		for _, itm := range detail.DoDChecklist {
			if !itm.Completed {
				allDoDComplete = false
				break
			}
		}
		reportPresent := strings.TrimSpace(detail.Summary) != "" && strings.TrimSpace(detail.CompleteNote) != ""
		wordingSaysDone := strings.Contains(detail.CompleteNote, "berhasil") ||
			strings.Contains(detail.CompleteNote, "lulus") ||
			strings.Contains(detail.CompleteNote, "100%")
		// A content-result task (no source delta, nothing to publish) is finished
		// by its report. Its title need not contain "audit"/"pemeliharaan": a
		// Daily Ship Log draft is exactly this shape and used to stay blocked.
		contentOnly := taskHasNoSourceDelta(detail)
		if (isNonPublishing || contentOnly) && reportPresent && (allDoDComplete || wordingSaysDone) {
			completedDoD := make([]task.DoDItem, len(detail.DoDChecklist))
			for i, itm := range detail.DoDChecklist {
				completedDoD[i] = task.DoDItem{
					ID:        itm.ID,
					Text:      itm.Text,
					Evidence:  itm.Evidence,
					Completed: true,
				}
			}
			summary := strings.TrimSpace(detail.Summary)
			note := detail.CompleteNote
			updated, ok := s.reconcileTaskToDone(ctx, detail, task.UpdateTaskRequest{
				Summary:      &summary,
				CompleteNote: &note,
				DoDChecklist: &completedDoD,
			}, "completed audit report")
			if ok {
				_ = s.PostTaskCompletionMessage(ctx, updated)
				s.DispatchTaskCompletedPush(ctx, updated)
				if detail.SourceRoomID != "" {
					s.publishInbox(detail.SourceRoomID)
				}
			}
		}
	}

	// 3. Reconcile done tasks to guarantee completion delivery notifications are published
	var doneTaskIDs []string
	if reader, ok := s.taskSvc.Store().(task.TaskStatusReader); ok {
		doneTaskIDs, _ = reader.RecentTaskIDsByStatus(ctx, task.TaskStatusDone, 10)
	} else if doneTasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusDone}); err == nil {
		if len(doneTasks) > 10 {
			doneTasks = doneTasks[:10]
		}
		for _, dItem := range doneTasks {
			if dItem != nil {
				doneTaskIDs = append(doneTaskIDs, dItem.ID)
			}
		}
	}
	for _, id := range doneTaskIDs {
		if id == "" {
			continue
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, id)
		if err != nil || detail == nil {
			continue
		}
		targetRoom := detail.SourceRoomID
		if targetRoom == "" && s.projectStudioRepo != nil {
			if recentMap, err := s.projectStudioRepo.ListRecentMessages(ctx, 20); err == nil {
				taskPattern := "/tasks/" + detail.ID
				var earliestTime time.Time
				for rID, msgs := range recentMap {
					for _, m := range msgs {
						if strings.Contains(m.Content, taskPattern) {
							if targetRoom == "" || m.CreatedAt.Before(earliestTime) {
								targetRoom = rID
								earliestTime = m.CreatedAt
							}
						}
					}
				}
			}
			if targetRoom != "" {
				detail.SourceRoomID = targetRoom
				_, _ = s.taskSvc.UpdateTask(ctx, detail.ID, "coordinator", task.UpdateTaskRequest{SourceRoomID: &targetRoom})
			}
		}
		if targetRoom != "" {
			s.ensureTaskCompletionDelivered(ctx, detail, targetRoom)
		}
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
