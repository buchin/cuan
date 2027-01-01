package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// orchestrateBlockedInboxTasks inspects tasks in status 'blocked' and 'review', and performs:
//  1. Autonomous Self-Healing: If within attempt budget (< 5 attempts) and actionable revision
//     is available with manager continuation allowed, queues a correction attempt immediately.
//  2. Autonomous Publication Reconciliation: If task changes are verified on an auto_deploy project,
//     triggers auto-apply and deploy autonomously without freezing idle.
//  3. 1-Click Action Card (cuan-approval): If human input/decision is needed (or budget threshold reached),
//     posts a clean, deduplicated continuation proposal card in the conversation room so the user
//     can unblock work with a single tap (Zero Cognitive Fatigue).
func (s *Server) orchestrateBlockedInboxTasks(ctx context.Context) {
	if s.taskSvc == nil || s.projectStudioRepo == nil || !s.executesInbox() {
		return
	}

	blockedTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusBlocked)
	reviewTasks, _ := s.watchdogTaskStatusReferences(ctx, task.TaskStatusReview)
	var tasks []task.TaskStatusReference
	tasks = append(tasks, blockedTasks...)
	tasks = append(tasks, reviewTasks...)
	if len(tasks) == 0 {
		return
	}

	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return
	}

	candidateIDs := make([]string, 0, len(tasks))
	for _, t := range tasks {
		if t.SourceRoomID != "" && t.ManagedDelegation {
			candidateIDs = append(candidateIDs, t.ID)
		}
	}
	if len(candidateIDs) == 0 {
		return
	}
	latestMap := s.taskSvc.LatestAttemptsMapForIDs(ctx, candidateIDs)

	requestsByRoom := make(map[string][]db.InboxRequest)
	for _, t := range tasks {
		if t.SourceRoomID == "" || !t.ManagedDelegation {
			continue
		}

		watchdogAlertMu.Lock()
		cooldown, inCooldown := watchdogTaskCooldown[t.ID]
		watchdogAlertMu.Unlock()
		if inCooldown && time.Now().Before(cooldown) {
			continue
		}

		// Don't interfere if an attempt is currently running or queued
		latest := latestMap[t.ID]
		if latest == nil {
			s.recordWatchdogDiagnostic(ctx, t.ID, "", "latest_attempt_missing")
			continue
		}
		if latest.Status == task.AttemptStatusRunning || latest.Status == task.AttemptStatusQueued {
			continue
		}
		if latest.CancelRequested || latest.CanceledAt != nil {
			continue
		}

		// Check if there is an active launch in progress
		if launch, e := s.taskSvc.LatestLaunch(ctx, t.ID); e == nil && launch != nil {
			if launchStillActive(launch) {
				s.recordWatchdogDiagnostic(ctx, t.ID, latest.ID, "active_launch:"+launch.State)
				continue
			}
		}

		detail, err := s.taskSvc.GetTaskDetail(ctx, t.ID)
		if err != nil || detail == nil {
			code := "detail_missing"
			if err != nil {
				code = "detail_error:" + err.Error()
			}
			s.recordWatchdogDiagnostic(ctx, t.ID, latest.ID, code)
			continue
		}

		// Find the latest review assessment bound to the current attempt.
		// An assessment saved for a previous attempt (e.g. the developer attempt
		// that requested verification) must not count as a verdict on the newest
		// attempt: production parked a task in review for hours because the
		// watchdog saw the previous attempt's assessment and never queued a
		// review of the verification attempt that followed it.
		var latestAssessment *inboxReviewEvaluation
		var assessmentRequestID string
		for i := len(detail.Activities) - 1; i >= 0; i-- {
			act := detail.Activities[i]
			if act == nil || detail.LatestAttempt == nil || act.ActivityType != reviewAssessmentActivity || act.Author != "coordinator" || act.AttemptID == nil || *act.AttemptID != detail.LatestAttempt.ID {
				continue
			}
			var record reviewAssessmentRecord
			if err := json.Unmarshal([]byte(act.Message), &record); err == nil && record.Assessment.Decision != "" {
				latestAssessment = &record.Assessment
				assessmentRequestID = record.RequestID
				break
			}
		}
		// A blocked task whose terminal attempt has no saved verdict has no
		// driver at all: continuation needs an assessment, the card needs an
		// assessment, and the queue paths above need an interrupted or
		// provider-limited attempt. Record the gap once per attempt instead
		// of parking silently (production shape behind several stalls).
		if latestAssessment == nil && detail.LatestAttempt != nil && detail.Status == task.TaskStatusBlocked &&
			(detail.LatestAttempt.Status == task.AttemptStatusFailed || detail.LatestAttempt.Status == task.AttemptStatusInterrupted) {
			s.recordWatchdogDiagnostic(ctx, detail.ID, detail.LatestAttempt.ID, "assessment_missing")
		}

		requests, ok := requestsByRoom[detail.SourceRoomID]
		if !ok {
			var err error
			requests, err = repo.ListInboxRequests(ctx, detail.SourceRoomID)
			if err != nil {
				attemptID := ""
				if detail.LatestAttempt != nil {
					attemptID = detail.LatestAttempt.ID
				}
				s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "requests_error:"+err.Error())
				continue
			}
			requestsByRoom[detail.SourceRoomID] = requests
		}

		// Resolve the task's root owner authorization request.
		// System review turns create evaluation context, but never fresh consent.
		// All continuation paths require the original user authorization lineage.
		var rootRequest *db.InboxRequest
		for i := range requests {
			if matchMessageID(requests[i].MessageID, detail.SourceMessageID) && requests[i].State != "canceled" && requests[i].State != "cancelled" && requests[i].State != "cancelling" {
				rootRequest = &requests[i]
				break
			}
		}
		if rootRequest == nil {
			for i := range requests {
				if matchMessageID(requests[i].MessageID, detail.SourceMessageID) {
					rootRequest = &requests[i]
					break
				}
			}
		}
		if rootRequest == nil && len(requests) > 0 {
			for i := range requests {
				if requests[i].State != "canceled" && requests[i].State != "cancelled" && requests[i].State != "cancelling" {
					rootRequest = &requests[i]
					break
				}
			}
			if rootRequest == nil {
				rootRequest = &requests[0]
			}
		}
		if rootRequest == nil && detail.SourceMessageID == "" && !inboxDelegationLineage(detail) {
			if synthetic, ok := s.ownerLaunchedOrigin(ctx, detail); ok {
				rootRequest = &synthetic
			}
		}
		if rootRequest == nil {
			attemptID := ""
			if detail.LatestAttempt != nil {
				attemptID = detail.LatestAttempt.ID
			}
			s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, fmt.Sprintf("root_request_missing:requests=%d", len(requests)))
			continue
		}

		origin := *rootRequest
		if origin.AgentID == "" {
			if detail.AssignedAgent != "" {
				origin.AgentID = detail.AssignedAgent
			} else {
				origin.AgentID = "agent_cuan"
			}
		}
		if origin.OwnerID == "" {
			for i := range requests {
				if requests[i].OwnerID != "" {
					origin.OwnerID = requests[i].OwnerID
					break
				}
			}
		}

		attemptCount := taskRevisionAttemptCount(detail)
		hasObservation := s.watchdogHasBoundObservation(ctx, detail)

		// 1. Autonomous publication reconciliation:
		// When code is verified but uncontained in running release on an auto_deploy project,
		// trigger native release (if managed) or auto-deploy autonomously. Never hijack an
		// already-published native release or live-inspection stage using an older attempt's
		// publication assessment.
		if latestAssessment != nil &&
			detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusSucceeded &&
			(pendingPublicationFromAssessment(*latestAssessment) || (latestAssessment.SourceReview == "pass" && (latestAssessment.RemainingWork == "publication" || latestAssessment.RemainingWork == "none"))) &&
			!s.visualAcceptancePending(ctx, detail) {
			if s.recoverNativeReleaseHandoff(ctx, detail, requests) {
				s.kickTaskLaunches()
				log.Printf("[Watchdog AI Orchestrator] Autonomously recovered native release handoff for task %s", detail.ID)
				continue
			}
		}
		if currentAssessment, hasCurrent := reviewAssessment(detail, ""); hasCurrent &&
			latestAttemptAllowsAutoApply(detail) &&
			currentAssessment.SourceReview != "revise" &&
			(pendingPublicationFromAssessment(currentAssessment) || currentAssessment.RemainingWork == "publication" || currentAssessment.RemainingWork == "none" || strings.HasPrefix(currentAssessment.Revision, "Native publication reconciliation:")) &&
			(currentAssessment.SourceReview == "pass" || currentAssessment.Decision == "pass" || pendingPublicationFromAssessment(currentAssessment) || strings.HasPrefix(currentAssessment.Revision, "Native publication reconciliation:")) &&
			(!s.independentCodeReviewMissing(ctx, detail) || s.independentVerificationCompletedForCommit(ctx, detail)) &&
			!s.visualAcceptancePending(ctx, detail) &&
			!strings.Contains(detail.CompleteNote, "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis") &&
			!strings.Contains(detail.CompleteNote, deployProductionFailMarker) &&
			!s.taskHasFailedDeployment(ctx, detail) &&
			s.projectSvc != nil && detail.ProjectID != "" {
			if obs := s.inboxReviewPublication(ctx, detail); obs == nil || !obs.Verified {
				if proj, err := s.projectSvc.Get(ctx, detail.ProjectID); err == nil && proj != nil {
					if project.SettingsFromMetadata(proj.Metadata).IsAutoDeployEnabled() {
						if s.autoApplyAndDeployTask(ctx, detail.ID, detail.ProjectID) {
							log.Printf("[Watchdog AI Orchestrator] Autonomously triggered auto-deploy for verified publication task %s", detail.ID)
							continue
						}
					}
				}
			}
		}

		// 1b. Autonomous merge-conflict reconciliation:
		// When verified code cannot be auto-applied due to a merge conflict on the target branch,
		// autonomously delegate conflict resolution back to the dev runner (bounded to once per attempt).
		if latestAssessment != nil &&
			latestAssessment.SourceReview == "pass" &&
			(latestAssessment.RemainingWork == "publication" || latestAssessment.RemainingWork == "none") &&
			detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusSucceeded &&
			len(detail.Attempts) < 6 &&
			isAutoApplyMergeConflict(detail.CompleteNote) {
			if policy, pErr := s.taskPublicationPolicy(ctx, detail); pErr == nil && !policy.ReadOnlyRepository && !policy.DenyPush {
				launchID := delegationMessageID(fmt.Sprintf("watchdog-conflict-reconcile:%s:%s", detail.ID, detail.LatestAttempt.ID))
				existingLaunch, lErr := s.taskSvc.GetLaunch(ctx, task.LaunchID(detail.ID, launchID))
				targetAttID := task.AttemptRequestID(detail.ID, launchID)
				alreadyAttempted := lErr == nil && existingLaunch != nil
				if !alreadyAttempted {
					for _, a := range detail.Attempts {
						if a != nil && a.ID == targetAttID {
							alreadyAttempted = true
							break
						}
					}
				}
				if !alreadyAttempted {
					conflictRevision := "Reconcile merge conflict with the latest target branch: fetch origin, merge or rebase the latest target branch into the task branch, resolve all merge conflicts while preserving the approved fix, run targeted verification tests to confirm everything passes, and commit/push the updated branch so auto-apply can merge cleanly."
					notice := s.startAuthorizedLaunch(ctx, origin, detail, launchID, origin.RequestID, conflictRevision)
					s.kickTaskLaunches()
					log.Printf("[Watchdog AI Orchestrator] Autonomously launched merge-conflict reconciliation for task %s (attempt %s, notice=%s)",
						detail.ID, detail.LatestAttempt.ID, notice)
					continue
				}
			}
		}

		// Autonomous review queueing for interrupted review/blocked tasks BEFORE generic continuation
		// so interrupted VerificationIntent/LiveInspection attempts hit recoverSourceVerifier/recoverInspectionVerifier
		// instead of being hijacked by ordinary startAuthorizedLaunch (when attemptCount < 3).
		// Provider-limited failures (usage limit / region / transport) are resumable
		// infrastructure stops recorded as failed, not interrupted: without this
		// branch no watchdog path ever retries them for delegation-lineage tasks
		// (production: a recovered attempt died instantly on a usage limit and
		// then parked blocked with no driver at all).
		if (t.Status == task.TaskStatusReview || t.Status == task.TaskStatusBlocked) && detail.LatestAttempt != nil && (detail.LatestAttempt.Status == task.AttemptStatusInterrupted || task.ProgressStalledAttempt(detail.LatestAttempt) || providerLimitedInboxTaskCanResume(detail)) {
			watchdogAlertMu.Lock()
			cooldownUntil := watchdogTaskCooldown[detail.ID]
			watchdogAlertMu.Unlock()
			if !time.Now().After(cooldownUntil) {
				continue
			}
			handled := false
			if detail.Launch != nil && detail.Launch.State == "stopped" && detail.Launch.SafeError == "The verification scope could not be validated." {
				log.Printf("[Watchdog AI Orchestrator] Re-queueing stopped verification recovery task %s (attempt=%s)", detail.ID, detail.LatestAttempt.ID)
				queued := task.TaskStatusQueued
				if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "runner", task.UpdateTaskRequest{Status: &queued}); err != nil {
					log.Printf("[Watchdog AI Orchestrator] Re-queue failed task=%s: %v", detail.ID, err)
				} else {
					handled = true
				}
			} else if s.queueInboxTaskReviewWithRelease(ctx, detail, s.activePlatformRelease()) {
				log.Printf("[Watchdog AI Orchestrator] Autonomously queueing interrupted %s task %s (attempt=%s)", t.Status, detail.ID, detail.LatestAttempt.ID)
				handled = true
			} else if s.recoverInterruptedInboxTask(ctx, detail, origin) {
				// The review queue refused (for example a typed-intent gate),
				// but direct interruption recovery with the authoritative
				// origin accepts. Never leave refusal as the only outcome.
				s.kickTaskLaunches()
				log.Printf("[Watchdog AI Orchestrator] Directly recovered interrupted task %s (attempt=%s) after review queueing refused", detail.ID, detail.LatestAttempt.ID)
				handled = true
			}
			watchdogAlertMu.Lock()
			watchdogTaskCooldown[detail.ID] = time.Now().Add(30 * time.Second)
			watchdogAlertMu.Unlock()
			if handled {
				continue
			}
			if hasObservation {
				s.recordWatchdogDiagnostic(ctx, detail.ID, detail.LatestAttempt.ID, "typed_recovery_pending")
				continue
			}
			// Neither recovery path accepted the task. Parking here silently
			// was the production failure: every later cycle repeated the same
			// refusal behind a cooldown and the owner was never told. Record
			// a system recovery assessment bound to this attempt and fall
			// through, so autonomous continuation (within budget) or the
			// 1-click owner card below acts on it instead.
			if latestAssessment == nil {
				if record, ok := s.recordWatchdogRecoveryAssessment(ctx, detail); ok {
					latestAssessment = &record.Assessment
					assessmentRequestID = record.RequestID
				}
			}
			log.Printf("[Watchdog AI Orchestrator] Interrupted task %s (attempt=%s) refused by review queue and direct recovery; falling through to continuation/card handling", detail.ID, detail.LatestAttempt.ID)
		}

		// 2. Autonomous Self-Healing:
		// When within budget (< 3 attempts), manager indicates continue/replan, actionable revision is available,
		// and work is internal (not external).
		// Guard against policy conflicts (e.g. a code task locked to ReadOnlyRepository) and identical repeated blockers.
		policyConflict := false
		if task.NormalizeExecutionCategory(detail.ExecutionCategory) == task.ExecutionCategoryCode {
			if executionpolicy.FromInstructions(detail.Instructions).ReadOnlyRepository {
				policyConflict = true
				log.Printf("[Watchdog AI Orchestrator] Policy conflict on code task %s: ReadOnlyRepository=true; skipping autonomous retry", detail.ID)
			}
		}
		identicalBlocker := false
		if len(detail.Attempts) >= 2 {
			prev := detail.Attempts[len(detail.Attempts)-2]
			curr := detail.LatestAttempt
			if prev != nil && curr != nil && (curr.Status == task.AttemptStatusFailed || curr.Status == task.AttemptStatusInterrupted) && prev.Status == curr.Status {
				prevReason := strings.TrimSpace(prev.ErrorMessage)
				currReason := strings.TrimSpace(curr.ErrorMessage)
				if prevReason != "" && prevReason == currReason {
					identicalBlocker = true
					log.Printf("[Watchdog AI Orchestrator] Identical blocker across attempts on task %s; skipping autonomous retry", detail.ID)
				}
			}
		}
		retryAutoDeployScript := false
		if attemptCount >= task.MaxAttemptsFor() && attemptCount < task.MaxInfrastructureAttempts && s.projectSvc != nil && detail.ProjectID != "" {
			if proj, pErr := s.projectSvc.Get(ctx, detail.ProjectID); pErr == nil && proj != nil && project.EffectiveDeployScript(proj.Metadata, proj.LocalPath) != "" {
				for _, a := range detail.Attempts {
					if a != nil && strings.HasPrefix(a.ErrorMessage, "Kepatuhan auto_deploy:") {
						retryAutoDeployScript = true
						break
					}
				}
			}
		}
		retryReleaseVerification := hasReleaseReEvaluationSinceAttempt(detail, s.activePlatformRelease(), detail.LatestAttempt)
		// The correction budget is per owner cycle, and a verification attempt
		// never spends it. Judge this path by the same cycle-filtered count as
		// the review and delegation gates: a fresh review of a verification
		// attempt must not mint a new autonomous execution once the cycle has
		// Check the single unified retry budget policy, while preserving explicit
		// auto-deploy script and release-verification retry exceptions below.
		var assessmentReq db.InboxRequest
		if latestAssessment != nil && assessmentRequestID != "" {
			for i := range requests {
				if requests[i].RequestID == assessmentRequestID {
					assessmentReq = requests[i]
					break
				}
			}
		}
		revisionText := ""
		if latestAssessment != nil {
			revisionText = latestAssessment.Revision
		}
		infraCapReached := taskInfrastructureAttemptCount(detail) >= task.MaxInfrastructureAttempts
		revisionCapReached := s.revisionBudgetExhausted(ctx, assessmentReq, detail, revisionText)
		// Exact-source verification has its own admission, readiness and
		// retry identity. A stopped verifier or a saved code-review verdict
		// must never open a writable execution through the generic fallback.
		exactVerification := hasObservation ||
			(latestAssessment != nil && latestAssessment.RemainingWork == "verification" && s.independentCodeReviewMissing(ctx, detail))
		if exactVerification && (s.recoverSourceVerifier(ctx, detail, origin) ||
			s.recoverLiveResultInspection(ctx, detail, origin) ||
			s.recoverManagerVerificationHandoff(ctx, detail, origin, requests)) {
			s.kickTaskLaunches()
			continue
		}
		prerequisiteBlocked := detail.LatestAttempt != nil &&
			detail.LatestAttempt.Status == task.AttemptStatusFailed &&
			!task.RetryWorthy(detail.LatestAttempt.ErrorMessage) &&
			task.ClassifyAttemptFailure(detail.LatestAttempt.ErrorMessage) == task.FailurePrerequisite
		if !policyConflict && !prerequisiteBlocked && (!identicalBlocker || retryAutoDeployScript || retryReleaseVerification) && (!infraCapReached || retryReleaseVerification) && latestAssessment != nil && (!revisionCapReached || retryAutoDeployScript || retryReleaseVerification) &&
			!exactVerification &&
			latestAssessment.RemainingWork != "external" &&
			(!strings.HasPrefix(latestAssessment.Revision, "Native publication reconciliation:") || retryAutoDeployScript) &&
			(latestAssessment.ManagerAction == "continue" || latestAssessment.ManagerAction == "replan") &&
			latestAssessment.Decision == "revise" &&
			latestAssessment.RequestedOutcome != "needs_input" &&
			strings.TrimSpace(latestAssessment.Revision) != "" {

			sourceRequestID := origin.RequestID
			hasExistingAttempt := func(id string) bool {
				targetAttID := task.AttemptRequestID(detail.ID, id)
				for _, a := range detail.Attempts {
					if a != nil && a.ID == targetAttID {
						return true
					}
				}
				return false
			}
			baseKey := fmt.Sprintf("watchdog-continuation:%s:%s:%d", detail.ID, sourceRequestID, len(detail.Attempts)+1)
			launchID := delegationMessageID(baseKey)
			for retrySeq := 1; retrySeq <= 10; retrySeq++ {
				existingLaunch, lErr := s.taskSvc.GetLaunch(ctx, task.LaunchID(detail.ID, launchID))
				if (lErr == nil && existingLaunch != nil && (existingLaunch.State == "stopped" || existingLaunch.State == "cancelled")) || hasExistingAttempt(launchID) {
					launchID = delegationMessageID(fmt.Sprintf("%s:retry:%d", baseKey, retrySeq))
					continue
				}
				break
			}
			revision := latestAssessment.Revision
			if latestAssessment.RemainingWork == "verification" {
				revision = verificationReviewRevision(revision)
			}
			notice := s.startAuthorizedLaunch(ctx, origin, detail, launchID, sourceRequestID, revision)
			s.kickTaskLaunches()
			log.Printf("[Watchdog AI Orchestrator] Autonomously launched continuation for blocked task %s (attempt %d/3, notice=%s): %s",
				detail.ID, attemptCount+1, notice, latestAssessment.Revision)

			launched := false
			if launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(detail.ID, launchID)); err == nil && launchStillActive(launch) {
				launched = true
				watchdogAlertMu.Lock()
				delete(watchdogTaskCooldown, detail.ID)
				watchdogAlertMu.Unlock()
			} else {
				watchdogAlertMu.Lock()
				watchdogTaskCooldown[detail.ID] = time.Now().Add(1 * time.Minute)
				watchdogAlertMu.Unlock()
				// The launch did not start. Continuing here looped forever:
				// every cycle re-attempted the same start behind the
				// cooldown and the owner card below was never reached, so
				// the task parked silently although a saved assessment and
				// an actionable revision existed. Fall through so the card
				// offers the owner one tap instead.
				log.Printf("[Watchdog AI Orchestrator] Continuation launch did not start for task %s; falling through to owner card", detail.ID)
				attemptID := ""
				if detail.LatestAttempt != nil {
					attemptID = detail.LatestAttempt.ID
				}
				s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "continuation_start_failed")
			}
			if launched {
				continue
			}
		}

		// Autonomous review queueing if attempt succeeded without a settled
		// verdict or was interrupted while in review. Settlement is the
		// digest-bound question (reviewAssessmentSettled): a raw assessment
		// activity can exist yet no longer match the current evidence (for
		// example acceptance completed the DoD checklist after the verdict
		// was saved under the legacy digest), and keying on the raw record
		// left such tasks in review with no actor at all (production: a
		// routine audit task the visual audit reopened after completion).
		if t.Status == task.TaskStatusReview && detail.LatestAttempt != nil &&
			((!reviewAssessmentSettled(detail) && detail.LatestAttempt.Status == task.AttemptStatusSucceeded) ||
				detail.LatestAttempt.Status == task.AttemptStatusInterrupted) {
			watchdogAlertMu.Lock()
			cooldownUntil := watchdogTaskCooldown[detail.ID]
			watchdogAlertMu.Unlock()
			if time.Now().After(cooldownUntil) {
				// Pass the active release so an exhausted review ladder can mint
				// exactly one fresh verdict per release. A platform fix (provider
				// routing, prompt contract) can make an unchanged review succeed,
				// and without the release key the ladder stayed dead forever.
				if s.queueInboxTaskReviewWithRelease(ctx, detail, s.activePlatformRelease()) {
					log.Printf("[Watchdog AI Orchestrator] Autonomously queued review evaluation for review task %s (attempt=%s)", detail.ID, detail.LatestAttempt.Status)
				}
				watchdogAlertMu.Lock()
				watchdogTaskCooldown[detail.ID] = time.Now().Add(30 * time.Second)
				watchdogAlertMu.Unlock()
			}
			continue
		}

		// 2. 1-Click Action Card (Zero Cognitive Fatigue):
		// If autonomous continuation was not possible (needs owner decision, permission, or budget threshold reached),
		// present a 1-click continuation approval card in the conversation room so user can unblock in 1 tap.
		// ONLY for blocked tasks—never spam the room for internal review states.
		if t.Status == task.TaskStatusBlocked && latestAssessment != nil {
			s.postContinuationActionCard(ctx, detail, assessmentRequestID, *latestAssessment)
		}

		// 3. Converge a review task that can no longer advance. The latest
		// attempt already terminated abnormally and its review verdict for this
		// exact evidence is saved, yet no follow-up launch was started. Leaving
		// it in "review" claims an actor is still evaluating while the evidence
		// can never change, so the watchdog re-examines the same dead end every
		// cycle and the room can never resolve. Record the state the UI already
		// reports (EffectiveStatus maps a failed attempt to blocked) so the
		// blocked path offers one explicit decision instead of hot-looping.
		if t.Status == task.TaskStatusReview && detail.LatestAttempt != nil && detail.LatestAttempt.Status == task.AttemptStatusFailed {
			assessedForAttempt := false
			for i := len(detail.Activities) - 1; i >= 0; i-- {
				act := detail.Activities[i]
				if act == nil || act.ActivityType != reviewAssessmentActivity || act.AttemptID == nil || *act.AttemptID != detail.LatestAttempt.ID {
					continue
				}
				var record reviewAssessmentRecord
				if json.Unmarshal([]byte(act.Message), &record) == nil && record.Assessment.Decision != "" {
					assessedForAttempt = true
					break
				}
			}
			if assessedForAttempt {
				blocked := task.TaskStatusBlocked
				if _, err := s.taskSvc.UpdateTask(ctx, detail.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err == nil {
					log.Printf("[Watchdog AI Orchestrator] Converged stalled review task %s to blocked: latest attempt %s failed and its review verdict is already saved", detail.ID, detail.LatestAttempt.ID)
				}
				watchdogAlertMu.Lock()
				watchdogTaskCooldown[detail.ID] = time.Now().Add(1 * time.Minute)
				watchdogAlertMu.Unlock()
			}
		}
	}
}

