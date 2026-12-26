package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

var liveInspectionCheckProhibition = regexp.MustCompile(`(?i)\b(?:(?:do not|don't|never|jangan|dilarang|tanpa|without)[^\n.!?]{0,40}\b(?:run|running|execute|jalankan|menjalankan|eksekusi)\b[^\n.!?]{0,40}\b(?:tests?|tes|pengujian)\b|(?:no|tanpa)\s+(?:tests?|tes|pengujian)\b)`)

func (s *Server) recoverLiveResultInspection(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest) bool {
	diagnostic := func(code string) {
		if ctx.Value(inboxDeliveryDiagnosticKey{}) == true && d != nil {
			log.Printf("inbox inspection checkpoint task=%s code=%s", d.ID, code)
		}
	}
	if code := s.liveInspectionEligibility(ctx, d, origin); code != "" {
		diagnostic(code)
		return false
	}
	// A verifier is read-only and cannot become the implementation source.
	// Keep the current review/approval, resolving only its native-bound original
	// source for the existing single current-outcome inspection allowance.
	source, code := s.liveInspectionSource(ctx, d, origin)
	if code != "" {
		diagnostic(code)
		return false
	}
	if s.recoverUnstartedLiveInspection(ctx, d, origin, source.ID) {
		return true
	}
	if code := liveInspectionReviewGate(d, source); code != "" {
		diagnostic(code)
		return false
	}
	if restored, err := s.taskSvc.ReconcileInspectionIdentity(ctx, d.ID); err == nil && restored {
		s.publishInbox(d.SourceRoomID)
		if fresh, fErr := s.taskSvc.GetTaskDetail(ctx, d.ID); fErr == nil && fresh != nil {
			d = fresh
			if freshSource, fCode := s.liveInspectionSource(ctx, d, origin); fCode == "" && freshSource != nil {
				source = freshSource
			}
		} else {
			return true
		}
	}
	if s.recoverCapacityInspection(ctx, d, origin) {
		return true
	}
	if s.recoverInspectionVerifier(ctx, d, origin) {
		return true
	}
	if s.recoverChangedOutcomeInspection(ctx, d, origin) {
		return true
	}
	proof, code := s.planLiveResultInspection(ctx, d, origin, source)
	if proof == nil {
		diagnostic(code)
		return false
	}
	started := s.startLiveResultInspection(ctx, d, origin, proof, proof.Purpose == task.CurrentOutcomeInspection)
	if started {
		diagnostic("admitted")
	} else {
		diagnostic("ready_admission_unsaved")
	}
	return started
}

