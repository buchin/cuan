package server

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

// Ready developer output has one next stage: independent inspection. Preserve
// the native source checks/identity instead of asking a model to choose a role.
func (s *Server) inboxCodeVerificationHandoff(ctx context.Context, q db.InboxRequest) (string, bool) {
	d := s.inboxReviewedTask(ctx, q)
	if d == nil || d.ResultKind != "implementation" || !releaseObjectID.MatchString(d.CommitSHA) || !task.ProjectChecksSettled(d) || !inboxReviewExecutionSucceeded(d) || inboxReportEvidence(d).Provenance != "current_attempt_report" || !s.independentCodeReviewMissing(ctx, d) || db.InboxRetryNeedsReconciliation(q) || isCustomerReplyDelivery(q, d) {
		return "", false
	}
	if changed, err := s.inboxReviewOwnerContextChanged(ctx, q); changed || err != nil {
		return "", false
	}
	live, liveErr := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	verification, verificationErr := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if liveErr != nil || verificationErr != nil || live != nil || verification != nil {
		return "", false
	}
	decision := s.requireIndependentCodeReview(ctx, d, inboxReviewEvaluation{Decision: "pass"})
	raw, err := json.Marshal(decision)
	return string(raw), err == nil && decision.Decision == "revise" && decision.RemainingWork == "verification"
}

const inboxIndependentCodeReviewPolicy = "Independent code execution review: v4"

func (s *Server) independentCodeReviewMissing(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.Status == task.TaskStatusDone || d.ExecutionCategory != task.ExecutionCategoryCode ||
		executionpolicy.FromInstructions(d.Instructions).ReadOnlyRepository || task.IsAccountOutcome(&d.Task) || s.accountOutcomeIndependentlyVerified(ctx, d) ||
		s.verificationReviewContext(ctx, d) != nil || s.liveInspectionReviewContext(ctx, d) != nil ||
		s.hasAppliedVerifiedSourceReview(ctx, d) {
		return false
	}
	if d.ProjectID == "" {
		return false
	}
	if s.projectSvc != nil {
		p, err := s.projectSvc.Get(ctx, d.ProjectID)
		if err == nil && p != nil {
			if p.RepoURL == "" && p.LocalPath == "" {
				return false
			}
		} else if d.ProjectID == "default" {
			return false
		}
	} else if d.ProjectID == "default" {
		return false
	}
	// An independent code review exists to check a source change. When the saved
	// native comparison established that the result carries no code change, there
	// is nothing to review, so demanding one strands the task forever with no
	// reachable acceptance path (production: a Daily Ship Log drafting task whose
	// pinned commit had no delta stayed blocked for days). Content-only results are
	// accepted on their report, exactly like other non-code outcomes.
	// Only force a separate read-only verifier session when explicitly requested
	// via required_stages ("verify"), or when native project checks have not
	// settled yet. Ordinary code tasks with settled native checks (or a
	// succeeded native_release whose delivery script already ran tests,
	// migrations, and /healthz) proceed without spawning a redundant verifier.
	if !task.RequiresVerify(d.RequiredStages) &&
		(task.ProjectChecksSettled(d) ||
			(attemptIsReadOnlyObservation(d.LatestAttempt, d.Activities) && hasPassedChecksForCommit(d)) ||
			(d.LatestAttempt != nil && d.LatestAttempt.Kind == "native_release" && d.LatestAttempt.Status == task.AttemptStatusSucceeded)) {
		return false
	}
	if taskHasNoSourceDelta(d) {
		return false
	}
	return true
}

// currentAttemptSupportsVerification reports whether a separate read-only pass
// has something from the *current* attempt to inspect. An assessment may answer
// "verification" whenever it thinks the result is not proven yet, but that word
// is a stage, not a permission: the canonical verifier is admitted against a
// retained source result and refuses to start without one. Honoring
// "verification" for an attempt that failed before producing a result sent the
// coordinator into a launch that could never be admitted, then blocked the task
// and re-asked the manager until its assessment budget ran out (production
// task_294f3162024c: one stalled attempt, three assessments, task blocked, no
// retry of the saved workspace).
//
// A completed result can be verified, and so can a typed verification or
// inspection attempt, which targets an earlier source by design and must keep
// its stage when it is retried.
func (s *Server) currentAttemptSupportsVerification(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	// Admission refuses every source verification without the exact implemented
	// commit. An attempt that died before publishing one has nothing to verify,
	// no matter what its report or the manager claimed.
	if d.CommitSHA == "" {
		return false
	}
	if s.taskSvc == nil || s.taskSvc.Store() == nil {
		return false
	}
	return s.retainedAttemptResult(ctx, d)
}

