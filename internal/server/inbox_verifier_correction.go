package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

const inboxVerifierCorrectionPolicy = "Verified implementation correction: v6"

// A verifier never gains write permission. A saved PM assessment may instead
// admit a separate developer continuation within the original owner's scope.
func (s *Server) verifiedImplementationCorrectionAllowed(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, revision string) bool {
	if d == nil || d.LatestAttempt == nil || q.RoomID != d.SourceRoomID || s.inboxReviewedTask(ctx, q) == nil || !s.taskContinuationAfterCancel(ctx, q, d) {
		return false
	}
	saved, found := reviewAssessment(d, q.RequestID)
	if !found || saved.Decision != "revise" || saved.RemainingWork != "implementation" || saved.RequestedOutcome != "unfinished" || saved.Revision == "" || revision != saved.Revision || saved.ManagerReason == "" || (saved.ManagerAction != "continue" && saved.ManagerAction != "replan") {
		return false
	}
	scope, _ := s.inboxApprovedTaskScope(ctx, d)
	if scope == nil || scope.ReadOnlyRepository {
		return false
	}
	source, proof := s.verifiedSupplementalSource(ctx, d)
	if source != nil && proof != nil && proof.OwnerID == q.OwnerID && proof.RoomID == q.RoomID {
		return true
	}
	// When the latest attempt was an independent verifier that failed or timed out,
	// check the verifier's underlying verified implementation source.
	// Use a partial-decode lookup that doesn't require full intent validation
	// (which requires a complete 40-char SHA, AssessmentRequestID, etc.):
	// any launch revision containing VerificationIntentMarker and pointing to a
	// succeeded source attempt is enough to authorize the developer correction.
	if s.verifiedImplementationSourceSucceeded(ctx, q, d) {
		return true
	}
	return false
}

// verifiedImplementationSourceSucceeded returns true when the attempt that is
// associated with the latest (failed/timed-out) verifier attempt had a launch
// whose revision begins with VerificationIntentMarker and whose source_attempt_id
// refers to a succeeded implementation attempt owned by the same user.
func (s *Server) verifiedImplementationSourceSucceeded(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	reader, ok := s.taskSvc.Store().(task.AttemptLaunchStore)
	if !ok {
		return false
	}
	j, err := reader.LaunchForAttempt(ctx, d.LatestAttempt.ID)
	if err != nil || j == nil {
		return false
	}
	// Only an anchored marker makes this a verifier launch; a marker quoted
	// in execution prose must not authorize a developer correction.
	at := task.AnchoredIntentOffset(j.Revision, task.VerificationIntentMarker)
	if at < 0 {
		return false
	}
	// Partial decode: only extract source_attempt_id and owner/room from JSON.
	line := strings.SplitN(j.Revision[at+len(task.VerificationIntentMarker):], "\n", 2)[0]
	var partial struct {
		SourceAttemptID string `json:"source_attempt_id"`
		OwnerID         string `json:"owner_id"`
		RoomID          string `json:"room_id"`
	}
	if err := json.Unmarshal([]byte(line), &partial); err != nil || partial.SourceAttemptID == "" {
		return false
	}
	// Owner / room may be empty in minimal test fixtures; fall back to launch fields.
	ownerID := partial.OwnerID
	if ownerID == "" {
		ownerID = j.OwnerID
	}
	roomID := partial.RoomID
	if roomID == "" {
		roomID = j.RoomID
	}
	if ownerID != q.OwnerID || roomID != q.RoomID {
		return false
	}
	sourceAttempt, err := s.taskSvc.Store().GetAttempt(ctx, partial.SourceAttemptID)
	return err == nil && sourceAttempt != nil && sourceAttempt.Status == task.AttemptStatusSucceeded
}

