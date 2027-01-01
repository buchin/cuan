package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

const independentAcceptanceGuidance = "For each original criterion, identify the actual observed check and what its assertions establish. Inspect whether existing tests cover the requested behavior before relying on them. For safety or rejection boundaries, independently exercise representative invalid inputs and verify their actual effects, using temporary fixtures or overlays outside the repository. Derive cases from the original requirement rather than copying the implementation's assumptions. A passing test count is not coverage proof. Mark an untested criterion incomplete; never claim full security or 100% verification from existing green tests alone. Retain reproducible commands, results and precise remaining gaps in the report."

const inboxVerificationReviewPolicy = "Verification review policy: v1"

func verificationClassificationMissing(d *task.TaskDetailResponse) bool {
	if d == nil {
		return false
	}
	assessment, found := reviewAssessment(d, "")
	return found && assessment.RemainingWork == "" && d.LatestAttempt != nil && d.LatestAttempt.Status == task.AttemptStatusSucceeded && inboxReportEvidence(d).Provenance == "current_attempt_report"
}

// verificationAdmission resolves the exact implemented source one independent
// verifier would inspect and reports a refusal reason when admission is
// impossible. The refusal is a permanent eligibility outcome: capacity and
// launch storage failures happen later and are retryable. Both the review path
// and the deferred-admission sweep read this one definition, so the sweep can
// never spend its bounded retries on a source the review path already refused.
func (s *Server) verificationAdmission(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, assessment inboxReviewEvaluation) (*task.TaskDetailResponse, *task.VerificationIntent, *db.InboxRequest, string) {
	// Verification may itself be an unmet original criterion. Admission is a
	// read-only evidence run, not acceptance: the original checklist stays
	// incomplete until the verifier supplies current observed evidence.
	if d == nil || d.LatestAttempt == nil || q.RoomID != d.SourceRoomID || d.Status == "cancelled" || d.Status == "canceled" || d.Status == task.TaskStatusDone || d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil || assessment.Decision != "revise" || assessment.RemainingWork != "verification" {
		return nil, nil, nil, "Source verification is not eligible for this attempt."
	}
	// Require the exact saved assessment, never text inferred from a chat promise.
	saved, ok := reviewAssessment(d, q.RequestID)
	if !ok || !saved.Equal(assessment) || d.CommitSHA == "" {
		return nil, nil, nil, "The current source verification assessment is unavailable."
	}
	sourceDetail := d
	live, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil {
		return nil, nil, nil, "The source inspection intent could not be validated."
	}
	if live != nil {
		if live.OwnerID != q.OwnerID {
			return nil, nil, nil, "The source inspection owner does not match."
		}
		sourceDetail = s.testedSourceAfterFailedInspection(ctx, d, live)
		if sourceDetail == nil {
			return nil, nil, nil, "This attempt already belongs to a live-result inspection."
		}
	}
	var latestVerification *task.VerificationIntent
	if sourceDetail == d {
		latestVerification, err = task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
		if err != nil {
			return nil, nil, nil, "The source verification intent could not be validated."
		}
		if latestVerification != nil {
			if tested := s.testedSourceAfterFailedVerification(ctx, d, latestVerification); tested != nil {
				sourceDetail = tested
			}
		}
	}
	if sourceDetail.ResultKind != "implementation" {
		return nil, nil, nil, "The source is not an implemented result."
	}
	previousIntent, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &sourceDetail.Task, sourceDetail.LatestAttempt.ID)
	if err != nil {
		return nil, nil, nil, "The source verification intent could not be validated."
	}
	var recovery *task.VerificationIntent
	if previousIntent != nil {
		recovery = s.verificationRuntimeRecoveryProof(ctx, q, d, previousIntent, assessment)
		if recovery == nil {
			return nil, nil, nil, "A separate verifier recovery is not authorized."
		}
	} else if latestVerification != nil && task.SnapshotStoppedVerification(d.LatestAttempt) {
		// The newest attempt was the verifier itself, and it died before
		// any model work because its exact source commit was unavailable
		// in the snapshot source. A fresh launch at the original request
		// identity collides with the stopped one, so the typed snapshot
		// recovery is the only honest route.
		recovery = s.verificationSnapshotRecoveryProof(ctx, q, d, latestVerification)
		if recovery == nil {
			return nil, nil, nil, "A snapshot recovery is not authorized."
		}
	} else if latestVerification != nil && task.ReadOnlyScopeStoppedVerification(d.LatestAttempt) {
		// The newest attempt was the verifier itself, and it failed only because
		// the platform could not prove its own read-only snapshot. A fresh launch
		// at the original request identity collides with the stopped one, so the
		// typed recovery is the only honest route - and it still requires an
		// audit capability that is not the one that just failed.
		recovery = s.verificationScopeRecoveryProof(ctx, q, d, latestVerification)
		if recovery == nil {
			return nil, nil, nil, "A scope-audit recovery is not authorized."
		}
	} else if !task.VerificationSourceSettled(sourceDetail) {
		return nil, nil, nil, "Required project checks have not passed for this source."
	}
	// The original owner authorization is part of eligibility, not admission
	// latency: no retry can create it. Keep it inside this one preflight so the
	// deferred sweep and the review path agree on what is permanently refused.
	repository, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return nil, nil, nil, "Source verification request storage is unavailable."
	}
	requests, err := repository.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		return nil, nil, nil, "The source verification authorization could not be read."
	}
	var origin *db.InboxRequest
	if d.SourceMessageID == "" {
		// Owner-launched work (scheduled routine, direct owner run) has no
		// originating Inbox message to match. Its recorded launch is the
		// authorization lineage: the same durable launch the interruption
		// recovery already trusts, bound here to the reviewing request's
		// owner. Demanding a message match made every such task permanently
		// inadmissible to verification even though its source, assessment
		// and launch provenance all agreed.
		if provenance := s.ownerLaunchedProvenance(ctx, d, q); provenance != nil && provenance.SourceRequestID != "" {
			origin = &db.InboxRequest{RequestID: provenance.SourceRequestID, OwnerID: provenance.OwnerID, RoomID: provenance.RoomID, AgentID: provenance.AgentID}
		} else if inboxDelegationLineage(d) {
			for i := range requests {
				candidate := &requests[i]
				if candidate.OwnerID == q.OwnerID && s.originMatchesTask(ctx, d, *candidate) && s.reviewSnapshotRecoveryAuthorized(ctx, d, *candidate) {
					origin = candidate
					break
				}
			}
		}
	} else {
		for i := range requests {
			candidate := &requests[i]
			if matchMessageID(candidate.MessageID, d.SourceMessageID) && candidate.OwnerID == q.OwnerID && s.reviewSnapshotRecoveryAuthorized(ctx, d, *candidate) {
				origin = candidate
				break
			}
		}
	}
	if origin == nil {
		return nil, nil, nil, "The original source verification authorization is unavailable."
	}
	return sourceDetail, recovery, origin, ""
}