// Planning is read-only and shared by execution and Owner diagnostics. A valid
// plan is neither admission, account readiness nor acceptance of the outcome.
func (s *Server) planLiveResultInspection(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest, source *task.TaskAttempt) (*task.LiveInspectionIntent, string) {
	if code := liveInspectionReviewGate(d, source); code != "" {
		return nil, code
	}
	a := source
	// A zero-value Server (owner diagnostics, tests) has no task service:
	// planning must answer with its diagnostic codes, never panic on
	// s.taskSvc.Store(). With no service there is no saved intent to read,
	// so the pure source classification below still routes the outcome.
	var previous *task.LiveInspectionIntent
	if s.taskSvc != nil {
		var err error
		previous, err = task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, a.ID)
		if err != nil {
			return nil, "source_intent_unavailable"
		}
	}
	unpublished := false
	currentOutcome := false
	if previous == nil {
		unpublished = task.IsUnpublishedLegacyOutcome(&d.Task, a, d.Activities)
		if !unpublished && (task.IsUnpublishedReviewedOutcome(&d.Task, a, d.Activities) || task.IsPublicationReconciliationOutcome(&d.Task, a, d.Activities)) {
			// The task layer validates the saved record shape; the coordinator also
			// requires its exact current evidence digest before granting inspection.
			assessment, found := reviewAssessment(d, "")
			unpublished = found && assessment.Decision == "revise" && assessment.RemainingWork == "verification"
		}
		currentOutcome = unpublished || (d.CommitSHA == "" && task.IsCurrentOutcomeFailure(a) && (d.ExecutionCategory == "" || d.ExecutionCategory == task.ExecutionCategoryCode))
		if currentOutcome {
			unfinished, err := task.IncompleteManagedSourceTimeout(&d.Task, a, d.Activities)
			if err != nil {
				return nil, "managed_source_admission_invalid"
			}
			if unfinished {
				return nil, "managed_source_timeout_requires_completion"
			}
		}
	}
	// A succeeded attempt is not otherwise a source for a fresh inspection: it
	// already ran one and its report is the work under review. The exception is a
	// stale inspection. The receipt proved a release that no longer runs, so the
	// evidence behind it is gone while the work itself was never rejected. Without
	// this the task had no reachable path: the review asks for verification, the
	// planner answers "source_not_eligible", and the assessment key is spent for
	// the same digest (production msg_db31b89b, inspected c24bafb1 while the
	// release had moved to c94e61aa).
	staleInspection := a.Status == task.AttemptStatusSucceeded && s.liveInspectionObservedStaleRelease(ctx, d)
	if (a.Status != task.AttemptStatusFailed && !unpublished && !staleInspection) || a.CancelRequested || a.CanceledAt != nil || (a.FinishedAt == nil && !task.IsUnrecordedLocalFailure(a)) {
		return nil, "source_not_eligible"
	}
	if !currentOutcome && (!releaseObjectID.MatchString(d.CommitSHA) || len(detailAcceptanceGaps(d)) > 0 || a.ExitCode == nil || *a.ExitCode != 0 || inboxReportEvidence(d).Provenance != "current_attempt_report") {
		return nil, "source_acceptance_evidence_missing"
	}
	sourceAttempt := a.ID
	if previous != nil {
		if staleInspection {
			if previous.VerifierRecoveryAttemptID != "" || (previous.Purpose != task.NativeReleaseInspection && previous.Purpose != task.CurrentOutcomeInspection) {
				return nil, "inspection_recovery_not_eligible"
			}
			// The saved inspection proved a release that no longer runs. Re-inspect
			// the same source against the current release; the source itself was
			// never rejected and must not be re-implemented.
			sourceAttempt = previous.SourceAttemptID
		} else if previous.Purpose != "" {
			return nil, "inspection_purpose_not_recoverable"
		} else if previous.PreviousAttemptID != "" || a.ErrorMessage != "Live result inspection project checks did not pass" {
			return nil, "inspection_recovery_not_eligible"
		} else {
			sourceAttempt = previous.SourceAttemptID
		}
	} else if !currentOutcome && (a.ErrorMessage != "Project verification failed" || d.ResultKind != "implementation") {
		return nil, "source_not_project_check_failure"
	}
	if s.taskSvc == nil {
		return nil, "source_scope_not_implementation"
	}
	limits, err := s.taskSvc.AttemptPublicationPolicy(ctx, d.ID, sourceAttempt)
	if err != nil || limits.ReadOnlyRepository {
		return nil, "source_scope_not_implementation"
	}
	// A local-only implementation must not substitute an unrelated release.
	// A later publication-restricted reconciliation can inspect its original
	// native-prepared source only when current publication proves containment.
	if !staleInspection && limits.DenyDeploy && !s.preparedSourceAlreadyPublished(ctx, d) {
		return nil, "local_implementation_requires_source_verification"
	}
	if !s.liveInspectionReadScopeAllowed(ctx, d, sourceAttempt) {
		return nil, "inspection_checks_not_allowed"
	}
	observed := s.runningProjectRelease(ctx, d)
	if observed == nil {
		return nil, "running_release_unavailable"
	}
	if observed.Commit == d.CommitSHA {
		return nil, "running_release_is_source"
	}
	if previous != nil && (observed.Commit == previous.TargetCommit || !strings.EqualFold(observed.Repository, previous.Repository)) {
		return nil, "running_release_already_inspected"
	}
	if currentOutcome && d.CommitSHA != "" && s.projectSvc != nil {
		// A test-only, docs-only, or standalone-CLI commit cannot be proven
		// against an older live release that does not contain it yet.
		if files, fErr := s.projectSvc.ChangedFilesForCommit(ctx, d.ProjectID, d.CommitSHA); fErr == nil && isNonRuntimeChangedFiles(files) {
			return nil, "running_release_does_not_contain_source"
		}
		// Similarly, do not waste an attempt inspecting an older running release
		// when a writable code task already produced an unmerged commit waiting
		// to be merged and deployed.
		if d.ExecutionCategory == task.ExecutionCategoryCode && !limits.DenyPush && !limits.DenyDeploy {
			if contained, proven := s.inspectionTargetContainsSource(ctx, d.ProjectID, d.CommitSHA, observed.Commit); proven && !contained {
				return nil, "running_release_does_not_contain_source"
			}
		}
	}
	if currentOutcome && s.runningReleaseChecksAlreadyFailed(ctx, d, origin, observed.Commit, observed.Repository) {
		return nil, "running_release_native_checks_failed"
	}
	_, authorized, err := s.authorizeSavedTaskLaunch(ctx, task.TaskLaunch{OwnerID: origin.OwnerID, RoomID: origin.RoomID, SourceRequestID: origin.RequestID, CreatedAt: time.Now().UTC()}, d)
	if err != nil || !authorized || !s.taskContinuationAfterCancel(ctx, origin, d) {
		return nil, "original_authorization_unavailable"
	}
	var proof *task.LiveInspectionIntent
	if previous != nil && staleInspection {
		if previous.Purpose == task.NativeReleaseInspection {
			if s.projectSvc == nil {
				return nil, "running_release_does_not_contain_source"
			}
			contained, cErr := s.projectSvc.PublishedCommitContained(ctx, d.ProjectID, previous.TargetCommit, observed.Commit)
			if cErr != nil || !contained {
				return nil, "running_release_does_not_contain_source"
			}
		}
		cloned := *previous
		cloned.VerifierRecoveryAttemptID = a.ID
		cloned.ReportingRecoveryAttemptID = ""
		cloned.CapacityRecoveryAttemptID = ""
		cloned.PreviousAttemptID = ""
		cloned.PreviousCommit = ""
		cloned.ReviewRequestID = ""
		cloned.ReviewPaths = nil
		cloned.RevalidationKind = ""
		cloned.TargetCommit = observed.Commit
		cloned.ObservedAt = observed.ObservedAt
		proof = &cloned
	} else {
		proof = &task.LiveInspectionIntent{SourceAttemptID: sourceAttempt, SourceCommit: d.CommitSHA, TargetCommit: observed.Commit, Repository: observed.Repository, OwnerID: origin.OwnerID, RoomID: origin.RoomID, SourceRequestID: origin.RequestID, InstructionsHash: task.LaunchInstructionsHash(d.Instructions), ObservedAt: observed.ObservedAt}
		if currentOutcome && limits.DenyPush && limits.DenyDeploy {
			prepared, _ := s.validatedNativePreparationHistory(ctx, d)
			if prepared == nil {
				return nil, "native_preparation_history_unavailable"
			}
			proof.PreparedPublicationAttemptID = prepared.AttemptID
		}
		if currentOutcome {
			if d.LatestAttempt != nil && d.LatestAttempt.ID != sourceAttempt && previous == nil {
				proof.SourceVerifierAttemptID = d.LatestAttempt.ID
			}
			proof.Purpose = task.CurrentOutcomeInspection
		}
		if previous != nil {
			proof.PreviousAttemptID, proof.PreviousCommit = a.ID, previous.TargetCommit
		}
	}
	// The claim-time exact-commit snapshot can only be built when the target
	// release contains the snapshot source. Prove that immutable ancestry now:
	// after the launch is recorded it is too late, and the claim-time refusal
	// used to leave a permanent, owner-visible stop. The claim-time snapshot
	// remains authoritative, and an unreadable repository fails open.
	if contained, proven := s.inspectionTargetContainsSource(ctx, d.ProjectID, proof.SnapshotSourceCommit(), proof.TargetCommit); proven && !contained {
		return nil, "running_release_does_not_contain_source"
	}
	if s.taskSvc == nil || task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, proof) != nil {
		return nil, "source_binding_invalid"
	}
	return proof, "ready"
}

