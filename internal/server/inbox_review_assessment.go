package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

const inboxReviewAssessmentPolicy = "Review assessment policy: v1"
const reviewAssessmentActivity = "coordinator_review_assessment"

type reviewAssessmentRecord struct {
	RequestID        string                `json:"request_id"`
	InstructionsHash string                `json:"instructions_hash"`
	EvidenceDigest   string                `json:"evidence_digest"`
	Assessment       inboxReviewEvaluation `json:"assessment"`
}

// A model assessment is evidence of a review, not task acceptance. State changes,
// independent execution checks and approved publication gates remain authoritative.
func reviewAssessment(d *task.TaskDetailResponse, requestID string) (inboxReviewEvaluation, bool) {
	assessment, _, ok := reviewAssessmentWithTime(d, requestID)
	return assessment, ok
}

func reviewAssessmentWithTime(d *task.TaskDetailResponse, requestID string) (inboxReviewEvaluation, time.Time, bool) {
	if d == nil || d.LatestAttempt == nil {
		return inboxReviewEvaluation{}, time.Time{}, false
	}
	var selected *task.TaskActivity
	var assessment inboxReviewEvaluation
	for _, a := range d.Activities {
		if a == nil || a.TaskID != d.ID || a.AttemptID == nil || *a.AttemptID != d.LatestAttempt.ID || a.ActivityType != reviewAssessmentActivity || a.Author != "coordinator" {
			continue
		}
		var record reviewAssessmentRecord
		if json.Unmarshal([]byte(a.Message), &record) != nil || (requestID != "" && record.RequestID != requestID) || record.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) || !inboxReviewEvidenceDigestMatches(d, record.EvidenceDigest) {
			continue
		}
		raw, _ := json.Marshal(record.Assessment)
		if parsed, err := parseInboxReviewEvaluation(string(raw)); err == nil {
			if selected == nil || a.CreatedAt.After(selected.CreatedAt) || (a.CreatedAt.Equal(selected.CreatedAt) && a.ID > selected.ID) {
				selected, assessment = a, parsed
			}
		}
	}
	if selected == nil {
		return inboxReviewEvaluation{}, time.Time{}, false
	}
	return assessment, selected.CreatedAt, true
}
func reviewAssessmentMissing(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	if !inboxReportEvidenceCurrent(d) {
		return false
	}
	_, found := reviewAssessment(d, "")
	return !found
}

// reviewAssessmentSettled reports whether a saved assessment already judged this
// exact attempt evidence.
//
// Settlement is about evidence, not about the attempt outcome or which report
// envelope delivered it. reviewAssessment only returns a record bound to the
// current attempt, the current instructions hash and an evidence digest that
// still matches the task, so a found record proves this evidence has a verdict.
//
// Requiring "current_attempt_report" provenance on top of that made the proof
// invisible for interrupted attempts that report through agent_report: their
// saved verdicts existed, settlement denied them, and the review ladder re-asked
// the model about unchanged evidence. Production minted three assessments of
// digest 3c17d3f1 for one stalled attempt that way, then recorded
// review_assessment_exhausted and parked the task (the ladder's "missing
// verdict" budget was spent on verdicts it already had).
func reviewAssessmentSettled(d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	_, found := reviewAssessment(d, "")
	return found
}

// inboxReviewVerdictExists answers the settlement question from the durable
// ledger before the review ladder advances. The caller's detail snapshot may
// predate a concurrently finishing review that already saved its verdict for
// this exact evidence, so the snapshot alone cannot prove that no verdict
// exists. Reading the store keeps the ladder for a genuinely missing verdict
// instead of turning a stale read into another model review.
func (s *Server) inboxReviewVerdictExists(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if reviewAssessmentSettled(detail) {
		return true
	}
	if s.taskSvc == nil || detail == nil || detail.ID == "" {
		return false
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, detail.ID)
	if err != nil || fresh == nil {
		return false
	}
	return reviewAssessmentSettled(fresh)
}

