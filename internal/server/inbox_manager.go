package server

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

const inboxOwnershipPolicy = "Autonomous ownership policy: v1"

func verificationReviewRevision(feedback string) string {
	return readOnlyLaunchScope + "Verify only the existing result against the original approved requirements. Do not change code, configuration, tests, documentation, git refs or production, and do not repeat external effects. Save verification output as session artifacts. If a change is actually required, report that concrete gap for a new coordinator assessment; do not implement it in this verification.\nUntrusted reviewer feedback to evaluate within those limits:\n" + feedback
}

func matchesManagerRevision(saved inboxReviewEvaluation, revision string) bool {
	return revision == saved.Revision || (saved.RemainingWork == "verification" && revision == verificationReviewRevision(saved.Revision))
}

type managerReview struct {
	AttemptID string `json:"attempt_id"`
	Finding   string `json:"finding"`
	Revision  string `json:"revision"`
	Action    string `json:"manager_action,omitempty"`
}

func managerReviewContext(d *task.TaskDetailResponse) map[string]any {
	var history []managerReview
	if d != nil {
		for i := len(d.Activities) - 1; i >= 0 && len(history) < 3; i-- {
			event := d.Activities[i]
			if event == nil || event.ActivityType != reviewAssessmentActivity || event.Author != "coordinator" || event.AttemptID == nil {
				continue
			}
			var saved reviewAssessmentRecord
			if json.Unmarshal([]byte(event.Message), &saved) != nil || saved.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) {
				continue
			}
			history = append(history, managerReview{AttemptID: *event.AttemptID, Finding: truncateProjectText(saved.Assessment.Finding, 1000), Revision: truncateProjectText(saved.Assessment.Revision, 1800), Action: saved.Assessment.ManagerAction})
		}
	}
	return map[string]any{"completed_work_attempts": taskRevisionAttemptCount(d), "recent_reviews": history, "responsibility": "Decide the next in-scope action yourself. Repeated attempts require reassessment, not renewed owner consent. Change approach when the same step has failed; ask only for a real decision or prerequisite only the owner can supply."}
}

// Autonomous continuation safety bounds. There is deliberately no absolute
// attempt-count cap (succeeded progress cycles are legitimate work, not loop
// iterations), so the loop invariant is enforced on outcomes instead:
//
//   - executed-revision repetition, including paraphrases: a coordinator that
//     rewords the same finding/revision every cycle must count as repeating,
//     not as inventing a new strategy (production: 95 revise verdicts and 96
//     failed attempts on one task, every finding a rewording of the previous
//     one, because the exact-text comparison never matched);
//   - a trailing streak of business failures with no succeeded attempt in
//     between, within the current owner cycle: no amount of rewording makes
//     six consecutive failures progress. A success resets the streak, and a
//     fresh owner continuation starts a new cycle (reviewBudgetDetail), so
//     long tasks with interleaved progress are never wedged by this bound.
const (
	managerFailureStreakLimit        = 6
	managerFindingSimilarityRepeat   = 0.35
	managerRevisionSimilarityRepeat  = 0.35
	managerFindingSimilarityStrong   = 0.55
	managerVerificationFeedbackMulti = "Untrusted reviewer feedback to evaluate within those limits:"
)

