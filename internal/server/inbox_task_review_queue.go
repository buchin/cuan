package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

// inboxSingleFlight claims an in-process key and reports whether the caller owns
// it. It exists so concurrent triggers that would otherwise render the same work
// twice (a review for one attempt, a delivery scan, a reconcile pass) collapse to
// a single run. Callers MUST release with inboxSingleFlightRelease.
func (s *Server) inboxSingleFlight(key string) bool {
	if key == "" {
		return true
	}
	_, busy := s.inboxWorkers.LoadOrStore(key, true)
	return !busy
}

// inboxSingleFlightRelease frees a key claimed by inboxSingleFlight.
func (s *Server) inboxSingleFlightRelease(key string) {
	if key != "" {
		s.inboxWorkers.Delete(key)
	}
}

func (s *Server) queueInboxTaskReview(ctx context.Context, detail *task.TaskDetailResponse) bool {
	return s.queueInboxTaskReviewWithRelease(ctx, detail, "")
}

func advanceReviewKeyForRelease(key, baseKey string, detail *task.TaskDetailResponse, release string) (string, bool) {
	if release == "" || strings.Contains(key, ":release:"+release) {
		return "", false
	}
	return baseKey + ":release:" + release + ":" + inboxReviewEvidenceDigest(detail), true
}

// launchBlocksReview reports whether a pending launch means the runner is
// already driving this task, making a review redundant. A queued/claimed
// launch on a BLOCKED task is stranded, not driving: ClaimLaunch excludes
// blocked tasks from candidacy, so such a launch can never start while the
// task stays blocked. Letting it block review deadlocks recovery forever —
// the launch waits for the task to unblock, the review waits for the launch
// (observed in production: a routine audit task parked blocked across
// releases, its queued launch unclaimable, every sweep failing instantly).
// ClaimLaunch reconciles the stranded launch itself; here it simply must
// not veto the review.
func launchBlocksReview(detail *task.TaskDetailResponse) bool {
	if detail == nil || detail.Launch == nil || detail.Status == task.TaskStatusBlocked {
		return false
	}
	return detail.Launch.State == "queued" || detail.Launch.State == "claimed"
}

const preparedShipLogApprovalReviewMarker = "Review prepared Ship Log approval: v1"

func preparedShipLogReviewKey(attemptID, digest string) string {
	return "task-review:" + attemptID + ":prepared-approval-v2:" + digest
}

func preparedShipLogApproval(d *task.TaskDetailResponse, reported inboxReportedEvidence, hasImages bool) *inboxApprovalPlan {
	if d.SourceRoomID == "" || reported.Provenance != "current_attempt_report" || strings.TrimSpace(reported.Summary) == "" || !isDevNullShipLogTask(d.Title, reported.Summary) {
		return nil
	}
	previewTask := *d
	previewTask.Summary = reported.Summary
	return parseInboxApprovalPlan(formatDevNullProposalForInbox(&previewTask, hasImages))
}

// An older review could ask the worker to deliver the card that Cuan only
// delivers after acceptance. Reuse the saved draft in one corrected review.
func (s *Server) needsPreparedShipLogReview(ctx context.Context, d *task.TaskDetailResponse, requests []db.InboxRequest) bool {
	if d.Status != task.TaskStatusBlocked || d.ExecutionCategory != task.ExecutionCategoryOps || d.LatestAttempt.Status != task.AttemptStatusSucceeded ||
		!isDevNullShipLogTask(d.Title, d.Instructions) || preparedShipLogApproval(d, inboxReportEvidence(d), false) == nil {
		return false
	}
	for _, q := range requests {
		if q.State != "completed" || q.RoomID != d.SourceRoomID {
			continue
		}
		assessment, ok := reviewAssessment(d, q.RequestID)
		if !ok || assessment.Decision != "revise" {
			continue
		}
		message, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
		if err == nil && message != nil && message.AuthorType == "system" && message.AuthorID == "cuan_work_review" &&
			strings.Contains(message.Content, "/tasks/"+d.ID) && !strings.Contains(message.Content, preparedShipLogApprovalReviewMarker) {
			return true
		}
	}
	return false
}

