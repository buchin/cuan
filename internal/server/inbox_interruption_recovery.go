package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

// A terminated execution is an infrastructure gap, not a new scope decision.
// Reuse the durable approval and launch guards instead of asking the chat model
// to run tools or reconstruct a task. Other failures still need result review.
func interruptedInboxTaskCanResume(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.Status != task.TaskStatusBlocked {
		return false
	}
	a := d.LatestAttempt
	storageFailure := diagnosedStorageInterruption(d, a)
	if a.CancelRequested || a.CanceledAt != nil {
		return false
	}
	if taskInfrastructureAttemptCount(d) >= task.MaxInfrastructureAttempts {
		return false
	}
	if storageFailure {
		// Storage/disk failures are infrastructure faults, never business
		// mistakes; line 27 already bounds them with MaxInfrastructureAttempts.
		return true
	}
	// A progress-watchdog stall is the same contract: the platform stopped the
	// run and kept the work for the next attempt. The infrastructure-attempt
	// bound above is the only limit, so it never spends the owner's budget.
	// This check must precede the historical-commit guard below: the latest
	// attempt never finished, so any task-level commit belongs to an earlier
	// succeeded attempt and is the baseline the saved workspace continues
	// from, not evidence this attempt completed.
	if task.ProgressStalledAttempt(a) {
		return true
	}
	// An interrupted attempt likewise produced no commit; the task-level
	// commit is historical. Resuming it spends no business budget (interrupted
	// attempts are excluded from taskRevisionAttemptCount), bounded by the
	// revision count and the infrastructure bound above.
	if a.Status == task.AttemptStatusInterrupted {
		return taskRevisionAttemptCount(d) < task.MaxInfrastructureAttempts
	}
	if d.CommitSHA != "" && len(d.CommitSHA) >= 7 {
		return false
	}
	if taskRevisionAttemptCount(d) >= task.MaxAttemptsFor() {
		return false
	}
	return a.Status == task.AttemptStatusFailed && a.ExitCode != nil && *a.ExitCode == 137
}

func providerLimitedInboxTaskCanResume(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.Status != task.TaskStatusBlocked {
		return false
	}
	a := d.LatestAttempt
	if a.Status != task.AttemptStatusFailed || a.CancelRequested || a.CanceledAt != nil {
		return false
	}
	// A read-only verification/inspection attempt never spends the owner's
	// business revision budget, and its own recovery paths are single-use
	// bounded (capacity/verifier/reporting allowances on the saved intent).
	// Gating those recoveries on the work revision count parked a quota-dead
	// native inspection forever once the implementation cycles had spent
	// their budget (production Menu Media, 2026-12-12: exit 75 inspection,
	// revision count already 3, no watchdog path ever re-entered).
	if !attemptIsReadOnlyObservation(a, d.Activities) && taskRevisionAttemptCount(d) >= task.MaxAttemptsFor() {
		return false
	}
	return strings.HasPrefix(a.ErrorMessage, "The AI provider reported a usage limit. The run was stopped;") ||
		strings.HasPrefix(a.ErrorMessage, "The AI provider reported a location restriction. The run was stopped;") ||
		task.TransportStoppedVerification(a)
}

// inboxDelegationLineage reports whether this task's authorization came from an
// Inbox conversation. Only that lineage can be continued through the Inbox
// launch path, because that path revalidates the owner's message.
func inboxDelegationLineage(d *task.TaskDetailResponse) bool {
	return d != nil && strings.HasPrefix(d.Instructions, "Cuan managed delegation v1.\n")
}

// ownerLaunchedLaunch returns the recorded launch that authorized
// owner-launched work (a scheduled routine or a direct owner run) whose task ID
// is not bound to an Inbox request. The launch must name the same room, project and instruction
// scope; the caller additionally binds it to the expected owner. Anything else
// falls through to a fresh owner decision; recovery never invents consent.
func (s *Server) ownerLaunchedLaunch(ctx context.Context, d *task.TaskDetailResponse) *task.TaskLaunch {
	if d == nil || isInboxDerivedTask(d) || d.SourceRoomID == "" || s.taskSvc == nil {
		return nil
	}
	launch, err := s.taskSvc.LatestLaunch(ctx, d.ID)
	if err != nil || launch == nil {
		return nil
	}
	if launch.OwnerID == "" || launch.RoomID != d.SourceRoomID || launch.ProjectID != d.ProjectID || launch.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) {
		return nil
	}
	return launch
}