// This is one supplemental read-only verification for an already tested commit,
// not a reset or extension of the implementation correction budget.
func (s *Server) startVerificationFollowup(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, assessment inboxReviewEvaluation) (string, bool) {
	sourceDetail, recovery, origin, refusal := s.verificationAdmission(ctx, q, d, assessment)
	if sourceDetail == nil {
		return refusal, false
	}
	proof := task.VerificationIntent{IsolatedWorkspace: true, SourceAttemptID: sourceDetail.LatestAttempt.ID, SourceCommit: d.CommitSHA, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), OwnerID: q.OwnerID, RoomID: q.RoomID, SourceRequestID: origin.RequestID, AssessmentRequestID: q.RequestID, SourceVerificationHash: task.VerificationSummaryHash(task.AttemptVerificationEvidence(sourceDetail).Current)}
	if recovery != nil {
		proof = *recovery
	}
	visualEvidence := "Use CUAN_TASK_ARTIFACTS_DIR for verification output and attach session:PATH artifacts when required."
	if s.verificationFollowupRequiresBrowserVisual(ctx, d, assessment.Revision) {
		visualEvidence = "Use CUAN_TASK_ARTIFACTS_DIR for output and attach session:mobile.png, session:desktop.png and the actual inspection report. If the implementation attempt already produced passing real-component/browser screenshots covering the required viewports for this exact commit, inspect those attached artifacts first (do not repeat verify-ui.sh across multiple areas or rerun the full suite when targeted screenshots already cover the change). Only run a single fresh targeted browser capture (e.g. CUAN_UI_AREAS=<area> ./scripts/verify-ui.sh ...) when coverage is missing or stale. Use the installed native browser tool when capturing. Never use generated images, image-generation tools or HTML mockups as application screenshot evidence."
	}
	runnerChecksEvidence := "\nRun targeted package/test checks (for example `go test -short ./pkg -run ...`) rather than uncached full-package runs (such as `go test -count=1 ./internal/server`) when focused tests cover the changed path; the runner executes the registered project verification separately."
	if proof.SourceVerificationHash != "" && task.VerificationSourceChecksPassed(sourceDetail) {
		runnerChecksEvidence = "\nNative runner verification on source " + d.CommitSHA + " (attempt " + proof.SourceAttemptID + ") already executed and passed the registered project check suite; do not repeat the full registered build or unit-test suite unless investigating a concrete gap. Focus on auditing the exact git diff against every original requirement and negative boundary, inspecting existing test/visual evidence, and running targeted checks only for uncovered requirements."
	}
	raw, _ := json.Marshal(proof)
	revision := readOnlyLaunchScope + task.VerificationIntentMarker + string(raw) + "\nVerify only the remaining evidence for the exact implemented commit. This isolated verification snapshot contains only the exact implemented commit and its immediate parent; unrelated local or remote branch refs are intentionally excluded, and merge/push/deployment to main is handled separately after source verification. Do not modify code, configuration, tests, documentation, git index, refs or commits, and do not fail verification merely because branch refs, merge or push are unavailable in this read-only snapshot, or because optional pre-existing database/DSN tests skip when external test credentials (such as CUAN_LIFECYCLE_SQL_DSN, CUAN_PROGRESS_TEST_DATABASE_URL, or any other unset *_DSN/*_DATABASE_URL env) are unset outside that changed path. Never write compiled binaries or build outputs inside this snapshot (for Go builds, always pass -o /tmp/... or use go test/go vet). Preserve existing work; reconcile uncertain prior effects. " + visualEvidence + runnerChecksEvidence + " Set up any required verification tools outside the repository. Report concrete checks and unchanged original criteria; never invent acceptance or publication. " + independentAcceptanceGuidance + "\nRemaining gap:\n" + truncateProjectText(assessment.Revision, 2500)
	requestID := task.VerificationRequestID(d.ID, d.CommitSHA, proof.SourceAttemptID)
	if proof.RecoveryAttemptID != "" {
		requestID = task.VerificationRecoveryRequestID(d.ID, d.CommitSHA)
	}
	candidate := &task.TaskLaunch{TaskID: d.ID, ProjectID: d.ProjectID, RequestID: requestID, OwnerID: q.OwnerID, RoomID: q.RoomID, SourceRequestID: origin.RequestID, InstructionsHash: proof.InstructionsHash, Revision: revision}
	if _, err := task.VerificationIntentForLaunch(&d.Task, candidate); err != nil {
		return "The source verification scope could not be validated.", false
	}
	// One developer attempt and exact commit have one immutable intent. Another
	// developer handoff at the same SHA has different native evidence and cannot
	// reuse an older verifier's source binding.
	previous, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID))
	if err != nil && !errors.Is(err, task.ErrTaskNotFound) {
		return "The saved source verification launch could not be read.", false
	}
	if previous != nil {
		if parsed, validationErr := task.VerificationIntentForLaunch(&d.Task, previous); validationErr == nil && parsed != nil && (previous.State == "queued" || previous.State == "claimed" || previous.State == "started") {
			return verificationFollowupNotice(d, assessment), true
		}
		return "The saved source verification launch is no longer active.", false
	}
	launchNotice := s.startAuthorizedLaunch(ctx, q, d, requestID, origin.RequestID, revision)
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID))
	if err != nil || launch == nil || (launch.State != "queued" && launch.State != "claimed" && launch.State != "started") {
		return launchNotice, false
	}
	// The launch text is operational copy; a short factual notice follows only a
	// durable intent, never the model's unsupported continuation promise.
	return verificationFollowupNotice(d, assessment), true
}