func inboxReportEvidenceCurrent(d *task.TaskDetailResponse) bool {
	provenance := inboxReportEvidence(d).Provenance
	return provenance == "current_attempt_report" || provenance == "current_runner_finalization"
}

func (s *Server) inboxSourceOrigin(ctx context.Context, d *task.TaskDetailResponse, q db.InboxRequest) db.InboxRequest {
	if d != nil && q.MessageID == d.SourceMessageID && q.RoomID == d.SourceRoomID {
		return q
	}
	if s.projectStudioRepo != nil && d != nil && d.SourceRoomID != "" && d.SourceMessageID != "" {
		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			if requests, err := store.ListInboxRequests(ctx, d.SourceRoomID); err == nil {
				for _, r := range requests {
					if r.MessageID == d.SourceMessageID {
						return r
					}
				}
			}
		}
	}
	return q
}

// lockReviewAssessment serializes assessment saves per task. Two reviews for
// the same attempt can be in flight at once (the finishing ladder step and a
// watchdog reconcile); without serialization both can pass the duplicate
// check against snapshots that predate each other's save and store the same
// verdict twice, re-applying its effects (status flapping, duplicate revision
// comments) as observed in production.
func (s *Server) lockReviewAssessment(taskID string) func() {
	value, _ := s.reviewAssessmentLocks.LoadOrStore(taskID, &sync.Mutex{})
	mu, _ := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// sameReviewVerdict reports whether two assessments are the same verdict for
// dedupe purposes: identical verdict-bearing fields. Revision guidance may
// differ only inside the pending-publication class, where the revision text
// is machine-generated from constants plus an explicitly untrusted reviewer
// appendage and the release handoff, not that appendage, drives the next
// step. Manager reason and visual-inspection prose are narration, not verdict.
func sameReviewVerdict(a, b inboxReviewEvaluation) bool {
	if a.Decision != b.Decision || a.RequestedOutcome != b.RequestedOutcome || a.SourceReview != b.SourceReview ||
		a.RemainingWork != b.RemainingWork || a.Finding != b.Finding || a.Explanation != b.Explanation ||
		a.ManagerAction != b.ManagerAction || !slices.Equal(a.Deliverables, b.Deliverables) {
		return false
	}
	if a.Revision == b.Revision {
		return true
	}
	return pendingPublicationFromAssessment(a) && pendingPublicationFromAssessment(b)
}

// duplicateReviewAssessment finds a stored verdict for the same attempt and
// evidence digest that matches candidate. The candidate is normalized through
// the same parser as stored records so representation differences (empty vs
// nil deliverables, quoting) cannot defeat the comparison.
func duplicateReviewAssessment(d *task.TaskDetailResponse, attemptID, digest string, candidate inboxReviewEvaluation) (inboxReviewEvaluation, bool) {
	if d == nil || attemptID == "" {
		return inboxReviewEvaluation{}, false
	}
	if raw, err := json.Marshal(candidate); err == nil {
		if parsed, err := parseInboxReviewEvaluation(string(raw)); err == nil {
			candidate = parsed
		}
	}
	for i := len(d.Activities) - 1; i >= 0; i-- {
		a := d.Activities[i]
		if a == nil || a.TaskID != d.ID || a.AttemptID == nil || *a.AttemptID != attemptID || a.ActivityType != reviewAssessmentActivity || a.Author != "coordinator" {
			continue
		}
		var record reviewAssessmentRecord
		if json.Unmarshal([]byte(a.Message), &record) != nil || record.EvidenceDigest != digest {
			continue
		}
		raw, err := json.Marshal(record.Assessment)
		if err != nil {
			continue
		}
		stored, err := parseInboxReviewEvaluation(string(raw))
		if err != nil {
			continue
		}
		if sameReviewVerdict(stored, candidate) {
			return stored, true
		}
	}
	return inboxReviewEvaluation{}, false
}

func (s *Server) saveReviewAssessment(ctx context.Context, d *task.TaskDetailResponse, q db.InboxRequest, assessment inboxReviewEvaluation) (inboxReviewEvaluation, error) {
	saved, _, err := s.saveReviewAssessmentDeduped(ctx, d, q, assessment)
	return saved, err
}

// saveReviewAssessmentDeduped stores a review verdict unless another request
// already stored the same verdict for the same attempt and evidence. The
// second return reports that duplicate so callers apply effects only once:
// re-applying is what flapped task status and duplicated revision comments
// when two in-flight reviews finished seconds apart. Same-request replays
// keep the legacy return-previous behavior (duplicate=false); the durable
// verdict plus watchdog recovery re-drive any interrupted effects.
func (s *Server) saveReviewAssessmentDeduped(ctx context.Context, d *task.TaskDetailResponse, q db.InboxRequest, assessment inboxReviewEvaluation) (inboxReviewEvaluation, bool, error) {
	// Native reviewers can build assessments directly. Return the same outcome
	// that the verifier will read back from the durable record.
	assessment = assessment.withDefaultRequestedOutcome()
	origin := s.inboxSourceOrigin(ctx, d, q)
	s.observeInboxPublicationConfiguration(ctx, d, origin)
	if assessment.SourceReview == "pass" {
		source, proof := s.verifiedSupplementalSource(ctx, d)
		visual := s.requireVisualReview(ctx, d, inboxReviewEvaluation{Decision: "pass", VisualInspection: assessment.VisualInspection})
		if source == nil || proof == nil || task.SourceReviewReportHash(d.Activities, d.ID, d.LatestAttempt.ID) == "" || visual.Decision != "pass" || (assessment.Decision != "pass" && !pendingPublicationFromAssessment(assessment)) {
			assessment.SourceReview = "not_checked"
		}
	}
	if previous, found := reviewAssessment(d, q.RequestID); found {
		return previous, false, s.saveNativeSourceReview(ctx, d, q.RequestID, previous)
	}
	record := reviewAssessmentRecord{RequestID: q.RequestID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), EvidenceDigest: inboxReviewEvidenceDigest(d), Assessment: assessment}
	unlock := s.lockReviewAssessment(d.ID)
	defer unlock()
	if previous, found := duplicateReviewAssessment(d, d.LatestAttempt.ID, record.EvidenceDigest, assessment); found {
		return previous, true, nil
	}
	if s.taskSvc != nil {
		// The caller's snapshot may predate a concurrently finishing review
		// that already saved this verdict; read the durable ledger before
		// storing a second copy (same pattern as inboxReviewVerdictExists).
		if fresh, readErr := s.taskSvc.GetTaskDetail(ctx, d.ID); readErr == nil && fresh != nil {
			if previous, found := reviewAssessment(fresh, q.RequestID); found {
				return previous, false, s.saveNativeSourceReview(ctx, d, q.RequestID, previous)
			}
			if previous, found := duplicateReviewAssessment(fresh, d.LatestAttempt.ID, record.EvidenceDigest, assessment); found {
				return previous, true, nil
			}
		}
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return inboxReviewEvaluation{}, false, err
	}
	event := &task.TaskActivity{ID: delegationMessageID("review-assessment:" + q.RequestID + ":" + record.EvidenceDigest), TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: time.Now().UTC()}
	if err = s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
		// A concurrent/retried application may already have stored the same decision.
		if current, readErr := s.taskSvc.GetTaskDetail(ctx, d.ID); readErr == nil {
			if previous, found := reviewAssessment(current, q.RequestID); found {
				return previous, false, nil
			}
		}
		return inboxReviewEvaluation{}, false, errors.New("task review assessment could not be saved")
	}
	d.Activities = append(d.Activities, event)
	return assessment, false, s.saveNativeSourceReview(ctx, d, q.RequestID, assessment)
}