// ownerLaunchedProvenance returns that launch only when it belongs to the
// origin owner the caller is acting for.
func (s *Server) ownerLaunchedProvenance(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) *task.TaskLaunch {
	launch := s.ownerLaunchedLaunch(ctx, d)
	if launch == nil || launch.OwnerID != origin.OwnerID {
		return nil
	}
	return launch
}

// ownerLaunchedOrigin reconstructs the original authorization identity for
// owner-launched work from its recorded launch. There is no Inbox request or
// message to look up: the launch's SourceRequestID is the durable identity the
// typed intents (verification, inspection, native release) bind to, exactly as
// a managed task binds to its originating Inbox request.
func (s *Server) ownerLaunchedOrigin(ctx context.Context, d *task.TaskDetailResponse) (db.InboxRequest, bool) {
	launch := s.ownerLaunchedLaunch(ctx, d)
	if launch == nil || launch.SourceRequestID == "" {
		return db.InboxRequest{}, false
	}
	return db.InboxRequest{RequestID: launch.SourceRequestID, OwnerID: launch.OwnerID, RoomID: launch.RoomID, AgentID: launch.AgentID}, true
}

// inboxContinuationRecoveryAuthorized decides whether the platform may resume an
// interrupted attempt from its recorded approval lineage: an Inbox delegation
// envelope, or a recorded owner launch for work Cuan itself started.
func (s *Server) inboxContinuationRecoveryAuthorized(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	if inboxDelegationLineage(d) {
		return true
	}
	return s.ownerLaunchedProvenance(ctx, d, origin) != nil
}

// resumeOwnerLaunchedTask continues an interrupted owner-launched attempt through
// the same launcher that created it. The Inbox launch path cannot authorize this
// work (there is no owner message to revalidate), so minting an Inbox launch
// there would either invent consent or stop on "original user authorization is
// unavailable". Dispatching through the recorded owner is the honest resume.
func (s *Server) resumeOwnerLaunchedTask(ctx context.Context, d *task.TaskDetailResponse, requestID, revision, notice string) bool {
	if d == nil || d.SourceRoomID == "" || requestID == "" || s.taskSvc == nil || s.terminalManager == nil {
		return false
	}
	launch, err := s.taskSvc.LatestLaunch(ctx, d.ID)
	if err != nil || launch == nil || launch.OwnerID == "" {
		s.recordWatchdogDiagnostic(ctx, d.ID, d.LatestAttempt.ID, "resume_launch_missing")
		return false
	}
	if launch.RoomID != d.SourceRoomID || launch.ProjectID != d.ProjectID || launch.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) {
		s.recordWatchdogDiagnostic(ctx, d.ID, d.LatestAttempt.ID, "resume_provenance_mismatch")
		return false
	}
	if launchStillActive(launch) {
		s.recordWatchdogDiagnostic(ctx, d.ID, d.LatestAttempt.ID, "resume_launch_active:"+launch.State)
		return false
	}
	// The launcher marks a busy lane as queued and writes a launch candidate that
	// this lineage cannot authorize. Wait for the lane to free instead.
	if s.isProjectLaneActive(ctx, d.ProjectID, task.NormalizeExecutionCategory(d.ExecutionCategory), d.ID) {
		s.recordWatchdogDiagnostic(ctx, d.ID, d.LatestAttempt.ID, "resume_lane_busy")
		return false
	}
	agentID := d.AssignedAgent
	if agentID == "" {
		agentID = launch.AgentID
	}
	if agentID == "" {
		agentID = db.AgentIDCuan
	}
	response := &delegationResponse{header: make(http.Header)}
	request, _ := http.NewRequestWithContext(ctx, "POST", "http://localhost/internal-queued-launch", nil)
	s.runTaskAgent(response, request, d.ID, runTaskAgentPayload{RequestID: requestID, AgentID: agentID, Revision: revision, RunnerID: "cuan-runner"}, launch.OwnerID)
	if response.code != http.StatusOK && response.code != http.StatusAccepted {
		s.recordWatchdogDiagnostic(ctx, d.ID, d.LatestAttempt.ID, "resume_run_rejected:"+http.StatusText(response.code))
		return false
	}
	s.recordSystemNotice(d.SourceRoomID, delegationMessageID(requestID+":notice"), notice)
	s.publishInbox(d.SourceRoomID)
	return true
}