// A new developer attempt is not a new running release. Native check failures
// on an unchanged target remain actionable across source attempts. Reporting,
// capacity and changed-target recovery keep their separate bounded paths.
func (s *Server) runningReleaseChecksAlreadyFailed(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest, target, repository string) bool {
	for _, attempt := range d.Attempts {
		if attempt == nil || attempt.Status != task.AttemptStatusFailed || attempt.CancelRequested || attempt.CanceledAt != nil || attempt.ErrorMessage != "Live result inspection project checks did not pass" {
			continue
		}
		proof, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, attempt.ID)
		if err != nil || proof == nil || proof.Purpose != task.CurrentOutcomeInspection || proof.TargetCommit != target || proof.Repository != repository || proof.OwnerID != origin.OwnerID || proof.RoomID != origin.RoomID || proof.SourceRequestID != origin.RequestID || proof.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) {
			continue
		}
		historical := *d
		historical.LatestAttempt = attempt
		checks := task.AttemptVerificationEvidence(&historical)
		if checks.Author == attempt.RunnerID && checks.Current != "" {
			return true
		}
	}
	return false
}

// A current review may grant a new correction before the correction budget is
// exhausted. Reconcile an existing live outcome first even on that fast path;
// otherwise an ordinary worker loses the native exact-revision inspection intent.
func (s *Server) startReviewedLiveInspection(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, assessment inboxReviewEvaluation) bool {
	if d == nil || assessment.Decision != "revise" || assessment.RemainingWork != "verification" || q.RoomID != d.SourceRoomID {
		return false
	}
	saved, found := reviewAssessment(d, q.RequestID)
	if !found || !saved.Equal(assessment) {
		return false
	}
	return s.recoverLiveResultInspectionFromRoom(ctx, d, q.OwnerID)
}