func verificationFollowupNotice(d *task.TaskDetailResponse, assessment inboxReviewEvaluation) string {
	return deduplicateWorkLinks(strings.TrimSpace(assessment.Finding) + "\n\nCuan menyiapkan verifikasi tambahan pada hasil yang sama.\n\n[View work](" + taskWebPath(d.ProjectID, d.ID) + ")")
}

// An approval of a verification card retains the saved review and source.
// The owner's button press does not create another implementation revision.
func (s *Server) resumeApprovedVerification(ctx context.Context, owner db.InboxRequest, d *task.TaskDetailResponse, reviewID string, assessment inboxReviewEvaluation) string {
	refusal := "Cuan belum bisa menjadwalkan verifikasi untuk hasil yang tersimpan."
	link := "\n\n[View work](" + taskWebPath(d.ProjectID, d.ID) + ")"
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return refusal + link
	}
	requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		return refusal + link
	}
	for _, reviewed := range requests {
		if reviewed.RequestID != reviewID || reviewed.OwnerID != owner.OwnerID || reviewed.State != "completed" {
			continue
		}
		if s.startReviewedLiveInspection(ctx, reviewed, d, assessment) {
			return "Cuan memeriksa hasil pekerjaan pada versi yang sudah berjalan." + link
		}
		if notice, started := s.startVerificationFinalization(ctx, reviewed, d, assessment); started {
			return notice
		}
		if notice, started := s.startVerificationFollowup(ctx, reviewed, d, assessment); started {
			return deduplicateWorkLinks(notice + link)
		}
		if notice, started := s.startApprovedVerifiedContinuation(ctx, owner, reviewed, d, assessment); started {
			return deduplicateWorkLinks(notice + link)
		}
		if d.PRURL != "" {
			return "Pemeriksaan kode sudah lulus dan tersimpan, tetapi langkah lanjutan otomatis belum bisa dijalankan karena izin tugas saat ini tidak mengizinkannya. Ente bisa meninjau atau menggabungkan perubahan langsung di " + d.PRURL + "." + link
		}
		return "Pemeriksaan terakhir sudah tersimpan, tetapi langkah berikutnya belum bisa dimulai otomatis dalam batas izin tugas yang tercatat. Belum ada pekerjaan baru yang dijalankan." + link
	}
	return refusal + link
}

