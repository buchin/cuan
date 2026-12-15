package server

import (
	"context"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// Delivered native work enters the existing independent read-only inspection
// lane. Successful release process/health never replace original DoD review.
func (s *Server) recoverNativeReleaseVerification(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if d != nil && d.LatestAttempt != nil && (d.LatestAttempt.Status == task.AttemptStatusSucceeded || task.InspectionReportingFailure(d.LatestAttempt, d.Activities)) && (d.Status == task.TaskStatusBlocked || d.Status == task.TaskStatusReview) {
		if previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err == nil && previous != nil && previous.Purpose == task.NativeReleaseInspection {
			for _, origin := range requests {
				if origin.RequestID == previous.SourceRequestID && origin.OwnerID == previous.OwnerID && origin.RoomID == previous.RoomID && s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) && s.recoverChangedOutcomeInspection(ctx, d, origin) {
					return true
				}
			}
		}
	}

	if d != nil && d.LatestAttempt != nil && d.LatestAttempt.Status == task.AttemptStatusFailed {
		if s.recoverNativeCheckRecipe(ctx, d, requests) {
			return true
		}
		if s.recoverNativeInspectionReporting(ctx, d, requests) {
			return true
		}
		if s.recoverNativeVisualCheckFailure(ctx, d, requests) {
			return true
		}
		return s.recoverNativeReleaseVerifier(ctx, d, requests)
	}
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != task.AttemptStatusSucceeded || d.Status != task.TaskStatusReview || s.projectSvc == nil {
		return false
	}
	delivery, err := task.NativeReleaseDeliveryForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || delivery == nil {
		return false
	}
	intent, err := task.NativeReleaseIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || intent == nil {
		return false
	}
	p, err := s.projectSvc.TaskContext(ctx, d.ProjectID, d.Instructions)
	if err != nil || p == nil || p.IsArchived {
		return false
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Commit != delivery.TargetCommit || !strings.EqualFold(observed.Repository, delivery.Repository) {
		return false
	}
	proof := &task.LiveInspectionIntent{Purpose: task.NativeReleaseInspection, SourceAttemptID: d.LatestAttempt.ID, SourceCommit: delivery.SourceCommit, TargetCommit: delivery.TargetCommit, Repository: delivery.Repository, OwnerID: intent.OwnerID, RoomID: intent.RoomID, SourceRequestID: intent.SourceRequestID, InstructionsHash: delivery.InstructionsHash, ObservedAt: observed.ObservedAt}
	if intent.SourceReviewAttemptID != "" {
		if review, err := task.NativeSourceReviewForAttempt(ctx, s.taskSvc.Store(), &d.Task, intent.SourceReviewAttemptID); err == nil && review != nil && review.SourceCommit == delivery.SourceCommit && review.InstructionsHash == delivery.InstructionsHash && review.SourceAttemptID == delivery.SourceAttemptID {
			if verifierAttempt, err := s.taskSvc.Store().GetAttempt(ctx, intent.SourceReviewAttemptID); err == nil && verifierAttempt != nil && verifierAttempt.FinishedAt != nil && !observed.ObservedAt.Before(*verifierAttempt.FinishedAt) && !verifierAttempt.CancelRequested && verifierAttempt.CanceledAt == nil {
				proof.SourceVerifierAttemptID = intent.SourceReviewAttemptID
			}
		}
	}
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, proof) != nil {
		return false
	}
	for _, origin := range requests {
		if origin.RequestID == intent.SourceRequestID && origin.OwnerID == intent.OwnerID && origin.RoomID == intent.RoomID {
			return s.startLiveResultInspection(ctx, d, origin, proof, false)
		}
	}
	return false
}

