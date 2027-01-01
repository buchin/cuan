package server

import (
	"context"
	"log"
	"encoding/json"
	"strconv"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A review that asked for independent verification can be blocked before the
// verifier is ever scheduled: account slots are full, the pool is cooling down,
// or admission is refused for capacity. The task then sits in `blocked` with a
// succeeded implementation attempt and no verification intent — nothing exists
// for the recovery paths to resume, because nothing was ever saved.
//
// Live evidence: task_4ca2371d6103 (attempt 2 succeeded, commit f1850866) stopped
// with "AI capacity is temporarily full" twice and stayed blocked for days, even
// though the very same review would now be schedulable.
const verificationAdmissionDeferred = "verification_admission_deferred"

// verificationAdmissionPolicy names the retry contract a deferral receipt
// belongs to. A receipt is written only after the direct schedule was refused,
// so three receipts mean three actual scheduling refusals. Earlier contracts
// wrote a receipt before handing the task to a generic queue that could do
// nothing (settled-source-v2: three receipts at 30s intervals, no launch) or
// before the no-verifier source was admissible at all (no policy). Those
// receipts are not evidence of a refused schedule, so they must not consume the
// current bound. Versioning keeps the durable bound honest without rewriting
// history.
const verificationAdmissionPolicy = "settled-source-v3"

// verificationAdmissionDeferredReceipt is recorded on the task so the retry is
// bounded and auditable instead of a silent loop.
type verificationAdmissionDeferredReceipt struct {
	SourceAttemptID string    `json:"source_attempt_id"`
	SourceCommit    string    `json:"source_commit"`
	Policy          string    `json:"policy"`
	RecordedAt      time.Time `json:"recorded_at"`
}

// reviewWantsVerification reports whether the saved assessment for this task is
// a revise/verification that still needs an independent verifier. It reads the
// structured assessment only; no prose is parsed.
func reviewWantsVerification(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != task.AttemptStatusSucceeded {
		return false
	}
	assessment, found := reviewAssessment(d, "")
	if !found {
		return false
	}
	if assessment.Decision != "revise" {
		return false
	}
	return assessment.RemainingWork == "verification" || assessment.RemainingWork == "publication"
}

// needsVerificationAdmissionRetry decides whether the sweep should try to
// schedule the deferred verifier again. Bounded to three recorded attempts so a
// permanently exhausted pool cannot spin.
func (s *Server) needsVerificationAdmissionRetry(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.Status != task.TaskStatusBlocked {
		return false
	}
	if s.taskSvc == nil || s.taskSvc.Store() == nil {
		return false
	}
	if !reviewWantsVerification(d) {
		return false
	}
	// A verifier was already scheduled for this attempt: the normal recovery
	// paths own it, and this sweep must not interfere.
	if intent, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err == nil && intent != nil {
		return false
	}
	return countVerificationAdmissionDeferrals(d) < 3
}

// countVerificationAdmissionDeferrals counts recorded deferrals for this source
// attempt, so the bound survives restarts.
// verificationAdmissionDeferralCount reads the current receipt count from the
// store so consecutive writes never reuse an id.
func (s *Server) verificationAdmissionDeferralCount(ctx context.Context, d *task.TaskDetailResponse) int {
	if d == nil || s.taskSvc == nil {
		return countVerificationAdmissionDeferrals(d)
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || fresh == nil {
		return countVerificationAdmissionDeferrals(d)
	}
	return countVerificationAdmissionDeferrals(fresh)
}

func countVerificationAdmissionDeferrals(d *task.TaskDetailResponse) int {
	if d == nil || d.LatestAttempt == nil {
		return 0
	}
	count := 0
	for _, event := range d.Activities {
		if event == nil || event.ActivityType != verificationAdmissionDeferred {
			continue
		}
		var receipt verificationAdmissionDeferredReceipt
		if err := json.Unmarshal([]byte(event.Message), &receipt); err != nil {
			continue
		}
		if receipt.SourceAttemptID == d.LatestAttempt.ID && receipt.Policy == verificationAdmissionPolicy {
			count++
		}
	}
	return count
}

// recordVerificationAdmissionDeferral writes the audit receipt before the retry,
// so a crash costs one attempt rather than an unbounded loop.
func (s *Server) recordVerificationAdmissionDeferral(ctx context.Context, d *task.TaskDetailResponse) {
	if d == nil || d.LatestAttempt == nil || s.taskSvc == nil || s.taskSvc.Store() == nil {
		return
	}
	attemptID := d.LatestAttempt.ID
	raw, err := json.Marshal(verificationAdmissionDeferredReceipt{
		SourceAttemptID: attemptID,
		SourceCommit:    d.CommitSHA,
		Policy:          verificationAdmissionPolicy,
		RecordedAt:      time.Now().UTC(),
	})
	if err != nil {
		return
	}
	// The id must differ per attempt at scheduling: one row per source attempt
	// would overwrite itself (CreateActivity is an upsert) and the bound would
	// never grow past one. The count is re-read from the store because the
	// in-memory detail this function receives is a snapshot taken before the
	// earlier receipts were written.
	seq := strconv.Itoa(s.verificationAdmissionDeferralCount(ctx, d) + 1)
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           taskActivityID(verificationAdmissionDeferred, d.ID, attemptID, seq),
		TaskID:       d.ID,
		AttemptID:    &attemptID,
		ActivityType: verificationAdmissionDeferred,
		Author:       "coordinator",
		NewStatus:    "deferred",
		Message:      string(raw),
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		log.Printf("[verification-admission] task=%s attempt=%s record deferral failed: %v", d.ID, attemptID, err)
	}
}

// sweepDeferredVerificationAdmissions is the entry point the watchdog calls. It
// re-asks the review path to schedule the verifier that capacity refused
// earlier, using the same saved assessment and the same authorization.
func (s *Server) sweepDeferredVerificationAdmissions(ctx context.Context) {
	if !s.executesInbox() || s.taskSvc == nil || s.projectStudioRepo == nil {
		return
	}
	blocked, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{Status: task.TaskStatusBlocked})
	if err != nil || len(blocked) == 0 {
		return
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return
	}
	examined := 0
	for _, item := range blocked {
		if item == nil || item.ID == "" || item.SourceRoomID == "" {
			continue
		}
		detail, dErr := s.taskSvc.GetTaskDetail(ctx, item.ID)
		if dErr != nil || detail == nil {
			continue
		}
		if !s.needsVerificationAdmissionRetry(ctx, detail) {
			continue
		}
		requests, rErr := repo.ListInboxRequests(ctx, item.SourceRoomID)
		if rErr != nil {
			continue
		}
		if _, ok := s.verificationOriginRequest(ctx, detail, requests); !ok {
			continue
		}
		// Only a genuinely admissible source can be deferred. A permanent
		// eligibility refusal (missing source checks, unavailable authorization,
		// incompatible intent) cannot be fixed by retrying, and the review path
		// already routed it to the manager. Recording a deferral for it burned
		// the three-retry bound and then exhausted the assessment (production:
		// three receipts in 60s for one source with no supported verifier).
		reviewed, saved, admissible := s.verificationAdmissionCandidate(ctx, detail, requests)
		if !admissible {
			continue
		}
		// Only a retry that is actually started consumes the per-sweep budget;
		// a permanently refused source must not crowd out other blocked tasks.
		if examined >= 5 {
			return
		}
		examined++
		// Schedule the admitted verifier directly. Delegating to the generic
		// review queue is not enough: that path can end at saved_evidence without
		// ever calling the verification handoff, leaving a source the review
		// already admitted blocked with nothing but deferral receipts
		// (production: three receipts at 30s intervals and no launch).
		if _, scheduled := s.startVerificationFollowup(ctx, reviewed, detail, saved); scheduled {
			continue
		}
		s.recordVerificationAdmissionDeferral(ctx, detail)
	}
}