func (s *Server) recoverInterruptedInboxTask(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	if d != nil && d.LatestAttempt != nil {
		if proof, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err != nil || proof != nil {
			return false // A supplemental verification has no automatic execution replay.
		}
		if proof, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err != nil || proof != nil {
			return false // Live inspections use their own exact-result recovery contract.
		}
	}
	if (!interruptedInboxTaskCanResume(d) && !providerLimitedInboxTaskCanResume(d)) || origin.MessageID != d.SourceMessageID || origin.RoomID != d.SourceRoomID || !s.sameRuntimeAgent(ctx, origin.AgentID, d.AssignedAgent) || !s.inboxContinuationRecoveryAuthorized(ctx, d, origin) {
		return false
	}
	key := "task-interruption-recovery:" + d.LatestAttempt.ID
	gap := "the previous execution was interrupted (exit 137)"
	notice := "Pekerjaan sebelumnya sempat terhenti. Konteks dan pekerjaan yang disetujui tersimpan aman."
	// A watchdog stall may be recorded as interrupted (PTY kill path) or
	// failed, so the progress-stall contract must be matched before the
	// generic interrupted/server-restart branch below.
	if task.ProgressStalledAttempt(d.LatestAttempt) {
		// The runner stopped the agent after progress silence and kept its work. The
		// attempt is unfinished, not rejected, so continue the same approved scope
		// from the saved workspace instead of spending review/assessment turns.
		key = "task-progress-recovery:" + d.LatestAttempt.ID
		gap = "the agent stopped producing new output and the platform preserved its saved progress; the work is unfinished, not rejected"
		notice = "Pekerjaan sempat berhenti tanpa output baru. Progres tersimpan aman dan dilanjutkan otomatis."
	} else if d.LatestAttempt != nil && (d.LatestAttempt.Status == task.AttemptStatusInterrupted || diagnosedStorageInterruption(d, d.LatestAttempt)) {
		gap = "the previous execution was interrupted during server restart or system update; working tree and files are preserved"
		notice = "Sistem baru saja diperbarui. Pekerjaan Anda tersimpan aman dan dilanjutkan secara otomatis..."
		if d.LatestAttempt.ErrorMessage == runner.StorageInterruptionMessage || diagnosedStorageInterruption(d, d.LatestAttempt) {
			key = "task-storage-recovery:" + d.LatestAttempt.ID
			gap = "the provider could not save its local execution files because server storage was exhausted; preserve files and reconcile prior effects before continuing when storage admission permits"
			notice = "Penyimpanan server sempat penuh. Pekerjaan tersimpan dan menunggu ruang tersedia untuk dilanjutkan."
		}
	} else if providerLimitedInboxTaskCanResume(d) {
		key = "task-provider-recovery:" + d.LatestAttempt.ID
		gap = "the provider stopped the previous execution because of an access limit; its failed route is cooling down"
		notice = "Kapasitas AI sedang disesuaikan. Pekerjaan tersimpan dan akan dilanjutkan otomatis."
	}
	// Bounded composition: this revision is written by the platform, so it must
	// always fit the store's revision limit or the resume is rejected and the
	// owner is asked to approve already-approved work again.
	revision := recoveryRevisionText("Gap: "+gap+"; completion and verification are not established. Area: this task's existing project workspace and original approved deliverables. Inspect and preserve existing files before making changes; do not rebuild in provider HOME or another workspace. Reconcile uncertain external effects before repeating them. Continue only unfinished approved work. Verify every original acceptance criterion with targeted checks and report actual evidence and user-accessible results. Finish only when the original scope and verification are complete.", taskRecoveryContext(d))
	return s.launchRecoveredAttempt(ctx, d, origin, key, revision, notice)
}

