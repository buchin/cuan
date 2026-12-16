package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

// A blocked task is only worth retrying by itself when its failure was the
// platform's, not the owner's decision. The cause is derived from recorded
// evidence (attempt status/error, saved assessment, storage diagnosis) rather
// than from a fresh model call, so the decision is reproducible.
type inboxRecoveryCause string

const (
	recoveryCauseNone           inboxRecoveryCause = ""
	recoveryCausePublication    inboxRecoveryCause = "publication"
	recoveryCauseTransport      inboxRecoveryCause = "provider_transport"
	recoveryCauseInterruption   inboxRecoveryCause = "interruption"
	recoveryCauseStorage        inboxRecoveryCause = "storage"
	recoveryCauseCapacity       inboxRecoveryCause = "ai_capacity"
	recoveryCauseVerification   inboxRecoveryCause = "project_verification"
	recoveryCausePlatformSetup  inboxRecoveryCause = "platform_setup"
	recoveryCauseOwnerBlocker   inboxRecoveryCause = "owner_blocker"
	recoveryCauseOwnerCancelled inboxRecoveryCause = "owner_cancelled"
	recoveryCauseUnclassified   inboxRecoveryCause = "unclassified"
)

// taskActivityID builds a deterministic, bounded activity id. task_activities.id
// was originally VARCHAR(64) and migration 000041 widened it to VARCHAR(128);
// concatenating task, cause and release sits close to that limit and would break
// again if any identifier grew. A truncated digest keeps the id stable for the
// same inputs without depending on the column width, and the identifying fields
// travel in the JSON payload instead of the primary key.
func taskActivityID(prefix string, parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	sum := hex.EncodeToString(h.Sum(nil))[:24]
	id := prefix + ":" + sum
	// Stay well inside the widened VARCHAR(128) and the original VARCHAR(64).
	if len(id) > 64 {
		return id[:64]
	}
	return id
}

// recoveryReceipt is the recorded evidence for one re-evaluation attempt. Release
// and cause live in the payload, not in the activity id, because the id column is
// too small to carry them.
type recoveryReceipt struct {
	Cause   string `json:"cause"`
	Release string `json:"release"`
	Outcome string `json:"outcome,omitempty"`
}

// recoveryCauseEventID is the deterministic activity id that records that this
// exact (task, cause, release) was already attempted. It is the persistent
// replacement for the in-process watchdog cooldown, which is lost on every
// restart — precisely when a new release lands.
func recoveryCauseEventID(taskID string, cause inboxRecoveryCause, release string) string {
	return taskActivityID("release-reeval", taskID, string(cause), release)
}