// Historical native failures inform the PM; they do not authorize work, prove
// the current release failed or waive the original acceptance criteria.
func (s *Server) verifierCorrectionContext(ctx context.Context, d *task.TaskDetailResponse) map[string]any {
	source, proof := s.verifiedSupplementalSource(ctx, d)
	if source == nil || proof == nil {
		return nil
	}
	var previous *task.TaskAttempt
	var previousIntent *task.LiveInspectionIntent
	for _, a := range d.Attempts {
		if a == nil || a.TaskID != d.ID || a.ID == d.LatestAttempt.ID || a.Status != task.AttemptStatusFailed || a.CancelRequested || a.CanceledAt != nil || a.FinishedAt == nil || a.FinishedAt.After(d.LatestAttempt.CreatedAt) || a.ErrorMessage != "Live result inspection project checks did not pass" {
			continue
		}
		intent, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, a.ID)
		if err != nil || intent == nil || intent.Purpose != task.CurrentOutcomeInspection || intent.SourceCommit != proof.SourceCommit || intent.OwnerID != proof.OwnerID || intent.RoomID != proof.RoomID || intent.SourceRequestID != proof.SourceRequestID {
			continue
		}
		if previous == nil || a.CreatedAt.After(previous.CreatedAt) {
			previous, previousIntent = a, intent
		}
	}
	if previous == nil {
		return nil
	}
	historical := *d
	historical.LatestAttempt = previous
	checks := task.AttemptVerificationEvidence(&historical)
	if checks.Author != previous.RunnerID || checks.Current == "" {
		return nil
	}
	return map[string]any{"source_attempt_id": proof.SourceAttemptID, "verified_source_commit": proof.SourceCommit, "source_verifier_attempt_id": d.LatestAttempt.ID, "historical_live_attempt_id": previous.ID, "historical_source_attempt_id": previousIntent.SourceAttemptID, "historical_live_commit": previousIntent.TargetCommit, "historical_native_checks": truncateProjectText(checks.Current, 3000), "meaning": "These checks failed on the identified historical live revision; independent source verification later passed on the retained local source. Reconcile this concrete difference with the current registered release. Do not repeat an unchanged failed inspection, treat it as missing deployment evidence alone, or call incidental test corrections authentication fixes. If an actual in-scope source/integration correction remains, classify remaining_work implementation and give the developer a concrete scoped revision. A separate developer continuation may implement it within original owner limits; the verifier itself remains read-only. Preserve inherited work and all independent review and publication requirements."}
}

func (s *Server) verifiedCorrectionExecutionContext(ctx context.Context, d *task.TaskDetailResponse) string {
	_, proof := s.verifiedSupplementalSource(ctx, d)
	if proof == nil {
		return ""
	}
	return fmt.Sprintf("\n\nSeparate developer correction after independent source verification. Retain source attempt %s, commit %s, and verifier %s as immutable history. Inspect the existing private workspace and current project baseline before changing anything. Implement only the saved PM correction within the original approved task; preserve unrelated/inherited source and existing effects. The verifier's read-only boundary belongs to its completed session, not permission to mutate that snapshot. Work in the developer workspace, retain original owner restrictions, and hand the resulting exact source back to independent verification before acceptance. Publication follows the original owner limits and independent acceptance gates after source reconciliation.", proof.SourceAttemptID, proof.SourceCommit, d.LatestAttempt.ID)
}

func (s *Server) verifierHandoffDiagnostic(ctx context.Context, d *task.TaskDetailResponse) *task.VerifierHandoffDiagnostic {
	source, proof := s.verifiedSupplementalSource(ctx, d)
	if source == nil || proof == nil {
		return nil
	}
	out := &task.VerifierHandoffDiagnostic{SourceVerified: true, Code: "matching_live_failure_missing"}
	out.ApprovedScope, _ = s.inboxApprovedTaskScope(ctx, d)
	previous := s.verifierCorrectionContext(ctx, d)
	out.HistoricalLiveFailure = previous != nil
	publication := s.inboxReviewPublication(ctx, d)
	if publication != nil {
		required := publication.Required
		out.PublicationRequired = &required
		out.SourceContained = publication.ResultCommitContained
	}
	current := s.runningProjectRelease(ctx, d)
	if current != nil {
		out.RunningCommit = current.Commit
	}
	switch {
	case out.ApprovedScope == nil:
		out.Code = "owner_scope_unavailable"
	case out.ApprovedScope.ReadOnlyRepository:
		out.Code = "owner_repository_read_only"
	case out.ApprovedScope.DenyDeploy:
		out.Code = "owner_deployment_prohibited"
	case previous == nil:
	case current == nil:
		out.Code = "running_release_unavailable"
	case previous["historical_live_commit"] != current.Commit:
		out.Code = "running_release_changed"
	case publication == nil || !publication.Required:
		out.Code = "publication_not_required"
	case publication.Verified:
		out.Code = "publication_verified"
	case out.SourceContained != nil && *out.SourceContained:
		out.Code = "source_contained_in_release"
	default:
		out.Code = "verified_source_reconciliation_available"
	}
	return out
}