// verificationAdmissionCandidate returns the completed review request and its
// saved assessment that together authorize the independent verifier. It reuses
// the review path's own preflight, and capacity is deliberately absent from that
// preflight: a true result is exactly the case the bounded deferral receipt
// exists for. Both callers read the same definition, so the sweep can never
// spend a retry on a source the review path already refused.
func (s *Server) verificationAdmissionCandidate(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) (db.InboxRequest, inboxReviewEvaluation, bool) {
	latest, found := reviewAssessment(d, "")
	if !found {
		return db.InboxRequest{}, inboxReviewEvaluation{}, false
	}
	for _, reviewed := range requests {
		if reviewed.State != "completed" || reviewed.RoomID != d.SourceRoomID {
			continue
		}
		saved, ok := reviewAssessment(d, reviewed.RequestID)
		if !ok || !saved.Equal(latest) {
			continue
		}
		if source, _, _, _ := s.verificationAdmission(ctx, reviewed, d, saved); source != nil {
			return reviewed, saved, true
		}
	}
	return db.InboxRequest{}, inboxReviewEvaluation{}, false
}

// verificationAdmissionPossible reports whether a saved review of this attempt
// could still admit a verifier.
func (s *Server) verificationAdmissionPossible(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	_, _, ok := s.verificationAdmissionCandidate(ctx, d, requests)
	return ok
}

// verificationOriginRequest finds the original authorization for this task, the
// same lineage every other recovery path requires.
func (s *Server) verificationOriginRequest(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) (db.InboxRequest, bool) {
	if d == nil {
		return db.InboxRequest{}, false
	}
	if d.SourceMessageID == "" {
		// Owner-launched work has no originating Inbox request; its recorded
		// launch is the original authorization. The candidate check below
		// (saved assessment owned by the same owner) still binds the sweep
		// to this exact lineage before anything is scheduled.
		if origin, ok := s.ownerLaunchedOrigin(ctx, d); ok {
			return origin, true
		}
		if !inboxDelegationLineage(d) {
			return db.InboxRequest{}, false
		}
	}
	for _, candidate := range requests {
		if candidate.OwnerID == "" || !s.originMatchesTask(ctx, d, candidate) {
			continue
		}
		if !s.reviewSnapshotRecoveryAuthorized(ctx, d, candidate) {
			continue
		}
		return candidate, true
	}
	return db.InboxRequest{}, false
}