// launchRecoveredAttempt dispatches a bounded recovery execution from an
// existing authorized origin (Inbox delegation or owner launch) and records
// its transient notice.
func (s *Server) launchRecoveredAttempt(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest, key, revision, notice string) bool {
	if d == nil || key == "" || s.taskSvc == nil {
		return false
	}
	if !inboxDelegationLineage(d) {
		// Owner-launched work (scheduled routine, direct owner run) has no Inbox
		// message for the launch path to revalidate. Resume it through the very
		// launcher that created it, from the recorded owner provenance.
		return s.resumeOwnerLaunchedTask(ctx, d, delegationMessageID(key), revision, notice)
	}
	var deadline []time.Time
	// Repair only the proven pre-attempt phase-approval failure. The rejected
	// launch stays stopped with its original source; a deterministic successor
	// retains the exact saved revision and expiry and revalidates real approval.
	if saved, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, delegationMessageID(key))); err == nil && saved != nil && saved.State == "stopped" && saved.SafeError == "The original user authorization is unavailable or cancelled." && saved.SourceRequestID == origin.RequestID && saved.OwnerID == origin.OwnerID && saved.RoomID == origin.RoomID && saved.ProjectID == d.ProjectID && saved.InstructionsHash == task.LaunchInstructionsHash(d.Instructions) && saved.ExpiresAt.After(time.Now()) {
		source, e := s.projectStudioRepo.GetMessageByID(ctx, origin.MessageID)
		if e != nil || source == nil || source.AuthorType != "system" || source.AuthorID != "cuan_auto_delegation" {
			return false
		}
		approval, e := s.phaseApproval(ctx, d, origin.OwnerID, origin.RoomID)
		if e != nil || approval.Request.RequestID == saved.SourceRequestID {
			return false
		}
		key += ":phase-approval:v1"
		revision = saved.Revision
		deadline = append(deadline, saved.ExpiresAt)
	}
	output := s.startAuthorizedLaunch(ctx, origin, d, delegationMessageID(key), origin.RequestID, revision, deadline...)
	// The launch path revalidates approval, cancellation, scope, ownership and
	// active execution, and persists an idempotent launch before starting work.
	_ = output
	saved, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, delegationMessageID(key)))
	launched := err == nil && saved != nil && (saved.State == "queued" || saved.State == "claimed" || saved.State == "started")
	if launched {
		// Deliver system update / auto-resume notices as transient toast events
		// instead of persisting chat bubbles in the conversation timeline.
		s.recordSystemNotice(d.SourceRoomID, delegationMessageID(key+":notice"), notice)
		s.publishInbox(d.SourceRoomID)
	}
	return launched
}

