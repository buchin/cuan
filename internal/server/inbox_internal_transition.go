package server

import (
	"context"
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
func (s *Server) isInternalReviewTransition(ctx context.Context, q db.InboxRequest) bool {
	if s.taskSvc == nil || s.isCustomerRoom(ctx, q.RoomID) {
		return false
	}
	d := s.inboxReviewedTask(ctx, q)
	if d == nil || d.LatestAttempt == nil {
		return false
	}
	switch d.Status {
	case task.TaskStatusDone, "cancelled", "canceled":
		return false
	}
	assessment, found := reviewAssessment(d, q.RequestID)
	if !found {
		assessment, found = reviewAssessment(d, "")
	}
	if !found {
		return false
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
	_ = s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           id,
		TaskID:       d.ID,
		AttemptID:    &d.LatestAttempt.ID,
		ActivityType: internalReviewTransitionActivity,
		Author:       "coordinator",
		Message:      message,
		CreatedAt:    time.Now().UTC(),
	})
}