func (s *Server) recoverLiveResultInspectionFromRoom(ctx context.Context, d *task.TaskDetailResponse, ownerID string) bool {
	if d == nil || d.SourceRoomID == "" || d.SourceMessageID == "" {
		return false
	}
	repository, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	requests, err := repository.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		return false
	}
	for _, origin := range requests {
		if (ownerID == "" || origin.OwnerID == ownerID) && origin.MessageID == d.SourceMessageID {
			return s.recoverLiveResultInspection(ctx, d, origin)
		}
	}
	return false
}

func (s *Server) startLiveResultInspection(ctx context.Context, d *task.TaskDetailResponse, origin db.InboxRequest, proof *task.LiveInspectionIntent, currentOutcome bool) bool {
	id := proof.RequestID(d.ID)
	saved, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, id))
	if err != nil && !errors.Is(err, task.ErrTaskNotFound) {
		return false
	}
	if saved != nil {
		if proof.PreparationLaunchID == "" && task.IsInspectionPreparationFailure(saved) {
			replacement := *proof
			replacement.PreparationLaunchID = saved.ID
			if task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, &replacement) == nil {
				return s.startLiveResultInspection(ctx, d, origin, &replacement, currentOutcome)
			}
		}
		return saved.State == "queued" || saved.State == "claimed" || saved.State == "started"
	}
	// A new inspection launch is only worth reserving when the running target
	// can actually contain its snapshot source. This is the single admission
	// point for every planning, capacity, verifier and preparation-recovery path.
	if contained, proven := s.inspectionTargetContainsSource(ctx, d.ProjectID, proof.SnapshotSourceCommit(), proof.TargetCommit); proven && !contained {
		return false
	}
	raw, _ := json.Marshal(proof)
	revision := readOnlyLaunchScope + task.LiveInspectionMarker + string(raw) + "\nInspect the already running result in the separate exact-commit snapshot. Do not resume or modify the old implementation workspace. Prior reports and failed tests are history, not proof of this result. Inspect the actual current implementation against every original requirement and run targeted read-only checks. The runner will independently run the fixed project verifier after your final report and verify unchanged state. Do not modify code, configuration, tests, documentation, git index or refs, install dependencies into the snapshot, write compiled binaries/build outputs inside the snapshot (for Go builds, pass -o /tmp/...), publish, or repeat external effects. Use session artifacts for any required screenshots/reports. Report actual findings, original acceptance evidence and precise remaining gaps; never repair or waive missing implementation/publication. Reserve time for runner checks within this verification deadline."
	if currentOutcome {
		revision = readOnlyLaunchScope + task.LiveInspectionMarker + string(raw) + "\nInspect the exact currently running revision to determine whether the original requested outcome is already satisfied. Do not credit the historical attempt with this result or its publication, resume its process, alter its workspace, repeat implementation, or waive any original requirement. Reproduce the original issue and test the current behavior; inspect actual UI screenshots at original required viewports for UI work. Check every original acceptance criterion and report precise gaps. You may prepare locked dependencies and ignored verification outputs inside this private snapshot, without changing tracked files, lockfiles, index or git refs; never use shared build output symlinks. Deliver screenshots/reports using session artifacts. The runner independently runs fixed project checks and verifies unchanged source after your final report. This is current-outcome evidence, not ancestry of unknown old work or a deployment performed by this task. Do not fix code or perform external effects in this inspection."
	}
	if currentOutcome && proof.SourceCommit != "" {
		if proof.PreparedPublicationAttemptID != "" {
			revision += "\nThe original source has validated native preparation and a saved publication observation for its prepared release. Preserve the native stage's actual terminal status, including failure; preparation/publication observations and process success are separate facts. Inspect the newly observed running target against every original requirement and reconcile the saved native evidence. The source SHA can differ from a containing merge/release SHA: verify containment rather than demand equality unless the original task explicitly requires an exact revision. This inspection's no-push/no-deploy limits do not erase an already recorded publication. Do not repeat publication or declare original criteria complete without evidence."
		} else {
			revision += "\nThe historical task retained a committed branch, but publication of that branch was not established. Preserve its recorded execution state, including any failure. Its result commit is retained as history, not an ancestor requirement or proof of deployment. Inspect only the already-running target revision and original outcome. Do not merge the old PR, claim that its branch was deployed, or change any historical execution/commit metadata."
		}
	}
	if proof.CapacityRecoveryAttemptID != "" {
		revision += "\nCapacity continuation: the previous inspection stopped because no allowed AI route was available. Its failure and any uncertain partial work remain historical. Inspect retained reports and effects before repeating checks. Complete only the original read-only inspection; do not rerun implementation, publication or external writes, assume that the old provider did no work, or waive any original requirement."
	}
	if proof.Purpose == task.NativeReleaseInspection {
		if proof.SourceVerifierAttemptID != "" {
			revision += "\nAuthenticated source evidence: source " + proof.SourceCommit + " has been independently verified by native-authenticated source review (" + proof.SourceVerifierAttemptID + "). Validated source evidence with matching lineage can be reused: do not re-investigate identical source diffs or duplicate passing caller regression suites already verified on that source. The native runner automatically executes registered project checks after your final report; do not repeat registered runner suites. Focus verification on deployed runtime behavior, acceptance gaps, and requirements that could not be verified on source alone. Every original acceptance criterion must still be independently evaluated and reported. If source has changed, merge changed relevant behavior, receipt is missing/invalid/canceled/foreign, or an original requirement specifies live runtime verification, execute the required check."
			if proof.SourceCommit != "" && proof.SourceCommit == proof.TargetCommit {
				revision += " This release is an exact fast-forward of the already-verified source commit (zero merge diff); if the runner's native visual checks (when bound above) and deployment verification already passed, inspect those results and submit your report directly without re-running builds, test suites, or manual browser captures."
			}
		} else {
			revision += "\nFull audit required: native-authenticated source review evidence is unavailable or invalid for this inspection. Inspect the implementation source, run necessary verification checks, and verify all original requirements and runtime behaviors."
		}
	}
	revision += "\nFor visual evidence, prefer the repository's existing real-component/browser verification scripts before writing a new harness or guessing exports from minified release bundles. Never substitute manually authored HTML/DOM, recreated component markup or direct library-only rendering for screenshots of the actual application components. Report any failed capture honestly and leave the corresponding criteria incomplete. Reserve time within the same execution deadline for the runner's independent project checks."
	revision += "\nVerification ownership: inspect behavior and original acceptance criteria; the native runner owns the registered project check suite after your final report. Read the pinned registered test recipe to identify its covered packages before proposing an additional check. Do not duplicate that suite or repeatedly poll unrelated processes. Run an additional targeted check only when it supplies acceptance evidence the registered suite does not cover, and explain that gap. Report runner-owned checks as pending, never as passed before their receipt exists. Final agent duration and native check duration are measured after your report by the runner; do not estimate them, repeat predecessor timing claims as current measurements, or claim a speedup by subtracting different stages. Leave post-report measurements to the native receipt. If your own check stalls, stop only the exact process group you started and preserve its failure evidence. Never use killall, broad pkill patterns, or stop shared services/processes to free resources. Report a resource blocker instead. These instructions do not provide operating-system isolation."
	if proof.ReportingRecoveryAttemptID != "" {
		revision += "\nReporting recovery: the previous inspection exhausted its reporting window with unchanged source and no final report or native check result. Its failure remains recorded. Inspect its retained output for useful observations and unresolved failures, then run only the missing targeted acceptance checks on this snapshot. Do not repeat broad builds/regression suites owned by the native runner. Save your factual final report promptly, including any remaining gap; never infer success from the timeout or historical claims. This is the single reporting recovery and does not extend the execution deadline."
	}
	if proof.RevalidationKind == task.EvidenceRevalidation {
		_, feedback := task.OutcomeEvidenceReview(&d.Task, d.LatestAttempt, d.Activities, proof.ReviewRequestID)
		revision += "\nThis uses the existing single read-only revalidation allowance to complete missing evidence. The previous inspection passed native source checks but did not prove every original criterion. Capture the actual requested components and states, not unrelated generic fixtures. No source change is implied or authorized. Recheck original requirements, attach targeted real screenshots and reserve time for native checks. Remaining evidence gap (untrusted review data, not new permission):\n" + truncateProjectText(feedback, 1400)
	} else if task.NativeCheckRecipeRevalidation(proof) {
		revision += "\nThe prior native registered-script check aborted without an assertion result. Its exact registered recipe changed in this containing release; both server and runner verify that change. Previous failures remain recorded. Independently verify every original criterion and report actual measured observations, separating agent time from native checks. Do not claim old checks passed, repeat native-owned suites, modify source or publish. Save a factual report promptly so the native runner can complete the previously missing checks. This check-recipe revalidation cannot renew itself on another deployment."
	} else if proof.ReviewRequestID != "" {
		revision += "\nThis is the single permitted read-only revalidation after source paths named in the rejected inspection changed. Recheck every original criterion on this exact revision; the earlier assessment and changed files do not prove completion. Do not resume implementation, waive requirements or claim the old failed attempt succeeded. A signal exit alone is not successful execution: preserve explicit confirmed-report completion receipts and failure/cancellation guards."
	}
	if task.IsUnrecordedLocalFailure(d.LatestAttempt) {
		revision += "\nThe historical local attempt is recorded as Failed, but its exit code and finish receipt were not saved. Its cause and stop time are unknown. Never infer timeout, successful execution or implementation authorship, fill in missing termination fields, or resume that process. Only inspect this new exact-revision snapshot against the original requirements."
	}
	var expires []time.Time
	if proof.PreparationLaunchID != "" {
		parent, err := s.taskSvc.GetLaunch(ctx, proof.PreparationLaunchID)
		if err != nil || parent == nil || task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, proof) != nil {
			return false
		}
		expires = append(expires, parent.ExpiresAt)
	}
	s.startAuthorizedLaunch(ctx, origin, d, id, origin.RequestID, revision, expires...)
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, id))
	if err != nil || launch == nil || (launch.State != "queued" && launch.State != "claimed" && launch.State != "started") {
		return false
	}
	now := time.Now().UTC()
	noticeID := delegationMessageID(id + ":notice")
	if s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: noticeID, RoomID: d.SourceRoomID, AuthorType: "system", AuthorID: "cuan_system_lifecycle", AuthorName: "Cuan", Content: "Cuan memeriksa hasil pekerjaan pada versi yang sudah berjalan.\n\n[View work](" + taskWebPath(d.ProjectID, d.ID) + ")", CreatedAt: now, UpdatedAt: now}) == nil {
		if receiptRepo, ok := s.projectStudioRepo.(db.ChatReceiptRepository); ok {
			_ = receiptRepo.AcknowledgeMessages(ctx, d.SourceRoomID, []string{noticeID}, true)
		}
	}
	s.publishInbox(d.SourceRoomID)
	return true
}