func (s *Server) queueInboxTaskReviewWithRelease(ctx context.Context, detail *task.TaskDetailResponse, release string) bool {
	gate := "eligibility"
	defer func() {
		if ctx.Value(inboxDeliveryDiagnosticKey{}) == true && detail != nil {
			log.Printf("inbox review checkpoint task=%s gate=%s", detail.ID, gate)
		}
	}()
	// Accepted work is final until a fresh user instruction reopens it. A late
	// review or repaired provider must never reject an already accepted result.
	if detail == nil || detail.LatestAttempt == nil || detail.Status == task.TaskStatusDone || detail.Status == "cancelled" || detail.Status == "canceled" || detail.Status == task.TaskStatusQueued || detail.LatestAttempt.Status == task.AttemptStatusRunning || detail.LatestAttempt.Status == task.AttemptStatusQueued || launchBlocksReview(detail) {
		return false
	}

	// A historical One-Click Apply may have recorded its merge commit over
	// the exact source identity a completed verifier was bound to. Restore
	// that identity from the immutable verification intent before any gate
	// reads it, so the saved PASS evidence validates again instead of
	// contradicting itself forever.
	if s.taskSvc != nil {
		if restored, rErr := s.taskSvc.ReconcileVerificationIdentity(ctx, detail.ID); rErr == nil && restored {
			if fresh, fErr := s.taskSvc.GetTaskDetail(ctx, detail.ID); fErr == nil && fresh != nil {
				detail = fresh
			}
			if detail.SourceRoomID != "" {
				s.publishInbox(detail.SourceRoomID)
			}
		}
	}

	gate = "finalization_artifacts"
	if ok, err := s.linkFinalizationArtifacts(ctx, detail); err != nil || !ok {
		return false
	}
	gate = "origin_lookup"
	store, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	targetRoomID := detail.SourceRoomID
	if targetRoomID == "" {
		if launch, err := s.taskSvc.LatestLaunch(ctx, detail.ID); err == nil && launch != nil && launch.RoomID != "" {
			targetRoomID = launch.RoomID
		}
	}
	if targetRoomID == "" && detail.ProjectID != "" {
		if rooms, err := s.projectStudioRepo.ListAllRooms(ctx); err == nil {
			for _, r := range rooms {
				if r.ProjectID == detail.ProjectID {
					targetRoomID = r.ID
					break
				}
			}
		}
	}
	if targetRoomID == "" {
		if resolved := s.resolveConversationContext(ctx, db.AgentIDCuan, ""); resolved.RoomID != "" {
			targetRoomID = resolved.RoomID
		}
	}
	if targetRoomID == "" {
		return false
	}
	requests, err := store.ListInboxRequests(ctx, targetRoomID)
	if err != nil {
		return false
	}
	var origin *db.InboxRequest
	for i := range requests {
		if matchMessageID(requests[i].MessageID, detail.SourceMessageID) {
			origin = &requests[i]
			break
		}
	}
	if origin == nil && targetRoomID != detail.SourceRoomID && detail.SourceRoomID != "" {
		if srcReqs, err := store.ListInboxRequests(ctx, detail.SourceRoomID); err == nil {
			for i := range srcReqs {
				if matchMessageID(srcReqs[i].MessageID, detail.SourceMessageID) {
					origin = &srcReqs[i]
					break
				}
			}
		}
	}
	if origin == nil || origin.OwnerID == "" || origin.AgentID == "" {
		if synthetic, ok := s.ownerLaunchedOrigin(ctx, detail); ok && synthetic.RoomID == targetRoomID {
			// Owner-launched work has no originating Inbox request. Carry
			// the recorded launch identity as the origin so downstream
			// recovery gates that bind a typed intent to its source
			// request (verifier capacity recovery, native release) match
			// the exact authorization instead of a blank placeholder.
			if synthetic.AgentID == "" {
				synthetic.AgentID = detail.AssignedAgent
			}
			origin = &synthetic
		} else {
			ownerID := ""
			if o, err := s.taskArtifactOwner(ctx, detail); err == nil && o != "" {
				ownerID = o
			}
			if ownerID == "" && len(requests) > 0 {
				ownerID = requests[0].OwnerID
			}
			if ownerID == "" {
				ownerID = "operator_user"
			}
			agentID := detail.AssignedAgent
			if agentID == "" && len(requests) > 0 {
				agentID = requests[0].AgentID
			}
			if agentID == "" {
				agentID = db.AgentIDCuan
			}
			origin = &db.InboxRequest{
				OwnerID: ownerID,
				AgentID: agentID,
				RoomID:  targetRoomID,
			}
		}
	}
	gate = "account_outcome_inspection"
	if (task.IsAccountOutcome(&detail.Task) || legacyAccountPublicationMismatch(detail) || s.accountOutcomeSourceVerification(ctx, detail) != nil) && !s.accountOutcomeIndependentlyVerified(ctx, detail) && s.recoverSavedEvidence(ctx, detail, *origin) {
		return true
	}
	gate = "native_release_verification"
	if s.recoverNativeReleaseVerification(ctx, detail, requests) {
		return true
	}
	gate = "native_release"
	if s.recoverNativeReleaseHandoff(ctx, detail, requests) {
		return true
	}
	gate = "deterministic_release_done"
	if s.tryDeterministicNativeReleaseCompletion(ctx, detail) {
		return true
	}
	gate = "pending_auto_apply"
	if s.recoverPendingAutoApplyRelease(ctx, detail) {
		return true
	}
	s.observeInboxPublicationConfiguration(ctx, detail, *origin)
	s.diagnoseInboxStorageFailure(ctx, detail, *origin)
	s.observeInboxGitHubConnection(ctx, detail, *origin)
	if s.recoverReviewedPhaseHandoff(ctx, detail, requests) {
		return true
	}
	if s.recoverSourceVerifier(ctx, detail, *origin) {
		return true
	}
	if task.IsPublicationReconciliationOutcome(&detail.Task, detail.LatestAttempt, detail.Activities) {
		gate = "source_verification_handoff"
		if s.recoverManagerVerificationHandoff(ctx, detail, *origin, requests) {
			return true
		}
	}
	gate = "live_inspection"
	if s.recoverLiveResultInspection(ctx, detail, *origin) {
		return true
	}
	gate = "manager_handoff"
	if s.recoverManagerVerificationHandoff(ctx, detail, *origin, requests) {
		return true
	}
	gate = "saved_evidence"
	if s.recoverSavedEvidence(ctx, detail, *origin) {
		return true
	}
	if s.recoverInterruptedInboxTask(ctx, detail, *origin) {
		return true
	}
	recoverSnapshot := s.reviewSnapshotRecoveryAuthorized(ctx, detail, *origin)
	refreshShipLog := recoverSnapshot && s.needsPreparedShipLogReview(ctx, detail, requests)
	if recoverSnapshot && !refreshShipLog && taskRevisionAttemptCount(s.reviewBudgetDetail(ctx, detail)) >= 3 {
		latest, found := reviewAssessment(detail, "")
		if found && latest.RemainingWork == "verification" {
			for _, reviewed := range requests {
				if reviewed.State != "completed" {
					continue
				}
				if saved, ok := reviewAssessment(detail, reviewed.RequestID); ok && saved.Equal(latest) {
					if _, scheduled := s.startVerificationFinalization(ctx, reviewed, detail, saved); scheduled {
						return true
					}
					if _, scheduled := s.startVerificationFollowup(ctx, reviewed, detail, saved); scheduled {
						return true
					}
				}
			}
		}
	}
	// Every recovery gate above had its chance to schedule progress-capable
	// work. Rendering a fresh coordinator review here is only worth it when
	// the conversation can still act on the verdict: a revise whose
	// autonomous continuation is hard-capped by the attempt budget is
	// terminal on unchanged evidence, and re-reviewing it per watchdog cycle
	// or deploy burns a coordinator call forever (production Fase 2 task).
	gate = "budget_capped_revise"
	if !refreshShipLog && s.terminalBudgetCappedRevise(ctx, detail) {
		return false
	}
	// An infrastructure interruption replaces the attempt without changing the
	// work, so keying the review lineage on that attempt's ID would mint another
	// review of evidence already judged. Anchor it on the evidence instead.
	baseKey := "task-review:" + detail.LatestAttempt.ID
	if attemptIsInfraFault(detail.LatestAttempt) || quotaStoppedAttempt(detail.LatestAttempt) {
		baseKey = "task-review:interrupted:" + inboxReviewEvidenceDigest(detail)
	}

	// Single-flight per attempt: several independent triggers (runner completion,
	// watchdog, release sweep, verification admission) can call this at the same
	// instant. Each read the request list before the others inserted, so the
	// evaluation ladder (:evaluation: -> -v2 -> -v3) advanced concurrently and
	// minted three separate reviews for one attempt and one evidence digest
	// (observed: three requests 18.7s/20.2s/21.6s, all completed, all reaching
	// the same dead end). One attempt renders one review at a time.
	gate = "single_flight"
	if !s.inboxSingleFlight("review-queue:" + detail.LatestAttempt.ID) {
		return false
	}
	defer s.inboxSingleFlightRelease("review-queue:" + detail.LatestAttempt.ID)

	gate = "verdict_current"
	if recoverSnapshot && !refreshShipLog && s.reviewBundleVerdictCurrent(ctx, detail, requests) && s.inboxReviewVerdictExists(ctx, detail) {
		if release == "" {
			return false
		}
		// Never re-review a current-bundle verdict that already terminated in
		// blocked/pass, or whose cause is not a retryable platform fault.
		if s.settledBundleVerdictBlocksReleaseReview(ctx, detail) {
			return false
		}
	}

	key := baseKey
	if refreshShipLog {
		key = preparedShipLogReviewKey(detail.LatestAttempt.ID, inboxReviewEvidenceDigest(detail))
	}
	requestID := delegationMessageID(key)
	// Reconcile terminal legacy reviews using current snapshots, with deterministic
	// keys and a bounded retry. Never replay the original provider or user execution.
	gate = "review_chain"
	visited := make(map[string]bool)
	for step := 0; step < 30; step++ {
		if visited[requestID] {
			return false
		}
		visited[requestID] = true
		var matched *db.InboxRequest
		for _, q := range requests {
			if q.RequestID == requestID || matchInboxRequestIDOrRetry(q.RequestID, requestID) {
				matched = &q
				if q.State == "completed" || q.State == "running" || q.State == "queued" {
					break
				}
			}
		}
		if matched == nil {
			break
		}
		if refreshShipLog {
			return false
		}
		if matched.State == "queued" || matched.State == "running" || matched.State == "cancelling" {
			return false
		}
		if matched.State == "completed" {
			previous, err := s.projectStudioRepo.GetMessageByID(ctx, matched.MessageID)
			if err != nil || previous == nil || previous.AuthorType != "system" || previous.AuthorID != "cuan_work_review" || !strings.Contains(previous.Content, "/tasks/"+detail.ID) {
				return false
			}
			if recoverSnapshot && !inboxReviewPolicyBundleCurrent(previous.Content) && !s.reviewBundleVerdictCurrent(ctx, detail, requests) {
				// One release buys one fresh verdict for this evidence. Every
				// policy-marker repair used to mint its own review, so an
				// unchanged attempt could be re-judged once per missing marker.
				key = baseKey + ":policy:" + inboxReviewPolicyBundleID() + ":" + inboxReviewEvidenceDigest(detail)
				requestID = delegationMessageID(key)
			} else if recoverSnapshot && inboxReviewEvidenceChanged(detail, previous.Content) {
				key = baseKey + ":evidence:" + inboxReviewEvidenceDigest(detail)
				requestID = delegationMessageID(key)
			} else if recoverSnapshot && visualReviewNeedsRefresh(previous.Content, len(s.inboxReviewImages(ctx, detail))) {
				// Attachments are evidence, not prompt policy: a late artifact
				// delivery can change what exists without changing the digest.
				key = baseKey + ":visual-assessment-v2:" + inboxReviewEvidenceDigest(detail)
				requestID = delegationMessageID(key)
			} else if recoverSnapshot && s.needsPublicationAssessmentRefresh(ctx, detail, previous.Content) {
				key = baseKey + ":publication-assessment:" + inboxReviewEvidenceDigest(detail)
				requestID = delegationMessageID(key)
			} else if recoverSnapshot && !strings.Contains(key, ":policy:") && inboxReviewExecutionSucceeded(detail) && len(detailAcceptanceGaps(detail)) == 0 && !s.inboxReviewVerdictExists(ctx, detail) {
				// A saved assessment already judged this exact evidence digest and
				// instructions. A task stays in review because it was not accepted,
				// not because the evidence lacks a verdict: re-running the same review
				// on identical evidence cannot produce different acceptance and only
				// burns a provider turn. Production minted four assessments per digest
				// this way at ~60s intervals. Keep the ladder for a missing verdict.
				if !strings.Contains(key, ":evaluation:") && !strings.Contains(key, ":evaluation-v2:") && !strings.Contains(key, ":evaluation-v3:") {
					key = baseKey + ":evaluation:" + inboxReviewEvidenceDigest(detail)
					requestID = delegationMessageID(key)
				} else if strings.Contains(key, ":evaluation:") && !strings.Contains(key, ":evaluation-v2:") && !strings.Contains(key, ":evaluation-v3:") {
					idx := strings.Index(key, ":evaluation:")
					key = key[:idx] + ":evaluation-v2:" + inboxReviewEvidenceDigest(detail)
					requestID = delegationMessageID(key)
				} else if strings.Contains(key, ":evaluation-v2:") && !strings.Contains(key, ":evaluation-v3:") {
					idx := strings.Index(key, ":evaluation-v2:")
					key = key[:idx] + ":evaluation-v3:" + inboxReviewEvidenceDigest(detail)
					requestID = delegationMessageID(key)
				} else {
					return false
				}
			} else if nextKey, ok := advanceReviewKeyForRelease(key, baseKey, detail, release); ok {
				key = nextKey
				requestID = delegationMessageID(key)
			} else {
				return false
			}
		} else if (matched.State == "failed" || matched.State == "interrupted") && recoverSnapshot {
			// A generic provider failure already ran the full account failover
			// chain inside that request. Advancing the ladder immediately at the
			// early steps (:reconcile:, then :retry:) re-ran the identical chain
			// against the same down providers roughly a minute later (observed
			// in production: three failed requests, each with two
			// account_failover steps). Pace every provider-failed step by the
			// same recovery cooldown the :provider-recovery: step already used;
			// rescans mint the next step once it lapses. Non-provider failures
			// (permission toggles, interruptions) keep their immediate path.
			if matched.State == "failed" && isTransientReviewProviderError(matched.SafeError) && !isReviewProviderOutageRecoverable(*matched, time.Now().UTC()) {
				return false
			}
			if strings.Contains(key, ":release:") {
				if nextKey, ok := advanceReviewKeyForRelease(key, baseKey, detail, release); ok {
					key = nextKey
					requestID = delegationMessageID(key)
				} else {
					return false
				}
			} else if matched.State == "failed" && strings.Contains(matched.SafeError, "tool permission was denied") {
				if strings.HasSuffix(key, ":snapshot") {
					key += ":evaluation"
				} else {
					key += ":snapshot"
				}
				requestID = delegationMessageID(key)
			} else if strings.Contains(key, ":provider-recovery:") {
				if strings.HasSuffix(key, ":provider-recovery:1") && isReviewProviderOutageRecoverable(*matched, time.Now().UTC()) {
					key = strings.TrimSuffix(key, ":provider-recovery:1") + ":provider-recovery:2"
					requestID = delegationMessageID(key)
				} else if nextKey, ok := advanceReviewKeyForRelease(key, baseKey, detail, release); ok {
					key = nextKey
					requestID = delegationMessageID(key)
				} else {
					return false
				}
			} else if strings.Contains(key, ":policy:") || strings.Contains(key, ":verifier-correction-v6:") || strings.Contains(key, ":verifier-correction-v5:") || strings.Contains(key, ":source-assessment:") || strings.Contains(key, ":reconcile:") || strings.Contains(key, ":report-provenance:") || strings.Contains(key, ":assessment:") || strings.Contains(key, ":verification-assessment:") || strings.Contains(key, ":visual-assessment:") || strings.Contains(key, ":operational-assessment:") || strings.Contains(key, ":publication-assessment:") || strings.Contains(key, ":ownership-assessment:") || strings.Contains(key, ":manager:") || strings.Contains(key, ":provider-assessment:") || strings.Contains(key, ":evidence:") || strings.Contains(key, ":evaluation:") || strings.Contains(key, ":evaluation-v2:") || strings.Contains(key, ":evaluation-v3:") {
				if strings.HasSuffix(key, ":retry") {
					if matched.State == "interrupted" && !strings.HasSuffix(key, ":resume") && !strings.Contains(key, ":reconcile:") {
						key += ":resume"
						requestID = delegationMessageID(key)
					} else if strings.Contains(key, ":evaluation-v2:") && !strings.Contains(key, ":evaluation-v3:") && inboxReviewExecutionSucceeded(detail) {
						idx := strings.Index(key, ":evaluation-v2:")
						key = key[:idx] + ":evaluation-v3:" + inboxReviewEvidenceDigest(detail)
						requestID = delegationMessageID(key)
					} else if isReviewProviderOutageRecoverable(*matched, time.Now().UTC()) {
						key += ":provider-recovery:1"
						requestID = delegationMessageID(key)
					} else if nextKey, ok := advanceReviewKeyForRelease(key, baseKey, detail, release); ok {
						key = nextKey
						requestID = delegationMessageID(key)
					} else {
						return false
					}
				} else {
					key += ":retry"
					requestID = delegationMessageID(key)
				}
			} else {
				key += ":reconcile:" + inboxReviewEvidenceDigest(detail)
				requestID = delegationMessageID(key)
			}
		} else {
			return false
		}
	}
	gate = "duplicate_request"
	for _, q := range requests {
		if q.RequestID == requestID || matchInboxRequestIDOrRetry(q.RequestID, requestID) {
			return false
		}
	}

	now := time.Now().UTC()
	reported := inboxReportEvidence(detail)
	content := fmt.Sprintf("Review the result for [%s](%s).\n\nProject: %s. Current task: %s; execution: %s.\n\nOriginal request and approved scope:\n%s\n\nReported result:\n%s\n\nVerification evidence:\n%s\n\nExecution limitation:\n%s\n\nReview the supplied task snapshot against the request without calling native tools, inspecting files or running commands. A failed attempt or missing verification is not completion. Have the task session inspect its existing workspace, perform checks and correct the concrete gap within the original approval; do not attempt that execution in Inbox. Report the outcome here in the user's language and distinguish reported evidence from checks actually observed. For a fix within approved scope emit a cuan-delegate block with a concrete revision of task_id %s; do not create duplicate work or ask the user to operate tasks. Ask for approval only for new scope. This automated result is not new user authorization.", detail.Title, taskWebPath(detail.ProjectID, detail.ID), detail.ProjectID, detail.Status, detail.LatestAttempt.Status, truncateProjectText(project.TaskScopeInstructions(detail.Instructions), 9000), truncateProjectText(reported.Summary, 6000), truncateProjectText(reported.Verification, 6000), truncateProjectText(detail.LatestAttempt.ErrorMessage, 1000), detail.ID)
	content += fmt.Sprintf("\n\nReport provenance: %s; reported attempt: %s.\n\nHistorical task state (reference only, not current verification):\n%s\n%s\nPrior report from attempt %s:\n%s", reported.Provenance, reported.AttemptID, truncateProjectText(reported.HistoricalSummary, 3000), truncateProjectText(reported.HistoricalVerification, 3000), reported.HistoricalAttemptID, truncateProjectText(reported.HistoricalReport, 3000))
	content += "\n\nReview evidence digest: " + inboxReviewEvidenceDigest(detail)
	if preparedShipLogApproval(detail, reported, false) != nil {
		content += "\n" + preparedShipLogApprovalReviewMarker
	}
	for _, policy := range inboxReviewPolicies() {
		content += "\n" + policy
	}
	content += "\n" + inboxReviewPolicyBundleMarker()
	content += taskRecoveryContext(detail)
	q := db.InboxRequest{OwnerID: origin.OwnerID, AgentID: origin.AgentID, RoomID: targetRoomID, RequestID: requestID, MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: requestID, State: "queued", CreatedAt: now, Deadline: now.Add(10 * time.Minute)}
	message := &db.ProjectMessage{ID: q.MessageID, RoomID: q.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", AuthorName: "Cuan", Content: content, CreatedAt: now, UpdatedAt: now}
	gate = "accept_request"
	if _, fresh, err := store.AcceptInboxRequest(ctx, q, message); err == nil && fresh {
		gate = "queued"
		s.publishInbox(q.RoomID)
		if targetRoomID != detail.SourceRoomID && detail.SourceRoomID != "" {
			s.publishInbox(detail.SourceRoomID)
		}
		s.kickInboxRoom(q.RoomID)
		return true
	}
	return false
}

// settledBundleVerdictBlocksReleaseReview stops release sweeps and delivery
// retries from minting a fresh review on top of an already-current verdict when
// the verdict already terminated in blocked/pass or the failure is not a
// platform-retryable fault.
func (s *Server) settledBundleVerdictBlocksReleaseReview(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if detail == nil {
		return false
	}
	current := detail
	saved, hasSaved := reviewAssessment(current, "")
	if !hasSaved && s.taskSvc != nil && current.ID != "" {
		if fresh, err := s.taskSvc.GetTaskDetail(ctx, current.ID); err == nil && fresh != nil {
			current = fresh
			saved, hasSaved = reviewAssessment(current, "")
		}
	}
	if hasSaved && (saved.Decision == "blocked" || saved.Decision == "pass") {
		return true
	}
	return !isRetryableRecoveryCause(s.classifyInboxRecoveryCause(ctx, current))
}

const reviewProviderRecoveryCooldown = 15 * time.Minute

// isReviewProviderOutageRecoverable bounds delayed recovery past :retry to
// failed review requests whose SafeError reflects a transient provider or quota
// outage after a 15-minute cooldown, preserving strict tight-loop caps.
func isReviewProviderOutageRecoverable(q db.InboxRequest, now time.Time) bool {
	if q.State != "failed" || !isTransientReviewProviderError(q.SafeError) {
		return false
	}
	ref := q.CreatedAt
	if q.StartedAt != nil && q.StartedAt.After(ref) {
		ref = *q.StartedAt
	}
	if n := len(q.Steps); n > 0 && q.Steps[n-1].At.After(ref) {
		ref = q.Steps[n-1].At
	}
	return !ref.IsZero() && now.Sub(ref) >= reviewProviderRecoveryCooldown
}

func isTransientReviewProviderError(safeErr string) bool {
	trimmed := strings.TrimSpace(safeErr)
	if trimmed == "" {
		return false
	}
	if isRetryableProviderFailure(trimmed) || isInboxQuotaFailure(trimmed) || strings.Contains(trimmed, inboxReviewProviderWaiting) {
		return true
	}
	lower := strings.ToLower(trimmed)
	// A route that cannot read the evidence is a brain-selection problem, not a
	// verdict on the work: another route or a later release can serve the same
	// review. Treat it as recoverable so a stranded review is re-queued instead
	// of leaving the task in "review" forever.
	if strings.Contains(lower, "does not support image input") {
		return true
	}
	return strings.Contains(lower, "timed out") || strings.Contains(lower, "usage limit") || strings.Contains(lower, "temporarily unavailable")
}

func (s *Server) needsPublicationAssessmentRefresh(ctx context.Context, detail *task.TaskDetailResponse, previousContent string) bool {
	if strings.Contains(previousContent, inboxPublicationReviewPolicy) {
		return false
	}
	if !publicationReviewNeedsRefresh(previousContent, s.missingManagedSourceAdmission(ctx, detail)) {
		return false
	}
	observation := s.inboxReviewPublication(ctx, detail)
	return observation != nil && observation.Required && !observation.Verified
}

func (s *Server) sendBusinessFriendlyReviewNotification(ctx context.Context, taskID, title, summary, currentRoomID, sourceRoomID string, attemptNum int, gaps []string, projectName ...string) {
	if s.projectStudioRepo == nil {
		return
	}
	content, _ := runner.FormatBusinessFriendlyReviewMessage(title, summary, gaps, attemptNum, projectName...)
	linkTask := task.Task{ID: strings.TrimSpace(taskID)}
	if s.taskSvc != nil {
		if detail, err := s.taskSvc.GetTaskDetail(ctx, linkTask.ID); err == nil && detail != nil {
			linkTask = detail.Task
		}
	}
	linkRoom := strings.TrimSpace(sourceRoomID)
	if linkRoom == "" {
		linkRoom = strings.TrimSpace(currentRoomID)
	}
	taskLink := fmt.Sprintf("\n\n[Tinjau rincian pekerjaan](%s)", taskRoomWebPath(linkTask, linkRoom))
	fullMsg := content + taskLink

	rooms := make(map[string]bool)
	if currentRoomID != "" {
		rooms[currentRoomID] = true
	}
	if sourceRoomID != "" {
		rooms[sourceRoomID] = true
	}

	for rID := range rooms {
		// Single-bubble idempotency: do not create duplicate bubble if an identical message exists in room
		if msgs, err := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, rID, 5); err == nil && len(msgs) > 0 {
			alreadySent := false
			for i := len(msgs) - 1; i >= 0 && i >= len(msgs)-5; i-- {
				if msgs[i].Content == fullMsg || (strings.Contains(msgs[i].Content, taskID) && strings.Contains(msgs[i].Content, content)) {
					alreadySent = true
					break
				}
			}
			if alreadySent {
				continue
			}
		}

		msg := &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     rID,
			AuthorType: "agent",
			AuthorID:   "cuan_assistant",
			AuthorName: "Cuan",
			Content:    fullMsg,
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
		}
		if err := s.projectStudioRepo.CreateMessage(ctx, msg); err == nil {
			s.publishInbox(rID)
		}
	}
}