// classifyInboxRecoveryCause decides whether a blocked task may be retried
// without asking the owner again. Order matters: owner decisions always win, so
// a task the owner stopped or that a human must resolve is never re-run.
func (s *Server) classifyInboxRecoveryCause(ctx context.Context, d *task.TaskDetailResponse) inboxRecoveryCause {
	if d == nil || d.LatestAttempt == nil {
		return recoveryCauseNone
	}
	if d.Status == task.TaskStatusDone || d.Status == task.TaskStatusCancelled || d.Status == "canceled" {
		return recoveryCauseOwnerCancelled
	}
	a := d.LatestAttempt
	if a.CancelRequested || a.CanceledAt != nil || a.Status == task.AttemptStatusCanceled {
		return recoveryCauseOwnerCancelled
	}
	message := strings.ToLower(strings.TrimSpace(a.ErrorMessage))
	// A human blocker is a decision, never a retryable platform fault.
	if strings.HasPrefix(message, "agent reported a blocker") {
		return recoveryCauseOwnerBlocker
	}
	if strings.HasPrefix(message, "the ai provider reported a usage limit") {
		// A provider quota is not repaired by a platform release, so a release
		// sweep must not touch it. Capacity recovery keeps its own contract.
		return recoveryCauseNone
	}
	if diagnosedStorageInterruption(d, a) {
		return recoveryCauseStorage
	}
	if a.Status == task.AttemptStatusFailed && runner.IsRouteLaunchSetupMessage(a.ErrorMessage) {
		return recoveryCausePlatformSetup
	}
	// The project verification suite is platform-owned: the runner executes the
	// repository's own gate against the checked-out task source. A defect in that
	// harness blocks a task whose change is fine, and only a newer release can
	// change the outcome, so it is retryable exactly once per release like the
	// other platform faults. A verifier stall counts too: the runner's own
	// watchdog stopped it (for example a silent test compile crossing the idle
	// bound), which a newer runner release can genuinely change.
	if strings.HasPrefix(message, "project verification failed") ||
		strings.HasPrefix(message, "project verification stalled") ||
		strings.HasPrefix(message, "live result inspection project checks did not pass") ||
		strings.HasPrefix(message, "project verifier could not start") ||
		strings.HasPrefix(message, "native visual verification incomplete") ||
		task.SnapshotStoppedVerification(a) {
		// A verifier that died preparing its snapshot because the exact
		// source commit was absent from the task workspace is likewise a
		// platform preparation fault a newer runner release can cure.
		return recoveryCauseVerification
	}
	// A completion the platform itself rejected (authenticated answer over a
	// runner-verified unchanged source, failed only at the managed handoff)
	// is a platform gate defect, so a release carrying the fix may recover
	// the saved evidence once. The signature is evidence-derived, not prose.
	if managedAnswerHandoffFailure(d) {
		return recoveryCauseVerification
	}
	// Reuse the runner's own infrastructure-fault classification instead of
	// re-deriving it: 'interrupted', exit 137/143, lease expiry and heartbeat
	// loss are all the platform's fault, not the code's.
	if a.Status == task.AttemptStatusInterrupted || task.TransportStoppedVerification(a) || task.ReadOnlyScopeStoppedVerification(a) || attemptIsInfraFault(a) {
		return recoveryCauseInterruption
	}
	// A succeeded live inspection whose inspected target commit has since been
	// superseded by a newer live release was invalidated by platform progress,
	// not rejected for defects. Classify it as verification recovery so a new
	// release re-checks it once instead of falling into publication or
	// unclassified limbo.
	if a.Status == task.AttemptStatusSucceeded && s.taskSvc != nil {
		if intent, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, a.ID); err == nil && intent != nil &&
			(intent.Purpose == task.NativeReleaseInspection || intent.Purpose == task.CurrentOutcomeInspection) {
			if observed := s.runningProjectRelease(ctx, d); observed != nil && observed.Commit != "" && intent.TargetCommit != observed.Commit {
				return recoveryCauseVerification
			}
		}
	}
	if assessment, found := reviewAssessment(d, ""); found && pendingPublicationFromAssessment(assessment) {
		// Only retryable when the task may actually publish. A scope that
		// forbids push can never be satisfied by a release, so retrying would
		// re-queue and re-block the task forever. Treat it as owner policy.
		if policy, err := s.taskPublicationPolicy(ctx, d); err == nil && policy.DenyPush {
			return recoveryCauseOwnerBlocker
		}
		return recoveryCausePublication
	}
	return recoveryCauseUnclassified
}

// attemptIsInfraFault applies the runner's canonical infrastructure-fault test
// to a saved attempt, so the sweep and the runner cannot disagree.
func attemptIsInfraFault(a *task.TaskAttempt) bool {
	if a == nil || a.ExitCode == nil {
		return false
	}
	return runner.IsInfraFault(a.Status, a.ErrorMessage, *a.ExitCode)
}

// nativeReleaseLaneFailure reports whether the latest attempt failed only in the
// native release lane. The exact reviewed source can already be live because the
// webhook auto-deploy lane won the host-wide activation lock for the same
// commit; that is bookkeeping, not a defect in the code, so live containment may
// still complete the task.
func nativeReleaseLaneFailure(a *task.TaskAttempt) bool {
	if a == nil || a.Status != task.AttemptStatusFailed {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(a.ErrorMessage), "Native release process did not finish successfully")
}

// isRetryableRecoveryCause reports the causes a release sweep may act on. These
// are the platform's own failures: a fix in a newer release can genuinely
// change the outcome.
func isRetryableRecoveryCause(cause inboxRecoveryCause) bool {
	switch cause {
	case recoveryCausePublication, recoveryCauseTransport, recoveryCauseInterruption, recoveryCauseStorage, recoveryCauseVerification, recoveryCausePlatformSetup:
		return true
	}
	return false
}