func (s *Server) recoverNativeInspectionReporting(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if s.projectSvc == nil || (d.Status != task.TaskStatusReview && d.Status != task.TaskStatusBlocked) || !task.InspectionReportingFailure(d.LatestAttempt, d.Activities) {
		return false
	}
	previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || previous == nil || previous.Purpose != task.NativeReleaseInspection || previous.ReportingRecoveryAttemptID != "" {
		return false
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Repository != previous.Repository {
		return false
	}
	if observed.Commit != previous.TargetCommit {
		contained, err := s.projectSvc.PublishedCommitContained(ctx, d.ProjectID, previous.TargetCommit, observed.Commit)
		if err != nil || !contained {
			return false
		}
	}
	proof := *previous
	proof.ReportingRecoveryAttemptID = d.LatestAttempt.ID
	proof.TargetCommit, proof.ObservedAt = observed.Commit, observed.ObservedAt
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &proof) != nil {
		return false
	}
	for _, origin := range requests {
		if origin.RequestID == proof.SourceRequestID && origin.OwnerID == proof.OwnerID && origin.RoomID == proof.RoomID && s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) && s.taskContinuationAfterCancel(ctx, origin, d) && s.liveInspectionReadScopeAllowed(ctx, d, proof.SourceAttemptID) {
			return s.startLiveResultInspection(ctx, d, origin, &proof, false)
		}
	}
	return false
}

// A native inspection that died in the runner-owned registered visual
// checks before any model started has no report to review and no other
// bounded recovery lane. One fresh inspection is permitted when a newer
// release supersedes the inspected target and contains it; the single-use
// verifier-recovery slot is validated again at claim time.
func (s *Server) recoverNativeVisualCheckFailure(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if s.projectSvc == nil || (d.Status != task.TaskStatusReview && d.Status != task.TaskStatusBlocked) || !task.NativeVisualCheckFailure(d.LatestAttempt, d.Activities) {
		return false
	}
	previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || previous == nil || previous.Purpose != task.NativeReleaseInspection || previous.VerifierRecoveryAttemptID != "" || previous.ReportingRecoveryAttemptID != "" {
		return false
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Repository != previous.Repository || observed.Commit == previous.TargetCommit {
		return false
	}
	contained, err := s.projectSvc.PublishedCommitContained(ctx, d.ProjectID, previous.TargetCommit, observed.Commit)
	if err != nil || !contained {
		return false
	}
	proof := *previous
	proof.VerifierRecoveryAttemptID = d.LatestAttempt.ID
	proof.TargetCommit, proof.ObservedAt = observed.Commit, observed.ObservedAt
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &proof) != nil {
		return false
	}
	for _, origin := range requests {
		if origin.RequestID == proof.SourceRequestID && origin.OwnerID == proof.OwnerID && origin.RoomID == proof.RoomID && s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) && s.taskContinuationAfterCancel(ctx, origin, d) && s.liveInspectionReadScopeAllowed(ctx, d, proof.SourceAttemptID) {
			return s.startLiveResultInspection(ctx, d, origin, &proof, false)
		}
	}
	return false
}

func (s *Server) recoverNativeReleaseVerifier(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if s.projectSvc == nil || (d.Status != task.TaskStatusReview && d.Status != task.TaskStatusBlocked) || (d.LatestAttempt.ErrorMessage != task.StaleInspectionReleaseMessage && !task.InspectionInfrastructureFailure(d.LatestAttempt, d.Activities)) {
		return false
	}
	previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || previous == nil || previous.Purpose != task.NativeReleaseInspection || previous.VerifierRecoveryAttemptID != "" {
		return false
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil || observed.Repository != previous.Repository {
		return false
	}
	if d.LatestAttempt.ErrorMessage == task.StaleInspectionReleaseMessage && observed.Commit == previous.TargetCommit {
		return false
	}
	// A newer release must contain the delivered target as well as its original
	// implementation (enforced again by native snapshot preparation).
	contained, err := s.projectSvc.PublishedCommitContained(ctx, d.ProjectID, previous.TargetCommit, observed.Commit)
	if err != nil || !contained {
		return false
	}
	proof := *previous
	proof.VerifierRecoveryAttemptID = d.LatestAttempt.ID
	proof.TargetCommit, proof.ObservedAt = observed.Commit, observed.ObservedAt
	if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &proof) != nil {
		return false
	}
	for _, origin := range requests {
		if origin.RequestID == proof.SourceRequestID && origin.OwnerID == proof.OwnerID && origin.RoomID == proof.RoomID && s.reviewSnapshotRecoveryAuthorized(ctx, d, origin) && s.taskContinuationAfterCancel(ctx, origin, d) && s.liveInspectionReadScopeAllowed(ctx, d, proof.SourceAttemptID) {
			return s.startLiveResultInspection(ctx, d, origin, &proof, false)
		}
	}
	return false
}