// retainedAttemptResult reports whether the current attempt produced a
// retained result at all: a typed verification/inspection intent, or a
// recorded implementation result. It deliberately does not require the exact
// commit: a recovered attempt can retain its result in a dirty worktree with
// no commit to verify. That outcome still awaits verification (admission
// refuses it safely), it is not unfinished implementation work to redo.
func (s *Server) retainedAttemptResult(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	if s.taskSvc != nil && s.taskSvc.Store() != nil {
		if intent, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err == nil && intent != nil {
			return true
		}
		if inspection, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID); err == nil && inspection != nil {
			return true
		}
	}
	// A retained result is verifiable even if the process failed afterwards, as
	// long as this exact attempt recorded an implementation result.
	return d.ResultKind == "implementation" || inboxReviewExecutionSucceeded(d)
}

// requireVerifiableStage keeps a saved "verification" decision executable. The
// stage names work that is still outstanding; it is not permission to launch a
// verifier. When the attempt to review produced no retained result, nothing can
// be verified, so the honest remaining work is to continue the task itself. Its
// saved revision stays the execution authority - a read-only task still runs
// read-only because its policy, not this label, decides the lane.
//
// Left alone, the unsupported stage was honoured anyway: the coordinator tried a
// verifier launch that admission permanently refuses, blocked the task, then
// re-asked the manager until its assessment budget was spent (production
// task_294f3162024c: one stalled attempt, three identical assessments, blocked
// with no retry of the saved workspace).
func (s *Server) requireVerifiableStage(ctx context.Context, d *task.TaskDetailResponse, decision inboxReviewEvaluation) inboxReviewEvaluation {
	if decision.Decision != "revise" || decision.RemainingWork != "verification" {
		return decision
	}
	// "verification" also names a read-only account/artifact observation whose
	// lane is chosen elsewhere. Only the independent code verifier requires a
	// retained implementation result, and only it can deadlock on a missing one.
	if !s.independentCodeReviewMissing(ctx, d) {
		return decision
	}
	// Only an attempt with no retained result is unfinished implementation
	// work. A retained result without an exact commit (e.g. preserved pending
	// Git work after process-loss recovery) keeps the verification stage:
	// verifier admission refuses it and the task blocks for a manager
	// assessment, instead of launching a writable attempt that carries the
	// verifier revision without verifier limits.
	if s.retainedAttemptResult(ctx, d) {
		return decision
	}
	decision.RemainingWork = "implementation"
	return decision
}

// noSourceDeltaReport is the phrase the runner writes into diff_summary when its
// native comparison finds the task's result carries no code change. Reading the
// recorded comparison keeps this decision independent of whether the commit is
// fetched locally (it often is not, and an unfetchable commit must never be
// mistaken for "no change").
const noSourceDeltaReport = "no code changes relative to the execution baseline"

func taskHasNoSourceDelta(d *task.TaskDetailResponse) bool {
	if d == nil {
		return false
	}
	return strings.Contains(strings.ToLower(d.DiffSummary), noSourceDeltaReport)
}

// hasAppliedVerifiedSourceReview recognizes when Cuan One-Click Auto-Apply has already
// squash-merged a verified PR. The merge commit is recorded in the completion
// note and legitimately differs from the pre-merge PR head commit recorded on
// the verifier receipt; d.CommitSHA keeps that exact source identity.
func (s *Server) hasAppliedVerifiedSourceReview(ctx context.Context, d *task.TaskDetailResponse) bool {
	if d == nil || s.taskSvc == nil || s.projectSvc == nil || d.ProjectID == "" || !releaseObjectID.MatchString(d.CommitSHA) {
		return false
	}
	appliedSHA := extractAppliedCommitSHA(d.CompleteNote)
	if appliedSHA == "" {
		return false
	}
	p, err := s.projectSvc.Get(ctx, d.ProjectID)
	if err != nil || p == nil || p.LocalPath == "" || !commitAppliesTask(ctx, p.LocalPath, appliedSHA, d.ID) {
		return false
	}
	for _, act := range d.Activities {
		if act == nil || act.TaskID != d.ID || !strings.HasPrefix(act.ID, "native-source-review:") || act.ActivityType != task.ActivityNativeSourceReview || act.Author != "coordinator" {
			continue
		}
		var receipt task.NativeSourceReview
		if json.Unmarshal([]byte(act.Message), &receipt) != nil || receipt.ReviewAttemptID == "" || !releaseObjectID.MatchString(receipt.SourceCommit) {
			continue
		}
		sourceTask := d.Task
		sourceTask.CommitSHA = receipt.SourceCommit
		if verified, vErr := task.NativeSourceReviewForAttempt(ctx, s.taskSvc.Store(), &sourceTask, receipt.ReviewAttemptID); vErr == nil && verified != nil && verified.SourceCommit == receipt.SourceCommit {
			return true
		}
	}
	return false
}