// releaseReEvaluationCandidates returns blocked tasks whose recorded failure is
// a platform fault and that have not yet been re-evaluated for the active
// release. Bounded by max to keep a cycle cheap.
func (s *Server) releaseReEvaluationCandidates(ctx context.Context, release string, max int) []*task.TaskItemResponse {
	if release == "" || max <= 0 || s.taskSvc == nil {
		return nil
	}
	blocked, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusBlocked})
	if err != nil || len(blocked) == 0 {
		return nil
	}
	out := make([]*task.TaskItemResponse, 0, len(blocked))
	for _, item := range blocked {
		if item == nil || item.ID == "" || item.SourceRoomID == "" {
			continue
		}
		if len(out) >= max {
			break
		}
		detail, dErr := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if dErr != nil || detail == nil || detail.LatestAttempt == nil {
			continue
		}
		cause := s.classifyInboxRecoveryCause(ctx, detail)
		if !isRetryableRecoveryCause(cause) {
			continue
		}
		if cause == recoveryCauseInterruption && s.exhaustedStallWithoutReviewEvidence(ctx, detail) {
			s.escalateRecoveryBreaker(ctx, detail, cause)
			continue
		}
		if s.releaseReEvaluationAttempted(ctx, detail, cause, release) {
			continue
		}
		if s.terminalBudgetCappedRevise(ctx, detail) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// exhaustedStallWithoutReviewEvidence identifies work that needs a new
// execution to produce evidence, after its automatic execution budget ran out.
// A release may repair a verifier or unlock saved evidence, so those cases
// still enter the sweep. Replaying review for a silent, empty attempt cannot
// run the original checks or change the execution budget.
func (s *Server) exhaustedStallWithoutReviewEvidence(ctx context.Context, d *task.TaskDetailResponse) bool {
	if !task.ProgressStalledAttempt(d.LatestAttempt) || taskInfrastructureAttemptCount(d) < maxInfrastructureAttempts ||
		task.ReadOnlyObservationAttempt(d.LatestAttempt) || s.retainedAttemptResult(ctx, d) ||
		d.CommitSHA != "" || d.DiffSummary != "" || d.TestSummary != "" {
		return false
	}
	report := inboxReportEvidence(d)
	if report.Summary != "" || report.Verification != "" || report.HistoricalSummary != "" ||
		report.HistoricalVerification != "" || report.HistoricalReport != "" || task.AttemptVerificationEvidence(d).Current != "" {
		return false
	}
	for _, event := range d.Activities {
		if event != nil && (event.ActivityType == "work_files" || event.ActivityType == task.ActivityRunnerFinalization ||
			event.ActivityType == task.ActivityRecoveredVerificationArtifacts) {
			return false
		}
	}
	return true
}

// terminalBudgetCappedRevise reports whether the latest assessment is a
// revise verdict whose autonomous continuation is hard-capped by the attempt
// budget (the >=4 revision-attempt cap in managerContinuationAllowed, absent
// a typed inspection/verification handoff). No release can change that
// outcome: the only thing that could change the evidence is a new attempt,
// and the cap forbids launching one without owner sign-off. Re-reviewing
// therefore burns a coordinator call per trigger forever (production Fase 2
// task re-assessed identically at every 2026-12-11 deploy and watchdog
// cycle). Owner action — new instructions or a new attempt — changes the
// detail and lifts the skip naturally. Callers: the release sweep candidate
// filter and queueInboxTaskReviewWithRelease (after every recovery gate, so
// progress-capable typed handoffs still schedule).
func (s *Server) terminalBudgetCappedRevise(ctx context.Context, d *task.TaskDetailResponse) bool {
	if s == nil || s.taskSvc == nil || d == nil || d.LatestAttempt == nil {
		return false
	}
	saved, found := reviewAssessment(d, "")
	if !found || saved.Decision != "revise" {
		return false
	}
	if taskRevisionAttemptCount(d) < 4 {
		return false
	}
	store := s.taskSvc.Store()
	intent, err := task.LiveInspectionForAttempt(ctx, store, &d.Task, d.LatestAttempt.ID)
	if err != nil || intent != nil {
		return false
	}
	verification, err := task.VerificationIntentForAttempt(ctx, store, &d.Task, d.LatestAttempt.ID)
	if err != nil || verification != nil {
		return false
	}
	return true
}

// releaseReEvaluationAttempted reports whether this exact (task, cause, release)
// triple was already acted on, using the recorded activity instead of an
// in-memory map so the limit survives restarts and deployments.
func (s *Server) releaseReEvaluationAttempted(ctx context.Context, d *task.TaskDetailResponse, cause inboxRecoveryCause, release string) bool {
	if d == nil || release == "" {
		return false
	}
	for _, event := range d.Activities {
		if event == nil || event.ActivityType != "release_reevaluation" {
			continue
		}
		var receipt recoveryReceipt
		if json.Unmarshal([]byte(event.Message), &receipt) != nil {
			// Legacy plain-text receipts cannot prove which release they belong to,
			// so they never satisfy the bound for a specific release.
			continue
		}
		if receipt.Cause == string(cause) && receipt.Release == release {
			return true
		}
	}
	return false
}

// recordReleaseReEvaluation writes the audit receipt. The activity is the
// authority for the once-per-release bound, so it must be written before the
// recovery is attempted; a crash between the two costs one retry, never a loop.
func (s *Server) recordReleaseReEvaluation(ctx context.Context, d *task.TaskDetailResponse, cause inboxRecoveryCause, release string) {
	if d == nil || s.taskSvc == nil || release == "" {
		return
	}
	store := s.taskSvc.Store()
	if store == nil {
		return
	}
	var attemptID *string
	if d.LatestAttempt != nil && d.LatestAttempt.ID != "" {
		id := d.LatestAttempt.ID
		attemptID = &id
	}
	payload, marshalErr := json.Marshal(recoveryReceipt{Cause: string(cause), Release: release})
	if marshalErr != nil {
		return
	}
	_ = store.CreateActivity(ctx, &task.TaskActivity{
		ID:           recoveryCauseEventID(d.ID, cause, release),
		TaskID:       d.ID,
		AttemptID:    attemptID,
		ActivityType: "release_reevaluation",
		Author:       "watchdog",
		NewStatus:    "ready",
		Message:      string(payload),
		CreatedAt:    time.Now().UTC(),
	})
}

// sweepReleaseReEvaluations is the entry point the watchdog calls. It only acts
// when the active release is known and the task lineage is an Inbox delegation,
// and it delegates to the recovery helpers that already exist.
func (s *Server) sweepReleaseReEvaluations(ctx context.Context) {
	if !s.executesInbox() {
		return
	}
	release := s.activePlatformRelease()
	if release == "" {
		return
	}
	candidates := s.releaseReEvaluationCandidates(ctx, release, 5)
	for _, item := range candidates {
		detail, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if err != nil || detail == nil {
			continue
		}
		cause := s.classifyInboxRecoveryCause(ctx, detail)
		if !isRetryableRecoveryCause(cause) {
			continue
		}
		// The breaker informs the owner once; it must not block the attempt.
		// Blocking conflicts with the sprint guarantee itself: an attempt is
		// already limited to one per (task, cause, release), so a loop is
		// impossible — while a hard pin permanently denied a task the release
		// that actually fixed its cause (observed in production).
		if s.recoveryBreakerOpen(detail, cause) {
			s.escalateRecoveryBreaker(ctx, detail, cause)
		}
		s.recordReleaseReEvaluation(ctx, detail, cause, release)
		before := detail.Status
		switch cause {
		case recoveryCausePublication:
			// Auto-apply is only the first half of this recovery. When
			// publication is already satisfied (or cannot be applied),
			// the remaining verification work belongs to the review
			// queue gates; stopping after a no-op re-apply parked
			// applied tasks blocked across releases.
			if !s.recoverPendingAutoApplyRelease(ctx, detail) {
				s.queueInboxTaskReviewWithRelease(ctx, detail, release)
			}
		case recoveryCauseVerification:
			if !s.recoverLiveResultInspectionFromRoom(ctx, detail, "") {
				s.queueInboxTaskReviewWithRelease(ctx, detail, release)
			}
		case recoveryCausePlatformSetup:
			if s.recoverPlatformSetupRelease(ctx, detail, release) {
				s.kickTaskLaunches()
			}
		default:
			// Transport, interruption and storage all have dedicated immutable-source
			// recovery contracts; reuse the review queue rather than inventing one.
			s.queueInboxTaskReviewWithRelease(ctx, detail, release)
		}
		// Record the outcome from the re-read task so a success resets the streak
		// and a repeated failure trips the breaker on the next cycle.
		after, rErr := s.taskSvc.GetTaskDetail(ctx, detail.ID)
		if rErr != nil || after == nil {
			continue
		}
		recovered := after.Status != before && after.Status != task.TaskStatusBlocked
		s.recordReleaseReEvaluationOutcome(ctx, after, cause, release, recovered)
	}
}

// activePlatformRelease is the running release identity of this process. Without
// it there is no honest "new release" signal, so the sweep stays off instead of
// guessing from deployment rows of unrelated projects.
func (s *Server) activePlatformRelease() string {
	if s.cfg == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.CommitSHA)
}