func (s *Server) watchdogHasBoundObservation(ctx context.Context, detail *task.TaskDetailResponse) bool {
	attempt := detail.LatestAttempt
	if !task.ReadOnlyObservationAttempt(attempt) {
		return false
	}
	if attempt.Kind == "verification" {
		proof, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &detail.Task, attempt.ID)
		return err == nil && proof != nil
	}
	proof, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &detail.Task, attempt.ID)
	return err == nil && proof != nil
}

func isAutoApplyFailureNote(completeNote string) bool {
	return strings.Contains(completeNote, "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis")
}

// taskHasFailedDeployment reports whether the exact commit for this task
// already has a recorded failed deployment row in projectDeploymentRepo.
// It checks structured deployment state rather than relying solely on prose
// markers in CompleteNote so watchdog auto-deploy never thrash-loops.
func (s *Server) taskHasFailedDeployment(ctx context.Context, detail *task.TaskDetailResponse) bool {
	if s == nil || s.projectDeploymentRepo == nil || detail == nil || detail.ProjectID == "" {
		return false
	}
	candidates := []string{
		strings.TrimSpace(detail.CommitSHA),
		extractNativeReleaseHandoffCommit(detail.Activities),
		extractAppliedCommitSHA(detail.CompleteNote),
	}
	for _, sha := range candidates {
		if !releaseObjectID.MatchString(sha) {
			continue
		}
		depID := fmt.Sprintf("dep_%s", sha[:16])
		if dep, err := s.projectDeploymentRepo.GetByID(ctx, depID); err == nil && dep != nil && dep.ProjectID == detail.ProjectID && dep.Status == db.DeploymentStatusFailed {
			return true
		}
	}
	return false
}