// SystemNoticeEvent represents a transient system lifecycle notice delivered
// to active UI clients as a temporary toast rather than a persisted chat bubble.
type SystemNoticeEvent struct {
	ID        string    `json:"id"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

const systemNoticeTTL = 60 * time.Second

func (s *Server) recordSystemNotice(roomID, id, message string) {
	if s == nil || roomID == "" || id == "" || strings.TrimSpace(message) == "" {
		return
	}
	now := time.Now().UTC()
	cutoff := now.Add(-systemNoticeTTL)
	notice := SystemNoticeEvent{
		ID:        id,
		Message:   message,
		CreatedAt: now,
	}

	s.systemNoticesMu.Lock()
	if s.systemNotices == nil {
		s.systemNotices = make(map[string][]SystemNoticeEvent)
	}
	existing := s.systemNotices[roomID]
	kept := make([]SystemNoticeEvent, 0, len(existing)+1)
	duplicate := false
	for _, item := range existing {
		if item.CreatedAt.Before(cutoff) {
			continue
		}
		if item.ID == id {
			duplicate = true
		}
		kept = append(kept, item)
	}
	if !duplicate {
		kept = append(kept, notice)
	}
	s.systemNotices[roomID] = kept
	s.systemNoticesMu.Unlock()

	if !duplicate && s.roomEventBroker != nil {
		s.roomEventBroker.Broadcast(roomID, "system.notice", notice)
	}
}

func (s *Server) activeSystemNotices(roomID string, now time.Time) []SystemNoticeEvent {
	if s == nil || roomID == "" {
		return nil
	}
	cutoff := now.Add(-systemNoticeTTL)
	s.systemNoticesMu.Lock()
	defer s.systemNoticesMu.Unlock()
	if s.systemNotices == nil {
		return nil
	}
	existing := s.systemNotices[roomID]
	if len(existing) == 0 {
		return nil
	}
	kept := make([]SystemNoticeEvent, 0, len(existing))
	for _, item := range existing {
		if !item.CreatedAt.Before(cutoff) {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		delete(s.systemNotices, roomID)
		return nil
	}
	s.systemNotices[roomID] = kept
	out := make([]SystemNoticeEvent, len(kept))
	copy(out, kept)
	return out
}

// Infrastructure failures do not spend the business correction budget, but
// retryBudgetExhausted is the single source of truth for whether an automated
// continuation must stop: either the infrastructure fault cap was reached, or
// the business revision budget was spent without a fresh manager continuation.
func (s *Server) retryBudgetExhausted(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, revision string) bool {
	if d == nil {
		return false
	}
	if taskInfrastructureAttemptCount(d) >= task.MaxInfrastructureAttempts {
		return true
	}
	return s.revisionBudgetExhausted(ctx, q, d, revision)
}

func (s *Server) revisionBudgetExhausted(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, revision string) bool {
	if d == nil {
		return false
	}
	return taskRevisionAttemptCount(s.reviewBudgetDetail(ctx, d)) >= task.MaxAttemptsFor() && !s.managerContinuationAllowed(ctx, q, d, revision)
}

// taskInfrastructureAttemptCount counts runner/infra faults against their own finite cap.
func taskInfrastructureAttemptCount(d *task.TaskDetailResponse) int {
	if d == nil {
		return 0
	}
	count := 0
	seenLatest := false
	for _, a := range d.Attempts {
		if a == nil {
			continue
		}
		if d.LatestAttempt != nil && (a == d.LatestAttempt || (a.ID != "" && a.ID == d.LatestAttempt.ID)) {
			seenLatest = true
		}
		if a.Status != task.AttemptStatusSucceeded && a.Status != task.AttemptStatusCanceled && !a.CancelRequested && a.CanceledAt == nil {
			exit := 0
			if a.ExitCode != nil {
				exit = *a.ExitCode
			}
			if runner.IsInfraFault(a.Status, a.ErrorMessage, exit) || diagnosedStorageInterruption(d, a) || strings.HasPrefix(a.ErrorMessage, "read-only audit snapshot could not be prepared:") {
				count++
			}
		}
	}
	if !seenLatest && d.LatestAttempt != nil && d.LatestAttempt.Status == task.AttemptStatusInterrupted && !d.LatestAttempt.CancelRequested && d.LatestAttempt.CanceledAt == nil {
		count++
	}
	return count
}

// Cancellation already requires a fresh authenticated user instruction. It is
// not an automated correction attempt and must not permanently exhaust that
// user's ability to continue the original task after resolving a blocker.
// Runner connection and infrastructure disconnects (interrupted, lease expired,
// heartbeat lost, runner killed/restarted) are also technical faults and MUST NOT
// consume the 3x business revision quota.
func taskRevisionAttemptCount(d *task.TaskDetailResponse) int {
	if d == nil {
		return 0
	}
	count := 0
	for _, a := range d.Attempts {
		if a == nil {
			continue
		}
		if a.Status == task.AttemptStatusCanceled || a.CancelRequested || a.CanceledAt != nil {
			continue
		}
		// A typed verification, live inspection, or readonly-scope-v2 observer
		// checks the revision it was launched for. It is never a new business
		// revision, so it must not spend the owner's correction budget.
		if attemptIsReadOnlyObservation(a, d.Activities) {
			continue
		}
		// Intentional PTY shutdown after a recorded success is a work attempt,
		// not an infrastructure failure merely because its signal code is137.
		if a.Status == task.AttemptStatusSucceeded {
			count++
			continue
		}
		var exitCode int
		if a.ExitCode != nil {
			exitCode = *a.ExitCode
		}
		if strings.HasPrefix(a.ErrorMessage, "The AI provider reported a usage limit.") {
			continue
		}
		if a.Status == task.AttemptStatusInterrupted || runner.IsInfraFault(a.Status, a.ErrorMessage, exitCode) || diagnosedStorageInterruption(d, a) {
			continue
		}
		// A read-only audit that could not prove its own workspace unchanged is a
		// runner/workspace fault. It says nothing about the quality of the answer,
		// so it must not consume the owner's business revision budget.
		if task.ReadOnlyScopeStoppedVerification(a) {
			continue
		}
		// A provider transport/DNS failure stopped the run before any answer was
		// produced, so it is infrastructure as well, not a business revision.
		if task.TransportStoppedVerification(a) {
			continue
		}
		// A pre-execution route-launch setup error (e.g. broken Codex runtime
		// profile permissions) stopped before running the task; never charge it
		// against the owner's business revision budget.
		if runner.IsRouteLaunchSetupMessage(a.ErrorMessage) {
			continue
		}
		count++
	}
	return count
}

// recordWatchdogRecoveryAssessment persists the system verdict for an
// interrupted attempt that both the review queue and direct interruption
// recovery refused. It is evidence-equivalent to a coordinator "revise"
// verdict bound to the latest attempt: within budget the watchdog launches
// the continuation itself, and past budget the owner card offers one tap.
// Without this record the task parked forever behind the cooldown with no
// assessment, no continuation and no card. The record is attempt-scoped and
// idempotent: a duplicate write returns the stored verdict.
func (s *Server) recordWatchdogRecoveryAssessment(ctx context.Context, d *task.TaskDetailResponse) (*reviewAssessmentRecord, bool) {
	if d == nil || d.LatestAttempt == nil || s.taskSvc == nil || s.taskSvc.Store() == nil {
		return nil, false
	}
	requestID := "watchdog-interruption-recovery:" + d.LatestAttempt.ID
	if previous, found := reviewAssessment(d, requestID); found {
		record := reviewAssessmentRecord{RequestID: requestID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), EvidenceDigest: inboxReviewEvidenceDigest(d), Assessment: previous}
		return &record, true
	}
	revision := "Gap: the previous attempt was interrupted before finishing (platform interruption or progress stall); completion is not established. Area: this task's existing project workspace and original approved deliverables. Inspect and preserve existing files before making changes; reconcile uncertain external effects before repeating them. Continue only unfinished approved work. Verify every original acceptance criterion with targeted checks and report actual evidence. Finish only when the original scope and verification are complete." + taskRecoveryContext(d)
	assessment := inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "implementation",
		ManagerAction: "continue",
		ManagerReason: "System recovery: the review queue and direct interruption recovery both refused this interrupted attempt; continue the approved scope from the saved workspace.",
		Finding:       "Pekerjaan sebelumnya terhenti sebelum selesai",
		Explanation:   "Pekerjaan sebelumnya terhenti sebelum selesai dan belum dapat dipulihkan otomatis. Cuan mencatat titik pemulihan ini agar pekerjaan dilanjutkan dari progres yang tersimpan.",
		Revision:      truncateProjectText(revision, 5900),
	}
	if _, err := parseInboxReviewEvaluation(mustMarshalReviewAssessment(assessment)); err != nil {
		return nil, false
	}
	record := reviewAssessmentRecord{RequestID: requestID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), EvidenceDigest: inboxReviewEvidenceDigest(d), Assessment: assessment}
	unlock := s.lockReviewAssessment(d.ID)
	defer unlock()
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, false
	}
	event := &task.TaskActivity{ID: delegationMessageID("review-assessment:" + requestID + ":" + record.EvidenceDigest), TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: time.Now().UTC()}
	if err := s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
		if fresh, readErr := s.taskSvc.GetTaskDetail(ctx, d.ID); readErr == nil && fresh != nil {
			if previous, found := reviewAssessment(fresh, requestID); found {
				return &reviewAssessmentRecord{RequestID: requestID, InstructionsHash: record.InstructionsHash, EvidenceDigest: record.EvidenceDigest, Assessment: previous}, true
			}
		}
		return nil, false
	}
	d.Activities = append(d.Activities, event)
	return &record, true
}

func mustMarshalReviewAssessment(assessment inboxReviewEvaluation) string {
	raw, _ := json.Marshal(assessment)
	return string(raw)
}

// Persisted legacy retries already bind their predecessor in their deterministic
// request identity. Recognize that identity instead of parsing model prose.
func automaticRecoverySource(d *task.TaskDetailResponse, requestID string) *task.TaskAttempt {
	if d == nil || requestID == "" {
		return nil
	}
	attempts := append([]*task.TaskAttempt{}, d.Attempts...)
	attempts = append(attempts, d.LatestAttempt)
	for _, a := range attempts {
		if a == nil || a.ID == "" {
			continue
		}
		for _, kind := range []string{"task-interruption-recovery:", "task-progress-recovery:", "task-storage-recovery:", "task-provider-recovery:"} {
			if requestID == delegationMessageID(kind+a.ID) || requestID == delegationMessageID(kind+a.ID+":phase-approval:v1") {
				return a
			}
		}
	}
	return nil
}