// A read-only verifier can finish successfully and still identify approved work
// that requires the normal project runner (for example, exercising an already
// authorized staging flow). That is not verifier recovery: continue the
// original task under its saved owner scope, using the owner's explicit
// approval of this review. Keep the completed verifier and its exact-source
// receipt as immutable history.
func declineVerifiedContinuation(taskID, reviewID, reason string) (string, bool) {
	log.Printf("[VerifiedContinuation] task=%s review=%s declined: %s", taskID, reviewID, reason)
	return "", false
}

func (s *Server) startApprovedVerifiedContinuation(ctx context.Context, owner, reviewed db.InboxRequest, d *task.TaskDetailResponse, assessment inboxReviewEvaluation) (string, bool) {
	taskID := ""
	if d != nil {
		taskID = d.ID
	}
	if d == nil || d.LatestAttempt == nil || d.SourceRoomID == "" || owner.OwnerID == "" || owner.RoomID != d.SourceRoomID || owner.RequestID == "" || owner.RequestID == reviewed.RequestID ||
		assessment.Decision != "revise" || assessment.RemainingWork != "verification" || assessment.RequestedOutcome == "needs_input" || assessment.ManagerReason == "" || assessment.Revision == "" ||
		(assessment.ManagerAction != "continue" && assessment.ManagerAction != "replan") || !s.taskContinuationAfterCancel(ctx, owner, d) {
		return declineVerifiedContinuation(taskID, reviewed.RequestID, "assessment_or_owner_precondition_failed")
	}
	if saved, ok := reviewAssessment(d, reviewed.RequestID); !ok || !saved.Equal(assessment) {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "saved_assessment_mismatch")
	}
	approvalMessage, err := s.projectStudioRepo.GetMessageByID(ctx, owner.MessageID)
	if err != nil || approvalMessage == nil || approvalMessage.RoomID != owner.RoomID || approvalMessage.AuthorType != "user" || approvalMessage.AuthorID != owner.OwnerID {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "approval_message_invalid")
	}
	approvedScope, _ := s.inboxApprovedTaskScope(ctx, d)
	if approvedScope == nil || approvedScope.ReadOnlyRepository {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "approved_scope_missing_or_readonly")
	}
	// Require a completed successful verifier of the same, unchanged commit.
	// This path must not turn a failed verifier or an unverified report into
	// permission for a writable execution.
	latest := d.LatestAttempt
	if latest.Status != task.AttemptStatusSucceeded || latest.CancelRequested || latest.CanceledAt != nil || latest.ExitCode == nil || *latest.ExitCode != 0 || latest.FinishedAt == nil {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "latest_attempt_not_succeeded_verifier")
	}
	latestProof, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &d.Task, latest.ID)
	if err != nil || latestProof == nil {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "verification_source_invalid")
	}
	source, proof := s.verifiedSupplementalSource(ctx, d)
	if source == nil || proof == nil || latestProof.SourceAttemptID != proof.SourceAttemptID || latestProof.SourceCommit != proof.SourceCommit ||
		proof.OwnerID != owner.OwnerID || proof.RoomID != owner.RoomID || proof.SourceCommit != d.CommitSHA || source.LatestAttempt == nil {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "supplemental_source_proof_mismatch")
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "request_repo_unavailable")
	}
	requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "list_requests_failed")
	}
	var origin *db.InboxRequest
	approvalRecorded := false
	for i := range requests {
		candidate := &requests[i]
		if candidate.RequestID == owner.RequestID && candidate.MessageID == owner.MessageID && candidate.OwnerID == owner.OwnerID && candidate.RoomID == owner.RoomID && (candidate.State == "running" || candidate.State == "completed") {
			approvalRecorded = true
		}
		if candidate.OwnerID == owner.OwnerID && candidate.RoomID == d.SourceRoomID && candidate.MessageID == d.SourceMessageID && s.reviewSnapshotRecoveryAuthorized(ctx, d, *candidate) {
			origin = candidate
		}
	}
	if !approvalRecorded || origin == nil || !s.taskContinuationAfterCancel(ctx, *origin, d) {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "origin_or_approval_record_missing")
	}
	requestID := delegationMessageID("owner-approved-verifier-continuation:" + d.ID + ":" + owner.RequestID)
	revision := s.verifiedCorrectionExecutionContext(ctx, d) + "\n\nOwner-approved continuation of the original task. Preserve existing work and diagnostics. Continue only the saved, unfinished acceptance criteria below, using the original task instructions, project settings, and owner-approved access. Do not expand access or repeat completed external effects. Report observed results and any remaining gap; do not claim completion without evidence.\n\n" + truncateProjectText(assessment.Revision, 6000)
	s.startAuthorizedLaunch(ctx, owner, d, requestID, origin.RequestID, revision)
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID))
	if err != nil || launch == nil || (launch.State != "queued" && launch.State != "claimed" && launch.State != "started") {
		return declineVerifiedContinuation(d.ID, reviewed.RequestID, "launch_not_started")
	}
	s.publishInbox(d.SourceRoomID)
	return "Gue lanjutkan tugas yang sama lewat runner proyek, sesuai izin awal dan persetujuan ente. Hasil pemeriksaan sebelumnya tetap tercatat; gue kabari setelah langkah yang tersisa selesai diperiksa.\n\n[View work](" + taskWebPath(d.ProjectID, d.ID) + ")", true
}