// recoverPlatformSetupRelease resumes once per release a blocked task whose
// latest attempt failed before workspace execution due to a platform runtime or
// route-launch setup error (for example Codex runtime profile permission checks).
func (s *Server) recoverPlatformSetupRelease(ctx context.Context, d *task.TaskDetailResponse, release string) bool {
	if s == nil || d == nil || d.LatestAttempt == nil || release == "" || s.taskSvc == nil || s.projectStudioRepo == nil {
		return false
	}
	a := d.LatestAttempt
	if d.Status != task.TaskStatusBlocked || a.Status != task.AttemptStatusFailed || a.CancelRequested || a.CanceledAt != nil || !runner.IsRouteLaunchSetupMessage(a.ErrorMessage) {
		return false
	}
	if taskRevisionAttemptCount(d) >= 3 {
		return false
	}
	var origin *db.InboxRequest
	if inboxDelegationLineage(d) {
		repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
		if !ok || d.SourceRoomID == "" || d.SourceMessageID == "" {
			return false
		}
		requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
		if err != nil {
			return false
		}
		for i := range requests {
			if matchMessageID(requests[i].MessageID, d.SourceMessageID) {
				origin = &requests[i]
				break
			}
		}
	} else if synthetic, ok := s.ownerLaunchedOrigin(ctx, d); ok {
		origin = &synthetic
	}
	if origin == nil || !s.sameRuntimeAgent(ctx, origin.AgentID, d.AssignedAgent) || !s.inboxContinuationRecoveryAuthorized(ctx, d, *origin) {
		return false
	}
	key := "task-platform-setup-recovery:" + a.ID + ":" + release
	revision := recoveryRevisionText(
		"Gap: the previous attempt failed before workspace execution due to a platform runtime setup error ("+strings.TrimSpace(a.ErrorMessage)+") that a newer platform release addressed; completion and verification are not established. Area: this task's existing project workspace and original approved deliverables. Run the original approved task from the start, inspect existing project and connection state first, verify every original acceptance criterion, and report actual evidence.",
		taskRecoveryContext(d),
	)
	notice := "Lingkungan eksekusi telah diperbarui. Pekerjaan dilanjutkan secara otomatis."
	return s.launchRecoveredAttempt(ctx, d, *origin, key, revision, notice)
}

