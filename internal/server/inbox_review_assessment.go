package server

import (
	"context"
	"encoding/json"
	"errors"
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
	if d == nil || d.LatestAttempt == nil {
		return inboxReviewEvaluation{}, false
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
	return assessment, selected != nil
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

func (s *Server) saveReviewAssessment(ctx context.Context, d *task.TaskDetailResponse, q db.InboxRequest, assessment inboxReviewEvaluation) (inboxReviewEvaluation, error) {
	origin := s.inboxSourceOrigin(ctx, d, q)
	s.observeInboxPublicationConfiguration(ctx, d, origin)
	if assessment.SourceReview == "pass" {
		source, proof := s.verifiedSupplementalSource(ctx, d)
		visual := s.requireVisualReview(ctx, d, inboxReviewEvaluation{Decision: "pass", VisualInspection: assessment.VisualInspection})
		if source == nil || proof == nil || task.SourceReviewReportHash(d.Activities, d.ID, d.LatestAttempt.ID) == "" || visual.Decision != "pass" || (assessment.Decision != "pass" && assessment.RemainingWork != "publication") {
			assessment.SourceReview = "not_checked"
		}
	}
	if previous, found := reviewAssessment(d, q.RequestID); found {
		return previous, s.saveNativeSourceReview(ctx, d, q.RequestID, previous)
	}
	record := reviewAssessmentRecord{RequestID: q.RequestID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), EvidenceDigest: inboxReviewEvidenceDigest(d), Assessment: assessment}
	raw, err := json.Marshal(record)
	if err != nil {
		return inboxReviewEvaluation{}, err
	}
	event := &task.TaskActivity{ID: delegationMessageID("review-assessment:" + q.RequestID + ":" + record.EvidenceDigest), TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: time.Now().UTC()}
	if err = s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
		// A concurrent/retried application may already have stored the same decision.
		if current, readErr := s.taskSvc.GetTaskDetail(ctx, d.ID); readErr == nil {
			if previous, found := reviewAssessment(current, q.RequestID); found {
				return previous, nil
			}
		}
		return inboxReviewEvaluation{}, errors.New("task review assessment could not be saved")
	}
	d.Activities = append(d.Activities, event)
	return assessment, s.saveNativeSourceReview(ctx, d, q.RequestID, assessment)
}