// Only backend receipts for the current verifier can bind old implementation
// checks to an unchanged source. Agent reports cannot create this context.
func (s *Server) verificationReviewContext(ctx context.Context, d *task.TaskDetailResponse) map[string]any {
	original, proof := s.verifiedSupplementalSource(ctx, d)
	if original == nil {
		return nil
	}
	return map[string]any{"source_attempt_id": proof.SourceAttemptID, "source_commit": proof.SourceCommit, "source_project_checks": task.AttemptVerificationEvidence(original).Current, "repository_unchanged": true, "finalized_outputs_from_attempt_id": proof.FinalizeAttemptID, "artifact_manifest_hash": proof.ArtifactManifestHash}
}

// Resolve implementation identity only through a successful supplemental
// verifier's native source/unchanged-state receipts. This is not acceptance or
// permission to replay implementation; callers retain the current review grant.
func (s *Server) verifiedSupplementalSource(ctx context.Context, d *task.TaskDetailResponse) (*task.TaskDetailResponse, *task.VerificationIntent) {
	if s == nil || s.taskSvc == nil || s.taskSvc.Store() == nil || d == nil || d.LatestAttempt == nil {
		return nil, nil
	}
	var candidates []*task.TaskAttempt
	if d.LatestAttempt.Status == task.AttemptStatusSucceeded {
		candidates = append(candidates, d.LatestAttempt)
	} else if intent, err := task.NativeReleaseIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err == nil && intent != nil && intent.SourceReviewAttemptID != "" {
		if verifier, err := s.taskSvc.Store().GetAttempt(ctx, intent.SourceReviewAttemptID); err == nil && verifier != nil && verifier.TaskID == d.ID {
			candidates = append(candidates, verifier)
		}
	}
	for i := len(d.Attempts) - 1; i >= 0; i-- {
		att := d.Attempts[i]
		if att == nil || att.ID == d.LatestAttempt.ID {
			continue
		}
		found := false
		for _, c := range candidates {
			if c.ID == att.ID {
				found = true
				break
			}
		}
		if !found && att.Status == task.AttemptStatusSucceeded {
			candidates = append(candidates, att)
		}
	}

	for _, a := range candidates {
		if a == nil || a.CancelRequested || a.CanceledAt != nil || a.ExitCode == nil || *a.ExitCode != 0 || a.FinishedAt == nil || a.ErrorMessage != "" {
			continue
		}
		proof, err := task.ValidateVerificationSource(ctx, s.taskSvc.Store(), &d.Task, a.ID)
		if err != nil || proof == nil {
			continue
		}
		_, unchanged, err := s.inboxReviewRepositoryScope(ctx, d)
		if err != nil || !unchanged {
			return nil, nil
		}
		receipt := false
		for _, act := range d.Activities {
			if act != nil && act.TaskID == d.ID && act.AttemptID != nil && *act.AttemptID == a.ID && act.Author == a.RunnerID && act.ActivityType == "verification_source_verified" && act.Message == proof.SourceCommit {
				receipt = true
				break
			}
		}
		if !receipt {
			continue
		}
		source, err := s.taskSvc.Store().GetAttempt(ctx, proof.SourceAttemptID)
		if err != nil || source == nil {
			continue
		}
		original := *d
		original.LatestAttempt = source
		return &original, proof
	}
	return nil, nil
}