// hasReleaseReEvaluationSinceAttempt reports whether a release_reevaluation for
// verification fixes and a subsequent fresh review assessment were recorded after
// latest was created, permitting one new continuation attempt without burning
// an extra code turn before the release-scoped review finishes.
func hasReleaseReEvaluationSinceAttempt(d *task.TaskDetailResponse, release string, latest *task.TaskAttempt) bool {
	if d == nil || release == "" || latest == nil || latest.CreatedAt.IsZero() {
		return false
	}
	var reevalAt time.Time
	for _, event := range d.Activities {
		if event == nil || event.ActivityType != "release_reevaluation" || !event.CreatedAt.After(latest.CreatedAt) {
			continue
		}
		var receipt recoveryReceipt
		if json.Unmarshal([]byte(event.Message), &receipt) != nil {
			continue
		}
		if receipt.Release == release && receipt.Cause == string(recoveryCauseVerification) && event.CreatedAt.After(reevalAt) {
			reevalAt = event.CreatedAt
		}
	}
	if reevalAt.IsZero() {
		return false
	}
	for _, event := range d.Activities {
		if event != nil && event.ActivityType == reviewAssessmentActivity && event.Author == "coordinator" && event.CreatedAt.After(reevalAt) {
			return true
		}
	}
	return false
}