func autoApplyFailureReason(completeNote string) string {
	const marker = "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis"
	idx := strings.Index(completeNote, marker)
	if idx < 0 {
		return "penggabungan otomatis gagal"
	}
	rest := strings.TrimSpace(completeNote[idx+len(marker):])
	if lineEnd := strings.IndexByte(rest, '\n'); lineEnd >= 0 {
		rest = rest[:lineEnd]
	}
	if strings.HasPrefix(rest, "(") {
		depth := 0
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					if inner := strings.TrimSpace(rest[1:i]); inner != "" {
						return inner
					}
					return "penggabungan otomatis gagal"
				}
			}
		}
	}
	rest = strings.TrimSuffix(strings.TrimSpace(rest), ".")
	if rest == "" {
		return "penggabungan otomatis gagal"
	}
	return rest
}

func isAutoApplyMergeConflict(completeNote string) bool {
	if !isAutoApplyFailureNote(completeNote) {
		return false
	}
	lower := strings.ToLower(completeNote)
	return strings.Contains(lower, "merge conflict") ||
		strings.Contains(lower, "retained conflicts") ||
		strings.Contains(lower, "status 405")
}

// continuationPayloadPosted reports whether this exact continuation evidence is
// already in the room. A continuation card points at one attempt and one saved
// assessment, so dedupe is scoped to that attempt: the room renderer already
// dismisses a plan whose AttemptID is not the current one, and such a historical
// card must never suppress the card for the current failure. Otherwise a task
// that fails again after an earlier card was posted can never tell the owner it
// is blocked, and the room resolves nothing. The attempt-less external
// notification dedupes on identical text because it carries no attempt id.
func continuationPayloadPosted(messages []db.ProjectMessage, content, attemptID, taskPath string, cutoff time.Time) bool {
	for _, m := range messages {
		if m.AuthorType != "agent" {
			continue
		}
		if content != "" && m.Content == content {
			return true
		}
		if attemptID != "" && strings.Contains(m.Content, attemptID) &&
			(strings.Contains(m.Content, "```cuan-approval") || strings.Contains(m.Content, "Tandai Tuntas")) {
			return true
		}
		if attemptID == "" && taskPath != "" && strings.Contains(m.Content, taskPath) &&
			!strings.Contains(m.Content, "```cuan-approval") && (cutoff.IsZero() || !m.CreatedAt.Before(cutoff)) {
			return true
		}
	}
	return false
}