// A failed production inspection does not erase the tested unpublished source
// explicitly bound into its native intent. Reuse that exact source for one
// isolated verifier; never replay the inspection or turn it into implementation.
func (s *Server) testedSourceAfterFailedInspection(ctx context.Context, d *task.TaskDetailResponse, live *task.LiveInspectionIntent) *task.TaskDetailResponse {
	if d == nil || d.LatestAttempt == nil || live == nil || live.Purpose != task.CurrentOutcomeInspection || live.SourceCommit == "" || live.SourceCommit != d.CommitSHA || live.TargetCommit == live.SourceCommit || live.PreviousAttemptID != "" || live.SourceVerifierAttemptID != "" {
		return nil
	}
	a := d.LatestAttempt
	if a.Status != task.AttemptStatusFailed || a.ExitCode == nil || *a.ExitCode != 0 || a.FinishedAt == nil || a.CancelRequested || a.CanceledAt != nil || a.ErrorMessage != "Live result inspection project checks did not pass" {
		return nil
	}
	if err := task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, live); err != nil {
		return nil
	}
	source, err := s.taskSvc.Store().GetAttempt(ctx, live.SourceAttemptID)
	if err != nil || source == nil || source.TaskID != d.ID || !task.IsPublicationReconciliationOutcome(&d.Task, source, d.Activities) {
		return nil
	}
	original := *d
	original.LatestAttempt, original.ResultKind = source, "implementation"
	return &original
}

func (s *Server) testedSourceAfterFailedVerification(ctx context.Context, d *task.TaskDetailResponse, prior *task.VerificationIntent) *task.TaskDetailResponse {
	if d == nil || d.LatestAttempt == nil || prior == nil || prior.SourceAttemptID == "" || !releaseObjectID.MatchString(prior.SourceCommit) {
		return nil
	}
	a := d.LatestAttempt
	if (a.Status != task.AttemptStatusFailed && a.Status != task.AttemptStatusCanceled) || a.FinishedAt == nil {
		return nil
	}
	source, err := s.taskSvc.Store().GetAttempt(ctx, prior.SourceAttemptID)
	if err != nil || source == nil || source.TaskID != d.ID || source.Status != task.AttemptStatusSucceeded {
		return nil
	}
	original := *d
	original.LatestAttempt, original.ResultKind = source, "implementation"
	return &original
}
