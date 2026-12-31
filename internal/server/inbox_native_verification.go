package server

import (
	"context"
	"regexp"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

var postDeploySpecificEvidencePattern = regexp.MustCompile(`\b(screenshot|visual|ui|tampilan|layout|mobile|desktop|390px|1440px|browser|tombol|halaman|login|oauth|migras\w*|migration|schema|database|endpoint|status code)\b`)
var postDeployPubOrHealthPattern = regexp.MustCompile(`\b(publish|publikasi|push|merge|deploy\w*|rilis|release|live|health\w*|sehat|branch dev)\b`)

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

// requiresPostDeployLiveInspectionFiles reports whether a commit touches a
// surface (UI, migrations, release/deploy plumbing, or HTTP routes/handlers)
// whose live behavior cannot be certified by independent exact-commit source
// review plus native deployment health verification alone. Fails closed (true)
// for empty or blank inputs.
func requiresPostDeployLiveInspectionFiles(files []string) bool {
	if len(files) == 0 {
		return true
	}
	for _, raw := range files {
		p := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")))
		if p == "" {
			return true
		}
		if isNonRuntimeChangedFiles([]string{raw}) {
			continue
		}
		base := p
		if idx := strings.LastIndex(p, "/"); idx >= 0 {
			base = p[idx+1:]
		}
		switch {
		case strings.HasPrefix(p, "web/"),
			strings.HasSuffix(p, ".tsx"), strings.HasSuffix(p, ".jsx"),
			strings.HasSuffix(p, ".css"), strings.HasSuffix(p, ".scss"),
			strings.HasSuffix(p, ".html"), strings.HasSuffix(p, ".svg"):
			return true
		case strings.HasPrefix(p, "migrations/"), strings.Contains(p, "/migrations/"),
			strings.HasSuffix(p, ".sql"):
			return true
		case strings.HasPrefix(p, ".cuan/"), strings.HasPrefix(p, "scripts/deploy"),
			strings.HasPrefix(p, "scripts/activate-release"),
			base == "dockerfile" || strings.HasPrefix(base, "docker-compose"):
			return true
		case strings.HasPrefix(base, "routes_") && strings.HasSuffix(base, ".go"),
			strings.HasSuffix(base, "_handlers.go"),
			strings.HasSuffix(base, "_handler.go"),
			strings.Contains(p, "api/") && strings.HasSuffix(p, ".go"):
			return true
		}
	}
	return false
}

// allIncompleteDoDArePublicationOrHealth reports whether every still-open DoD
// item is solely about publishing the branch or verifying live release health
// (both already proven natively by NativeReleaseDelivery and /healthz), with no
// UI, visual, migration, or endpoint-specific live check remaining.
func allIncompleteDoDArePublicationOrHealth(items []task.DoDItem) bool {
	hasIncomplete := false
	for _, item := range items {
		if item.Completed || item.NotApplicable {
			continue
		}
		hasIncomplete = true
		lower := strings.ToLower(strings.TrimSpace(item.Text))
		if lower == "" || postDeploySpecificEvidencePattern.MatchString(lower) || !postDeployPubOrHealthPattern.MatchString(lower) {
			return false
		}
	}
	return hasIncomplete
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
	// When an independent read-only verifier already reviewed this exact commit,
	// skip a redundant post-deploy AI inspection session if either:
	//   (a) every changed file is test-only, docs, or standalone CLI, or
	//   (b) the diff touches no UI/migration/deploy/route-handler surface, a
	//       healthy native deploy receipt matches this release, and every
	//       remaining DoD item asks only for publication/live-health proof.
	if proof.SourceVerifierAttemptID != "" {
		if files, fErr := s.projectSvc.ChangedFilesForCommit(ctx, d.ProjectID, delivery.SourceCommit); fErr == nil {
			if isNonRuntimeChangedFiles(files) {
				return false
			}
			if !requiresPostDeployLiveInspectionFiles(files) &&
				hasHealthyNativeDeployReceipt(d, d.LatestAttempt.ID) &&
				allIncompleteDoDArePublicationOrHealth(d.DoDChecklist) {
				return false
			}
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