// recoverPendingAutoApplyRelease retries auto-apply for tasks whose saved review
// already verified the implementation and only flagged a pending release.
func (s *Server) recoverPendingAutoApplyRelease(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.Status != task.AttemptStatusSucceeded {
		return false
	}
	if d.Status == task.TaskStatusDone || d.Status == task.TaskStatusCancelled || d.Status == "canceled" {
		return false
	}
	if strings.Contains(d.CompleteNote, "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis") {
		return false
	}
	// A scope that forbids pushing can never be satisfied by auto-apply — no
	// review or release changes that. Check it before anything else so the
	// sweep declines immediately instead of retrying every 30s and re-blocking
	// the task forever (production: msg_52d5fe4d skipped for hours).
	if policy, pErr := s.taskPublicationPolicy(ctx, d); pErr == nil && policy.DenyPush {
		return false
	}
	latest, found := reviewAssessment(d, "")
	if !found {
		return false
	}
	pendingPublication := pendingPublicationFromAssessment(latest)
	if !pendingPublication || s.projectSvc == nil || d.ProjectID == "" {
		return false
	}
	// Do not auto-apply while independent verification is still owed for the
	// source commit; overwriting task.CommitSHA with the merge commit breaks
	// the verifier's exact-source claim.
	if latest.RemainingWork == "verification" || s.visualAcceptancePending(ctx, d) {
		return false
	}
	// Publication already satisfied (exact live commit, containment or a
	// verified deployment receipt): re-applying cannot progress the task,
	// and its failure path would only append a merge-failure marker over
	// published work. Decline so the review queue continues to the
	// verification gates that own the remaining work.
	if obs := s.inboxReviewPublication(ctx, d); obs != nil && obs.Verified {
		return false
	}
	proj, err := s.projectSvc.Get(ctx, d.ProjectID)
	if err != nil || proj == nil || !project.SettingsFromMetadata(proj.Metadata).IsAutoDeployEnabled() {
		return false
	}
	return s.autoApplyAndDeployTask(ctx, d.ID, d.ProjectID)
}