func (s *Server) requireIndependentCodeReview(ctx context.Context, d *task.TaskDetailResponse, assessment inboxReviewEvaluation) inboxReviewEvaluation {
	// A successful source review and publication observation do not fill a
	// verifier's pending acceptance checklist. Route that gap to the existing
	// read-only outcome inspection before saving a contradictory overall pass.
	if assessment.Decision == "pass" && d != nil && len(s.executionAcceptanceGaps(ctx, d)) > 0 && inboxReportEvidence(d).Provenance == "current_attempt_report" {
		if source, proof := s.verifiedSupplementalSource(ctx, d); source != nil && proof != nil {
			if published := s.inboxReviewPublication(ctx, d); published != nil && published.Verified {
				return inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "verification", Finding: "Pembaruan sudah aktif; bukti pemeriksaan akhir belum lengkap.", Explanation: "Pembaruan sudah aktif. Cuan melengkapi pemeriksaan hasilnya sebelum menutup pekerjaan.", Revision: "Independently inspect the existing running release against every remaining original criterion and report concrete evidence. Native evidence already establishes source verification and publication; do not repeat deployment or implementation, or treat read-only verifier permissions as missing deployment. Preserve original scope, source, configuration and history. Do not mark a criterion complete without observing its requested result.", ManagerAction: "continue", ManagerReason: "Verified source is already published, but the current independent report retains incomplete original acceptance criteria."}
			}
		}
	}
	// Pending acceptance evidence must not send an implemented result back to
	// its author just to claim independent verification. Exact-source native
	// admission still checks the result; only the verifier can establish gaps.
	accountMissing := d != nil && task.IsAccountOutcome(&d.Task) && !s.accountOutcomeIndependentlyVerified(ctx, d)
	// An unclassified revision must never silently become another writable dev
	// attempt. For a natively tested source, inspect it before deciding a fix.
	unclassified := assessment.Decision == "revise" && assessment.RemainingWork == "" && assessment.SourceReview != "revise" && assessment.RequestedOutcome != "needs_input" && assessment.ManagerAction != "wait" && assessment.ManagerAction != "needs_owner" && d != nil && d.ResultKind == "implementation" && task.ProjectChecksSettled(d)
	if (assessment.Decision != "pass" && !unclassified) || !inboxReviewExecutionSucceeded(d) || (!accountMissing && !s.independentCodeReviewMissing(ctx, d)) {
		return assessment
	}
	if accountMissing {
		return inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "verification", Finding: "Hasil akses pelanggan belum diperiksa secara independen.", Explanation: "Akses yang dilaporkan masih perlu diperiksa sebelum dinyatakan selesai.", Revision: "Independently observe the existing account and entitlement using authorized read-only project tools. Preserve all prior effects; do not grant, activate, revoke or update access again. Verify every original criterion and report factual evidence. Do not change source, run unrelated implementation tests or publish.", ManagerAction: "continue", ManagerReason: "Melanjutkan ke sesi pemeriksaan independen atas akses pelanggan sebelum dinyatakan selesai."}
	}
	return inboxReviewEvaluation{
		Decision: "revise", RequestedOutcome: "unfinished", RemainingWork: "verification",
		Finding:       "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.",
		Explanation:   "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.",
		Revision:      "Verify the exact implemented commit in a separate read-only session against every original requirement and saved project instruction. Inspect the actual code and run relevant checks independently; worker claims and previous test output alone are not acceptance. Preserve repository, configuration, refs, commits and production. Report observed evidence and any concrete implementation gap without changing scope.",
		ManagerAction: "continue", ManagerReason: "Melanjutkan ke sesi pemeriksaan independen untuk memastikan hasil perubahan.",
	}
}
