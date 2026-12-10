package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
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
	// Hard cap: autonomous attempts must not exceed attempt budget without owner sign-off.
	// Independent inspection and verification handoffs validate their own source correction invariants.
	if intent == nil && verification == nil && taskRevisionAttemptCount(d) >= 4 {
		return false
	}
	saved, found := reviewAssessment(d, q.RequestID)
	if !found || saved.Decision != "revise" || saved.RemainingWork == "external" || saved.RequestedOutcome == "needs_input" || saved.ManagerReason == "" || !matchesManagerRevision(saved, revision) || (saved.ManagerAction != "continue" && saved.ManagerAction != "replan") {
		return false
	}
	// Repeating the same saved instruction for different failed executions is
	// not a new strategy. Return it to the coordinator, never to an approval form.
	normalized := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), " ")) }
	repeats := 0
	revisionAttempts := 0
	seen := map[string]bool{}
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
		if old.Assessment.Decision == "revise" {
			revisionAttempts++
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
		if normalized(old.Assessment.Revision) == normalized(saved.Revision) || (sameFinding && sameRemaining) || samePrefix {
			repeats++
		}
		if repeats >= 2 || revisionAttempts >= 3 {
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