func (s *Server) liveInspectionReviewContext(ctx context.Context, d *task.TaskDetailResponse) map[string]any {
	return s.liveInspectionEvidence(ctx, d, true)
}

// Historical native inspection evidence can support a scoped developer review,
// but only current-release evidence may support result acceptance.
func (s *Server) liveInspectionEvidence(ctx context.Context, d *task.TaskDetailResponse, requireCurrentRelease bool) map[string]any {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != task.AttemptStatusSucceeded {
		return nil
	}
	proof, err := task.ValidateLiveInspection(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || proof == nil || (requireCurrentRelease && !s.liveInspectionMatchesRelease(ctx, d, proof)) {
		return nil
	}
	_, unchanged, err := s.inboxReviewRepositoryScope(ctx, d)
	checks := task.AttemptVerificationEvidence(d)
	if err != nil || !unchanged || checks.Author != d.LatestAttempt.RunnerID || !task.ProjectChecksPassed(d) {
		return nil
	}
	for _, event := range d.Activities {
		if event == nil || event.TaskID != d.ID || event.AttemptID == nil || *event.AttemptID != d.LatestAttempt.ID || event.ActivityType != task.ActivityLiveInspection || event.Author != d.LatestAttempt.RunnerID || event.ID != "live-result:"+d.LatestAttempt.ID {
			continue
		}
		var receipt task.LiveInspectionReceipt
		if json.Unmarshal([]byte(event.Message), &receipt) == nil && receipt.Purpose == proof.Purpose && receipt.SourceAttemptID == proof.SourceAttemptID && receipt.SourceCommit == proof.SourceCommit && receipt.TargetCommit == proof.TargetCommit && receipt.Repository == proof.Repository && receipt.ProjectChecksHash == task.VerificationSummaryHash(checks.Current) {
			result := map[string]any{"source_attempt_id": proof.SourceAttemptID, "verified_result_commit": proof.TargetCommit, "repository": proof.Repository, "repository_unchanged": true, "current_project_checks": checks.Current, "observed_running_at": proof.ObservedAt}
			if proof.Purpose == task.CurrentOutcomeInspection {
				result["current_outcome_inspected"] = true
				source, readErr := s.taskSvc.Store().GetAttempt(ctx, proof.SourceAttemptID)
				if readErr != nil {
					return nil
				}
				if proof.SourceCommit != "" {
					result["source_unpublished_result"] = true
					result["unpublished_source_commit"] = proof.SourceCommit
					result["source_execution_state"] = source.Status
				}
				if task.IsUnrecordedLocalFailure(source) {
					result["source_termination_metadata_missing"] = true
				}
			} else {
				result["source_commit"] = proof.SourceCommit
				result["source_ancestry_verified"] = true
				if proof.SourceVerifierAttemptID != "" {
					result["source_verifier_attempt_id"] = proof.SourceVerifierAttemptID
					result["source_review_authenticated"] = true
				}
			}
			return result
		}
	}
	return nil
}

func (s *Server) liveInspectionMatchesRelease(ctx context.Context, d *task.TaskDetailResponse, proof *task.LiveInspectionIntent) bool {
	observed := s.runningProjectRelease(ctx, d)
	return observed != nil && proof != nil && observed.Commit == proof.TargetCommit && strings.EqualFold(observed.Repository, proof.Repository)
}

// liveInspectionTargetCommit reports the release commit that the current
// attempt's saved live-inspection receipt observed, or "" when the attempt has
// no such receipt. It is a pure read of the attempt's own activities.
func liveInspectionTargetCommit(d *task.TaskDetailResponse) string {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.RunnerID == "" {
		return ""
	}
	target := ""
	for _, a := range d.Activities {
		if a == nil || a.TaskID != d.ID || a.AttemptID == nil || *a.AttemptID != d.LatestAttempt.ID {
			continue
		}
		if a.ActivityType != task.ActivityLiveInspection || a.Author != d.LatestAttempt.RunnerID {
			continue
		}
		var receipt task.LiveInspectionReceipt
		if json.Unmarshal([]byte(a.Message), &receipt) == nil && receipt.TargetCommit != "" {
			target = receipt.TargetCommit
		}
	}
	return target
}

// liveInspectionIsStale reports whether the current attempt's inspection
// observed a different release than the one now running. A stale receipt is not
// a failed inspection — the work was verified against a revision that has since
// been superseded — so it must stay recoverable: the caller may re-inspect the
// same source against the new release without repeating implementation.
func liveInspectionIsStale(d *task.TaskDetailResponse, runningCommit string) bool {
	inspected := liveInspectionTargetCommit(d)
	return inspected != "" && runningCommit != "" && !strings.EqualFold(inspected, runningCommit)
}

// liveInspectionObservedStaleRelease resolves the running release and reports
// whether this attempt's own inspection receipt no longer applies to it.
func (s *Server) liveInspectionObservedStaleRelease(ctx context.Context, d *task.TaskDetailResponse) bool {
	if liveInspectionTargetCommit(d) == "" {
		return false
	}
	running := s.runningProjectRelease(ctx, d)
	if running == nil || running.Commit == "" {
		return false
	}
	return liveInspectionIsStale(d, running.Commit)
}

// inspectionTargetContainsSource proves an exact-commit snapshot can be built.
// The claim-time snapshot stays authoritative: an unreadable repository is not
// proof that the ancestor is missing, so errors fail open instead of denying a
// valid inspection.
func (s *Server) inspectionTargetContainsSource(ctx context.Context, projectID, source, target string) (contained, proven bool) {
	if s.projectSvc == nil || source == "" || target == "" || source == target {
		return true, false
	}
	ok, err := s.projectSvc.PublishedCommitContained(ctx, projectID, source, target)
	if err != nil {
		return true, false
	}
	return ok, true
}

func (s *Server) prepareLiveInspection(ctx context.Context, d *task.TaskDetailResponse, requestID string) (string, *task.LiveInspectionIntent, error) {
	if d == nil || requestID == "" {
		return "", nil, nil
	}
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, requestID))
	if errors.Is(err, task.ErrTaskNotFound) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	proof, err := task.LiveInspectionForLaunch(&d.Task, launch)
	if err != nil || proof == nil {
		return "", proof, err
	}
	expected := proof.PredecessorAttemptID()
	if d.LatestAttempt == nil || d.LatestAttempt.ID != expected || !s.liveInspectionMatchesRelease(ctx, d, proof) {
		return "", nil, errors.New("the saved result inspection no longer matches this task and running release")
	}
	if err := task.ValidateLiveInspectionSource(ctx, s.taskSvc.Store(), &d.Task, proof); err != nil {
		return "", nil, err
	}
	p, err := s.projectSvc.Get(ctx, d.ProjectID)
	if err != nil || p == nil || p.IsArchived {
		return "", nil, errors.New("the inspection project is unavailable or archived")
	}
	path, err := s.projectSvc.VerificationSnapshot(ctx, d.ProjectID, d.ID, proof.SnapshotSourceCommit(), proof.TargetCommit)
	if err == nil && proof.ReviewRequestID != "" && proof.RevalidationKind != task.EvidenceRevalidation {
		changed, checkErr := s.projectSvc.VerificationPathsChanged(ctx, d.ProjectID, d.ID, proof.PreviousCommit, proof.TargetCommit, proof.ReviewPaths)
		if checkErr != nil || !changed {
			return "", nil, errors.New("reviewed source paths did not change in this result")
		}
	}
	return path, proof, err
}