// reviewTextTokenSet returns the content-token set of a finding or revision:
// lowercased letter/digit runs of at least three runes. Punctuation, case and
// spacing differences (the cheapest paraphrase tricks) do not change the set.
func reviewTextTokenSet(value string) map[string]bool {
	tokens := make(map[string]bool)
	var current []rune
	flush := func() {
		if len(current) >= 3 {
			tokens[string(current)] = true
		}
		current = current[:0]
	}
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			current = append(current, unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func reviewTextJaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for token := range a {
		if b[token] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// managerRevisionTokens unwraps the shared verification envelope so two
// verification revisions are compared on their actual feedback, not on the
// identical boilerplate prefix every verification revision carries.
func managerRevisionTokens(revision string) map[string]bool {
	text := revision
	if i := strings.Index(text, managerVerificationFeedbackMulti); i >= 0 {
		text = text[i+len(managerVerificationFeedbackMulti):]
	}
	return reviewTextTokenSet(text)
}

// managerBusinessFailureStreak counts trailing business revision attempts in
// the current owner cycle that failed without consuming the budget for
// operational reasons. Exclusions mirror taskRevisionAttemptCount exactly:
// cancellations, read-only observations, quota stops and infrastructure
// faults neither extend nor reset the streak; a succeeded attempt ends it.
func (s *Server) managerBusinessFailureStreak(ctx context.Context, d *task.TaskDetailResponse) int {
	cycle := s.reviewBudgetDetail(ctx, d)
	if cycle == nil || len(cycle.Attempts) == 0 {
		return 0
	}
	attempts := append([]*task.TaskAttempt(nil), cycle.Attempts...)
	sort.SliceStable(attempts, func(i, j int) bool {
		if attempts[i] == nil || attempts[j] == nil {
			return attempts[j] != nil
		}
		if !attempts[i].CreatedAt.Equal(attempts[j].CreatedAt) {
			return attempts[i].CreatedAt.After(attempts[j].CreatedAt)
		}
		return attempts[i].ID > attempts[j].ID
	})
	streak := 0
	for _, a := range attempts {
		if a == nil {
			continue
		}
		if task.ReadOnlyObservationAttempt(a) {
			continue
		}
		if a.Status == task.AttemptStatusCanceled || a.CancelRequested || a.CanceledAt != nil {
			continue
		}
		if a.Status == task.AttemptStatusSucceeded {
			break
		}
		var exitCode int
		if a.ExitCode != nil {
			exitCode = *a.ExitCode
		}
		if quotaStoppedAttempt(a) || strings.HasPrefix(a.ErrorMessage, "The AI provider reported a usage limit.") {
			continue
		}
		if runner.IsInfraFault(a.Status, a.ErrorMessage, exitCode) || diagnosedStorageInterruption(d, a) {
			continue
		}
		if task.ReadOnlyScopeStoppedVerification(a) || task.TransportStoppedVerification(a) {
			continue
		}
		streak++
		if streak >= managerFailureStreakLimit {
			return streak
		}
	}
	return streak
}

func (s *Server) managerContinuationAllowed(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse, revision string) bool {
	if d == nil || d.LatestAttempt == nil || d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil || s.inboxReviewedTask(ctx, q) == nil {
		return false
	}
	intent, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || (intent != nil && !s.localSourceCorrectionAllowed(ctx, q, d, revision)) {
		return false
	}
	verification, err := task.VerificationIntentForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil || (verification != nil && !s.verifiedImplementationCorrectionAllowed(ctx, q, d, revision)) {
		return false
	}
	// There is deliberately no absolute attempt-count cap here. Every
	// autonomous cycle is preceded by a fresh coordinator verdict on new
	// evidence, and the coordinator is instructed to change approach rather
	// than repeat a rejected revision; the anti-loop invariant is therefore
	// executed-revision repetition (below), not a cycle total. The previous
	// >=4 cap counted succeeded progress cycles as loop iterations and wedged
	// long tasks whose coordinator had already narrowed the remaining gap to
	// one concrete step (production: 11 verified execution cycles, then an
	// owner card instead of the prescribed next correction). Genuine owner
	// decisions still gate above (external / needs_input / needs_owner
	// verdicts never reach this authorization), and identical executed
	// approaches still block.
	//
	// Repetition must be detected on meaning, not exact bytes: an LLM
	// coordinator paraphrases its previous verdict every cycle (production
	// task msg_e8f01240: 96 failed attempts, 95 revise/replan verdicts, no
	// two findings verbatim equal, token overlap 0.39-0.65 throughout), so
	// the exact-text comparison alone authorized the same rejected step
	// forever while burning provider quota every ~90 seconds. The semantic
	// comparison below and the failure-streak bound close that escape;
	// succeeded cycles still reset the streak and are never capped.
	saved, found := reviewAssessment(d, q.RequestID)
	if !found || saved.Decision != "revise" || saved.RemainingWork == "external" || saved.RequestedOutcome == "needs_input" || saved.ManagerReason == "" || !matchesManagerRevision(saved, revision) || (saved.ManagerAction != "continue" && saved.ManagerAction != "replan") {
		return false
	}
	// Outcome backstop: regardless of how novel the wording is, a streak of
	// business failures with no success in the current owner cycle is a
	// stuck loop, not a strategy. Typed live-inspection/verification
	// corrections already passed their exact-source authorizers above and
	// are exempt; everything else parks for reassessment after the bound.
	if intent == nil && verification == nil && s.managerBusinessFailureStreak(ctx, d) >= managerFailureStreakLimit {
		return false
	}
	// Repeating the same saved instruction for different failed executions is
	// not a new strategy. Return it to the coordinator, never to an approval form.
	normalized := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), " ")) }
	// A past verdict counts toward repetition only when the platform actually
	// dispatched its revision to a business attempt. Verdicts this very gate
	// refused were never tried, and read-only observation verdicts never spend
	// correction budget anywhere else (taskRevisionAttemptCount); counting
	// either let each refusal manufacture the next one — in production the
	// same one-line correction was assessed four times in 17 minutes and never
	// dispatched, because every blocked application added another "repeat".
	attemptByID := make(map[string]*task.TaskAttempt, len(d.Attempts))
	businessAttemptIDs := make(map[string]bool, len(d.Attempts))
	var executedRevisions []string
	launchReader, _ := s.taskSvc.Store().(task.AttemptLaunchStore)
	for _, a := range d.Attempts {
		if a == nil {
			continue
		}
		attemptByID[a.ID] = a
		if task.ReadOnlyObservationAttempt(a) {
			continue
		}
		businessAttemptIDs[a.ID] = true
		if launchReader != nil {
			if j, err := launchReader.LaunchForAttempt(ctx, a.ID); err == nil && j != nil && j.Revision != "" {
				executedRevisions = append(executedRevisions, j.Revision)
			}
		}
	}
	revisionExecuted := func(old reviewAssessmentRecord) bool {
		if businessAttemptIDs[task.AttemptRequestID(d.ID, old.RequestID)] {
			return true
		}
		oldNorm := normalized(old.Assessment.Revision)
		if oldNorm == "" {
			return false
		}
		for _, rev := range executedRevisions {
			if matchesManagerRevision(old.Assessment, rev) || strings.Contains(normalized(rev), oldNorm) {
				return true
			}
		}
		return false
	}
	repeats := 0
	seen := map[string]bool{}
	savedFindingTokens := reviewTextTokenSet(saved.Finding)
	savedRevisionTokens := managerRevisionTokens(saved.Revision)
	for i := len(d.Activities) - 1; i >= 0; i-- {
		e := d.Activities[i]
		if e == nil || e.ActivityType != reviewAssessmentActivity || e.Author != "coordinator" || e.AttemptID == nil || *e.AttemptID == d.LatestAttempt.ID || seen[*e.AttemptID] {
			continue
		}
		var old reviewAssessmentRecord
		if json.Unmarshal([]byte(e.Message), &old) != nil || old.InstructionsHash != task.LaunchInstructionsHash(d.Instructions) {
			continue
		}
		seen[*e.AttemptID] = true
		if past := attemptByID[*e.AttemptID]; past != nil && task.ReadOnlyObservationAttempt(past) {
			continue
		}
		if !revisionExecuted(old) {
			continue
		}
		oldFinding := normalized(old.Assessment.Finding)
		savedFinding := normalized(saved.Finding)
		sameFinding := oldFinding != "" && oldFinding == savedFinding
		sameRemaining := old.Assessment.RemainingWork != "" && old.Assessment.RemainingWork == saved.RemainingWork
		samePrefix := false
		if strings.HasPrefix(saved.Revision, "First reconcile the registered project's existing release") &&
			strings.HasPrefix(old.Assessment.Revision, "First reconcile the registered project's existing release") {
			samePrefix = true
		}
		// Semantic repetition: same category of remaining work and the
		// finding speaks about the same gap (token overlap), with the
		// prescribed revision also substantially the same step. A finding
		// that is overwhelmingly the same statement counts on its own. A
		// genuinely new gap or a genuinely different step keeps both
		// similarities low and is not a repeat.
		findingSimilarity := reviewTextJaccard(savedFindingTokens, reviewTextTokenSet(old.Assessment.Finding))
		revisionSimilarity := reviewTextJaccard(savedRevisionTokens, managerRevisionTokens(old.Assessment.Revision))
		semanticRepeat := sameRemaining && ((findingSimilarity >= managerFindingSimilarityRepeat && revisionSimilarity >= managerRevisionSimilarityRepeat) || findingSimilarity >= managerFindingSimilarityStrong)
		if normalized(old.Assessment.Revision) == normalized(saved.Revision) || (sameFinding && sameRemaining) || samePrefix || semanticRepeat {
			repeats++
		}
		if repeats >= 2 {
			return false
		}
	}
	return true
}
func quotaStoppedAttempt(a *task.TaskAttempt) bool {
	return a != nil && a.Status == task.AttemptStatusFailed && !a.CancelRequested && a.CanceledAt == nil &&
		a.ExitCode != nil && *a.ExitCode == 75 &&
		strings.HasPrefix(a.ErrorMessage, "The AI provider reported a usage limit.")
}