func (s *Server) postContinuationActionCard(ctx context.Context, detail *task.TaskDetailResponse, requestID string, assessment inboxReviewEvaluation) {
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, detail.SourceRoomID)
	if err != nil {
		log.Printf("[Watchdog AI Orchestrator] Failed to read room %s before posting continuation card for task %s: %v", detail.SourceRoomID, detail.ID, err)
		attemptID := ""
		if detail.LatestAttempt != nil {
			attemptID = detail.LatestAttempt.ID
		}
		s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "card_list_messages_error:"+err.Error())
		return
	}
	// attemptID scopes an executable card to the exact evidence it re-runs. A
	// notification or question is scoped by taskPath + latest attempt cutoff so
	// coordinator rewordings on the same blocked attempt do not spam the room,
	// and later unrelated user messages (such as approving another task) never
	// resurrect a stale blocker from an earlier task.
	attemptID := ""
	var cutoff time.Time
	if detail.LatestAttempt != nil {
		attemptID = detail.LatestAttempt.ID
		if detail.LatestAttempt.FinishedAt != nil && !detail.LatestAttempt.FinishedAt.IsZero() {
			cutoff = *detail.LatestAttempt.FinishedAt
		} else if !detail.LatestAttempt.CreatedAt.IsZero() {
			cutoff = detail.LatestAttempt.CreatedAt
		}
	}
	taskPath := taskWebPath(detail.ProjectID, detail.ID)
	post := func(content, dedupeAttemptID, kind string) {
		if continuationPayloadPosted(messages, content, dedupeAttemptID, taskPath, cutoff) {
			s.recordWatchdogDiagnostic(ctx, detail.ID, dedupeAttemptID, "card_suppressed_duplicate:"+kind)
			return
		}
		msg := &db.ProjectMessage{
			ID:         db.GenerateUUID(),
			RoomID:     detail.SourceRoomID,
			AuthorType: "agent",
			AuthorID:   detail.AssignedAgent,
			AuthorName: "Cuan",
			Content:    content,
			CreatedAt:  time.Now().UTC(),
			UpdatedAt:  time.Now().UTC(),
		}
		if msg.AuthorID == "" {
			msg.AuthorID = "agent_cuan"
		}
		populateMessagePromptChoices(msg)
		if err := s.projectStudioRepo.CreateMessage(ctx, msg); err != nil {
			// A swallowed write failure here is indistinguishable from a
			// posted card: the watchdog believes the owner was told while
			// the room stays silent. Log it so the failure is diagnosable.
			log.Printf("[Watchdog AI Orchestrator] Failed to post %s for task %s to room %s: %v", kind, detail.ID, detail.SourceRoomID, err)
			s.recordWatchdogDiagnostic(ctx, detail.ID, dedupeAttemptID, "card_create_error:"+kind+":"+err.Error())
		} else {
			log.Printf("[Watchdog AI Orchestrator] Posted %s for task %s to room %s", kind, detail.ID, detail.SourceRoomID)
			s.publishInbox(detail.SourceRoomID)
		}
	}

	finding := strings.TrimSpace(assessment.Finding)
	if finding == "" {
		finding = strings.TrimSpace(assessment.Explanation)
	}
	if finding == "" {
		finding = "Pekerjaan memerlukan keputusan Anda untuk melanjutkan."
	}

	// 1. If blocked by external work (e.g. cuan-landing without VPS deployment, GitHub PR merge needed),
	// never fabricate a cuan-approval card because external actions cannot be performed by the local code runner.
	// Only state that code is ready on GitHub/repository when verified work or a commit exists; when blocked
	// before producing verified deliverables, report the blocker honestly without suggesting completion.
	if assessment.RemainingWork == "external" {
		hasPreparedResult := assessment.Decision != "blocked" && (strings.TrimSpace(detail.CommitSHA) != "" || assessment.SourceReview == "pass")
		if hasPreparedResult {
			content := fmt.Sprintf("%s\n\nPerubahan kode telah siap di GitHub/repositori. Anda dapat menandai tugas ini selesai jika deployment dilakukan terpisah, atau memeriksa konfigurasi deployment proyek:\n\n• [Tandai Tuntas](%s)\n• [Pengaturan Proyek](/projects/%s/settings)",
				finding, taskWebPath(detail.ProjectID, detail.ID), detail.ProjectID)
			post(content, "", "external blocker notification")
			return
		}
		explanation := strings.TrimSpace(assessment.Explanation)
		content := finding
		if explanation != "" && explanation != finding {
			content += "\n\n" + explanation
		}
		if detail.ProjectID != "" {
			content += fmt.Sprintf("\n\n• [Pengaturan Proyek](/projects/%s/settings)\n• [View work](%s)", detail.ProjectID, taskWebPath(detail.ProjectID, detail.ID))
		} else {
			content += fmt.Sprintf("\n\n[View work](%s)", taskWebPath(detail.ProjectID, detail.ID))
		}
		content += s.formatTaskNextOptionsFence(ctx, detail.ProjectID, detail.ID, assessment.NextOptions, assessment.ResponseLanguage)
		post(content, "", "external blocker notification")
		return
	}

	// 2. A blocked verdict is a question, never an execution request. It records
	// a business decision or external access only the owner can supply. Turning
	// its explanation into a synthetic revision made the card executable: one tap
	// re-ran the whole task with the question as its prompt and spent a full
	// attempt without any new information (production: a demo-hosting question
	// re-ran an hour of investigation). Ask the question and let the answer
	// arrive as the revision of a real continuation.
	if assessment.Decision != "revise" {
		explanation := strings.TrimSpace(assessment.Explanation)
		if explanation == "" || explanation == finding {
			explanation = ""
		}
		content := finding
		if explanation != "" {
			content += "\n\n" + explanation
		}
		if assessment.RemainingWork == "publication" && detail.ProjectID != "" {
			content += fmt.Sprintf("\n\nUntuk menyelesaikan bagian rilis, atur target publikasi di [Pengaturan Proyek](/projects/%s/settings) atau balas di sini dengan keputusan Anda.", detail.ProjectID)
		}
		content += fmt.Sprintf("\n\n[View work](%s)", taskWebPath(detail.ProjectID, detail.ID))
		content += s.formatTaskNextOptionsFence(ctx, detail.ProjectID, detail.ID, assessment.NextOptions, assessment.ResponseLanguage)
		post(content, "", "owner decision request")
		return
	}

	// 3. If publication already carries auto-apply failure evidence and the task
	// already allows publication (allow_push/allow_deploy), do not emit a
	// misleading "Perlu persetujuan — Lanjutkan publikasi" card asking the
	// Owner to re-approve what they already approved. Surface the actual
	// auto-apply blocker honestly instead.
	if pol := executionpolicy.FromInstructions(detail.Instructions); assessment.RemainingWork == "publication" && isAutoApplyFailureNote(detail.CompleteNote) && !s.hasActiveManagedReleaseClaim(ctx, detail) && !pol.DenyPush && !pol.DenyDeploy {
		reason := autoApplyFailureReason(detail.CompleteNote)
		content := fmt.Sprintf("Perubahan sudah selesai dan lulus pemeriksaan, tetapi penggabungan otomatis ke sistem live tertahan: %s.\n\nHasil pekerjaan tetap tersimpan aman. Anda tidak perlu menyetujui ulang — periksa status repositori lalu coba terapkan kembali.", reason)
		if detail.ProjectID != "" {
			content += fmt.Sprintf("\n\n• [View work](%s)\n• [Pengaturan Proyek](/projects/%s/settings)", taskWebPath(detail.ProjectID, detail.ID), detail.ProjectID)
		} else {
			content += fmt.Sprintf("\n\n[View work](%s)", taskWebPath(detail.ProjectID, detail.ID))
		}
		post(content, "", "auto-apply blocker notification")
		return
	}

	// 4. Internal work with a concrete revision: never spam the PO chat room
	// with a "perlu izin" card OR a "no action needed / internal issue" notice.
	// In a real team, internal retries/checks stay between SM and Dev; only
	// genuine PO decisions, missing access, or external prerequisites belong
	// in the PO's conversation.
	finding = enrichGenericPublicationGap(finding, detail)
	pol := executionpolicy.FromInstructions(detail.Instructions)
	alreadyAuthorizedPublication := assessment.RemainingWork == "publication" && !pol.DenyPush && !pol.DenyDeploy && !s.hasActiveManagedReleaseClaim(ctx, detail)
	if shouldSuppressInternalReviseNotice(detail, assessment, alreadyAuthorizedPublication) {
		log.Printf("[Watchdog] Suppressing internal revise notice from PO room task=%s attempt=%s remaining=%s: %s", detail.ID, attemptID, assessment.RemainingWork, finding)
		s.recordWatchdogDiagnostic(ctx, detail.ID, attemptID, "internal_revise_suppressed")
		return
	}
	if reason := stoppedLaunchPOExplanation(detail); reason != "" {
		finding = strings.TrimSpace(finding + "\n\n" + reason)
	}
	planBlock := continuationPlan(detail, requestID, assessment)
	var content string
	if planBlock != "" {
		content = fmt.Sprintf("%s\n\nUntuk melanjutkan perbaikan, silakan konfirmasi melalui tombol di bawah:%s\n\n[View work](%s)", finding, planBlock, taskWebPath(detail.ProjectID, detail.ID))
	} else {
		content = fmt.Sprintf("%s\n\n[View work](%s)", finding, taskWebPath(detail.ProjectID, detail.ID))
	}
	post(content, attemptID, "1-click continuation action card")
}

func shouldSuppressInternalReviseNotice(detail *task.TaskDetailResponse, assessment inboxReviewEvaluation, alreadyAuthorizedPublication bool) bool {
	if detail != nil && detail.Launch != nil && detail.Launch.State == "stopped" && strings.TrimSpace(detail.Launch.SafeError) != "" {
		return false
	}
	return assessment.Decision == "revise" &&
		(assessment.RemainingWork == "verification" || assessment.RemainingWork == "implementation" || alreadyAuthorizedPublication) &&
		assessment.ManagerAction != "needs_owner" &&
		assessment.ManagerAction != "wait"
}

func stoppedLaunchPOExplanation(detail *task.TaskDetailResponse) string {
	if detail == nil || detail.Launch == nil || detail.Launch.State != "stopped" {
		return ""
	}
	reason := strings.TrimSpace(detail.Launch.SafeError)
	if reason == "" {
		return ""
	}
	if reason == "The original user authorization is unavailable or cancelled." {
		return "Pekerjaan belum bisa dilanjutkan otomatis karena izin awal tugas ini tidak ditemukan atau sudah dibatalkan."
	}
	return reason
}

