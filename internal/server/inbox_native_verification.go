package server

import (
	"context"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// isNonRuntimeChangedFiles reports whether every changed path is a test file,
// markdown documentation, or standalone CLI presentation code, meaning a
// post-deploy live runtime inspection adds no signal beyond the already-passed
// independent source review and test gate.
func isNonRuntimeChangedFiles(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, raw := range files {
		p := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")))
		if p == "" {
			return false
		}
		isDoc := strings.HasSuffix(p, ".md")
		isGoTest := strings.HasSuffix(p, "_test.go")
		isJSTest := strings.HasSuffix(p, ".test.ts") || strings.HasSuffix(p, ".test.tsx") ||
			strings.HasSuffix(p, ".test.js") || strings.HasSuffix(p, ".test.jsx") ||
			strings.HasSuffix(p, ".test.mjs") || strings.HasSuffix(p, ".test.cjs") ||
			strings.HasSuffix(p, ".spec.ts") || strings.HasSuffix(p, ".spec.tsx") ||
			strings.HasSuffix(p, ".spec.js") || strings.HasSuffix(p, ".spec.jsx") ||
			strings.HasSuffix(p, ".spec.mjs") || strings.HasSuffix(p, ".spec.cjs")
		isTestDir := strings.HasPrefix(p, "tests/") || strings.Contains(p, "/tests/") ||
			strings.HasPrefix(p, "__tests__/") || strings.Contains(p, "/__tests__/")
		isStandaloneCLI := (strings.HasPrefix(p, "internal/diagnostics/cli_") && strings.HasSuffix(p, ".go")) ||
			(strings.HasPrefix(p, "cmd/cuan/") && strings.HasSuffix(p, ".go"))
		if !isDoc && !isGoTest && !isJSTest && !isTestDir && !isStandaloneCLI {
			return false
		}
	}
	return true
}

// Delivered native work enters the existing independent read-only inspection
// lane. Successful release process/health never replace original DoD review.
func (s *Server) recoverNativeReleaseVerification(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if d != nil && d.LatestAttempt != nil && (d.LatestAttempt.Status == task.AttemptStatusSucceeded || task.InspectionReportingFailure(d.LatestAttempt, d.Activities)) && (d.Status == task.TaskStatusBlocked || d.Status == task.TaskStatusReview) {
		if previous, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err == nil && previous != nil && previous.Purpose == task.NativeReleaseInspection {
			assessment, found := reviewAssessment(d, "")
			stage := resolveTaskCompletionStage(taskStageInput{
				TaskStatus:                  d.Status,
				LatestAttemptKind:           d.LatestAttempt.Kind,
				LatestAttemptStatus:         d.LatestAttempt.Status,
				AllDoDCompleted:             allDoDItemsCompleted(d.DoDChecklist),
				AcceptanceGapCount:          len(s.executionAcceptanceGaps(ctx, d)),
				IsNativeReleaseInspection:   true,
				InspectionReportingFailure:  task.InspectionReportingFailure(d.LatestAttempt, d.Activities),
				ExplicitVerificationRequest: found && assessment.RemainingWork == "verification",
			})
			if stage == taskStageDone {
				return false
			}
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
	// When an independent read-only verifier already reviewed this exact commit
	// and every changed file is test-only or documentation, skip a redundant
	// post-deploy live inspection session and let normal DoD review finalize.
	if proof.SourceVerifierAttemptID != "" {
		if files, fErr := s.projectSvc.ChangedFilesForCommit(ctx, d.ProjectID, delivery.SourceCommit); fErr == nil && isNonRuntimeChangedFiles(files) {
			return false
		}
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