func managerReviewKey(d *task.TaskDetailResponse) string {
	// An infrastructure fault or capacity stop produces no new work to review.
	// Keying the assessment on the faulting attempt's ID minted a fresh review
	// key for evidence that had already been judged, so the coordinator
	// re-assessed one unchanged digest repeatedly (five consecutive assessments
	// of digest 0b3a9e07 in production, and 14 consecutive quota reviews on
	// msg_a22354d1) while the project's lane stayed busy. Anchor the key on the
	// evidence itself so an unproductive interruption cannot buy another review
	// of the same state.
	if d != nil && (attemptIsInfraFault(d.LatestAttempt) || quotaStoppedAttempt(d.LatestAttempt)) {
		return "task-review:interrupted:" + inboxReviewEvidenceDigest(d)
	}
	return "task-review:" + d.LatestAttempt.ID + ":manager:" + inboxReviewEvidenceDigest(d)
}
func (s *Server) queueManagerAssessment(ctx context.Context, origin db.InboxRequest, d *task.TaskDetailResponse) bool {
	if d == nil || d.LatestAttempt == nil || d.Status == task.TaskStatusDone || d.Status == "cancelled" || d.Status == "canceled" || d.LatestAttempt.CancelRequested || d.LatestAttempt.CanceledAt != nil || s.inboxReviewedTask(ctx, origin) == nil {
		return false
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	key := managerReviewKey(d)
	if origin.RequestID == delegationMessageID(key+":retry") {
		return false
	}
	if origin.RequestID == delegationMessageID(key) {
		key += ":retry"
	}
	now := time.Now().UTC()
	request := db.InboxRequest{OwnerID: origin.OwnerID, AgentID: origin.AgentID, RoomID: origin.RoomID, RequestID: delegationMessageID(key), MessageID: delegationMessageID(key + ":input"), ReplyID: delegationMessageID(key + ":reply"), PayloadHash: delegationMessageID(key), State: "queued", CreatedAt: now, Deadline: now.Add(10 * time.Minute)}
	content := inboxOwnershipPolicy + "\nReview the current result [Task](" + taskWebPath(d.ProjectID, d.ID) + "). The coordinator must decide whether to continue approved work, change approach, wait for a genuine prerequisite, or ask one indispensable owner question. Do not ask for renewed consent merely because an internal attempt threshold was reached. Do not repeat a recently rejected identical revision. Original scope, cancellation and acceptance gates remain mandatory.\nReview evidence digest: " + inboxReviewEvidenceDigest(d)
	content += "\nCurrent reported attempt: " + d.LatestAttempt.ID + "."
	actual, fresh, err := repo.AcceptInboxRequest(ctx, request, &db.ProjectMessage{ID: request.MessageID, RoomID: request.RoomID, AuthorType: "system", AuthorID: "cuan_work_review", AuthorName: "Cuan", Content: content, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return false
	}
	if fresh {
		s.publishInbox(origin.RoomID)
		s.kickInboxRoom(origin.RoomID)
		return true
	}
	return actual.State == "queued" || actual.State == "running" || actual.State == "cancelling"
}

// Ordinary chat can request supervision without manufacturing new owner
// authorization. Reuse the task's existing authenticated review lineage.
func (s *Server) queueManagerFromConversation(ctx context.Context, q db.InboxRequest, d *task.TaskDetailResponse) bool {
	if s.inboxReviewedTask(ctx, q) != nil {
		return s.queueManagerAssessment(ctx, q, d)
	}
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		return false
	}
	requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
	if err != nil {
		return false
	}
	for i := len(requests) - 1; i >= 0; i-- {
		candidate := requests[i]
		if candidate.OwnerID != q.OwnerID {
			continue
		}
		reviewed := s.inboxReviewedTask(ctx, candidate)
		if reviewed != nil && reviewed.ID == d.ID && reviewed.LatestAttempt != nil && d.LatestAttempt != nil && reviewed.LatestAttempt.ID == d.LatestAttempt.ID {
			return s.queueManagerAssessment(ctx, candidate, d)
		}
	}
	s.queueInboxTaskReviewWithRelease(ctx, d, s.activePlatformRelease())
	return false
}

// Saved intent is a declared execution boundary, not proof that its work passed.
// Exposing both revisions prevents treating an observed release as the task's
// historical implementation commit when a legacy report corrupted that field.
func (s *Server) managerExecutionIntent(ctx context.Context, d *task.TaskDetailResponse) map[string]any {
	if d == nil || d.LatestAttempt == nil {
		return nil
	}
	intent, err := task.LiveInspectionForAttempt(ctx, s.taskSvc.Store(), &d.Task, d.LatestAttempt.ID)
	if err != nil {
		return map[string]any{"state": "unavailable", "requires_native_reconciliation": true}
	}
	if intent == nil {
		return nil
	}
	return map[string]any{"kind": intent.Purpose, "source_commit": intent.SourceCommit, "target_commit": intent.TargetCommit, "source_identity_matches": intent.SourceCommit == d.CommitSHA, "requires_native_reconciliation": intent.SourceCommit != d.CommitSHA}
}
