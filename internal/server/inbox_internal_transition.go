package server

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// Internal verification and retry transitions (a separate verification session
// pending, an additional verification being prepared, a stuck assessment) are
// orchestration state, not the owner's work result. They belong in the task
// activity history only. Publishing them as Inbox chat replies also made them
// the room's last message and a push notification, which is the reported defect.
const internalReviewTransitionActivity = "coordinator_review_transition"

// isInternalReviewTransition reports whether the current review request resolves
// to an internal orchestration transition rather than a user-facing outcome.
// The classification is derived from the saved structured assessment, never from
// the message wording, so a completion report, an initial queue notice or a real
// decision request is never mistaken for internal progress.
// reviewTaskByLink resolves the task named by a system review message even
// when the request no longer binds to the current latest attempt. Applying a
// verdict launches the next attempt immediately, so by the time the lifecycle
// classifies the outgoing reply the latest attempt has already advanced.
func (s *Server) reviewTaskByLink(ctx context.Context, q db.InboxRequest) *task.TaskDetailResponse {
	if s.taskSvc == nil || s.projectStudioRepo == nil {
		return nil
	}
	m, err := s.projectStudioRepo.GetMessageByID(ctx, q.MessageID)
	if err != nil || m == nil || m.RoomID != q.RoomID || m.AuthorType != "system" || m.AuthorID != "cuan_work_review" {
		return nil
	}
	for _, match := range inboxReviewTaskLink.FindAllStringSubmatch(m.Content, -1) {
		if d, err := s.taskSvc.GetTaskDetail(ctx, match[1]); err == nil && d != nil {
			return d
		}
	}
	return nil
}

// reviewAssessmentByRequestID finds the verdict saved for this exact review
// request on the task, regardless of which attempt is latest now. The request
// id is the binding: it is unique to the review that produced the reply being
// classified, unlike the current attempt or evidence digest, both of which
// move on as soon as the verdict launches its continuation.
func reviewAssessmentByRequestID(d *task.TaskDetailResponse, requestID string) (inboxReviewEvaluation, bool) {
	if d == nil || requestID == "" {
		return inboxReviewEvaluation{}, false
	}
	var selected *task.TaskActivity
	var assessment inboxReviewEvaluation
	for _, a := range d.Activities {
		if a == nil || a.TaskID != d.ID || a.ActivityType != reviewAssessmentActivity || a.Author != "coordinator" {
			continue
		}
		var record reviewAssessmentRecord
		if json.Unmarshal([]byte(a.Message), &record) != nil || record.RequestID != requestID {
			continue
		}
		raw, _ := json.Marshal(record.Assessment)
		if parsed, err := parseInboxReviewEvaluation(string(raw)); err == nil {
			if selected == nil || a.CreatedAt.After(selected.CreatedAt) || (a.CreatedAt.Equal(selected.CreatedAt) && a.ID > selected.ID) {
				selected, assessment = a, parsed
			}
		}
	}
	return assessment, selected != nil
}

// isFailedReviewLaunchNotice reports whether the review reply indicates that a
// continuation or retry could not be launched. Such failures must stay visible
// in Inbox instead of being silently recorded as an internal transition.
func isFailedReviewLaunchNotice(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return strings.Contains(lower, "could not start the work") ||
		strings.Contains(lower, "no new execution was started")
}

func (s *Server) isInternalReviewTransition(ctx context.Context, q db.InboxRequest) bool {
	if s.taskSvc == nil || s.isCustomerRoom(ctx, q.RoomID) {
		return false
	}
	d := s.inboxReviewedTask(ctx, q)
	bound := d != nil
	if d == nil {
		d = s.reviewTaskByLink(ctx, q)
	}
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	switch d.Status {
	case task.TaskStatusDone, task.TaskStatusBlocked, "cancelled", "canceled":
		return false
	}
	assessment, found := reviewAssessmentByRequestID(d, q.RequestID)
	if !found {
		assessment, found = reviewAssessment(d, q.RequestID)
	}
	if !found {
		assessment, found = reviewAssessment(d, "")
	}
	if !found {
		// A review request that no longer binds to the current attempt is
		// stale: applying it can only produce the generic "being reviewed"
		// fallback, and the watchdog owns a fresh review of the current
		// attempt. Never publish that fallback as a chat bubble.
		return !bound
	}
	// A passing review carries the user-facing completion report. A needs_input
	// or needs_owner decision carries a genuine request for the owner. Both must
	// still reach the chat bubble, the Inbox preview and push notifications.
	if assessment.Decision == "pass" {
		return false
	}
	if assessment.RequestedOutcome == "needs_input" || assessment.ManagerAction == "needs_owner" {
		return false
	}
	// Never swallow an explanation unless an active attempt is actually running
	// or queued to continue the work.
	if d.LatestAttempt.Status != task.AttemptStatusRunning && d.LatestAttempt.Status != task.AttemptStatusQueued {
		return false
	}
	// Retrying verification or handing the result back for another internal
	// implementation pass are coordinator continuation, not a request to the
	// owner. Publication notices carry their own plain-language limitation and
	// stay visible, as do unclassified revisions the owner may need to act on.
	switch assessment.RemainingWork {
	case "verification", "implementation":
		return true
	}
	return false
}

// recordInternalReviewTransition keeps the transition text in the task activity
// history, where the owner can still audit the verification/retry cycle, without
// creating an Inbox chat message. The receipt is written once per request.
func (s *Server) recordInternalReviewTransition(ctx context.Context, q db.InboxRequest, text string) {
	message := strings.TrimSpace(text)
	if s.taskSvc == nil || message == "" {
		return
	}
	d := s.inboxReviewedTask(ctx, q)
	if d == nil || d.LatestAttempt == nil {
		return
	}
	id := taskActivityID("review-transition", d.ID, d.LatestAttempt.ID, q.RequestID)
	for _, a := range d.Activities {
		if a != nil && a.ID == id {
			return
		}
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           id,
		TaskID:       d.ID,
		AttemptID:    &d.LatestAttempt.ID,
		ActivityType: internalReviewTransitionActivity,
		Author:       "coordinator",
		Message:      message,
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		log.Printf("[internal-transition] task=%s attempt=%s create activity failed: %v", d.ID, d.LatestAttempt.ID, err)
	}
}
