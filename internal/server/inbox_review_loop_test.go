package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

// A succeeded attempt that already has a current assessment must not be reviewed
// again just because the task is still in review. Production minted four to six
// assessments for one attempt+digest at ~60s intervals; each was a full provider
// turn over identical evidence and could not change acceptance.
func TestSettledSucceededReviewDoesNotRepeatProviderEvaluation(t *testing.T) {
	s, d, origin := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "current-final", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: "agent_report", NewStatus: task.TaskStatusReview, Message: "Current attempt report", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	key := "task-review:" + d.LatestAttempt.ID
	base, err := s.projectStudioRepo.GetMessageByID(ctx, delegationMessageID(key+":input"))
	if err != nil {
		t.Fatal(err)
	}
	// Current-format review: every policy was already applied to this evidence.
	base.Content = "Review [/tasks/" + d.ID + "]\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\n" + strings.Join([]string{
		inboxReportProvenancePolicy, inboxReviewAssessmentPolicy, inboxVerifierCorrectionPolicy,
		inboxSourceReviewPolicy, inboxVerificationReviewPolicy, inboxVisualReviewPolicy,
		inboxOperationalReviewPolicy, inboxPublicationReviewPolicy, inboxOwnershipPolicy,
		inboxReviewProviderPolicy,
	}, "\n")
	if err := s.projectStudioRepo.UpdateMessage(ctx, base); err != nil {
		t.Fatal(err)
	}
	review := origin
	review.RequestID = delegationMessageID(key)
	review.MessageID = delegationMessageID(key + ":input")
	review.ReplyID = delegationMessageID(key + ":reply")
	if _, err := s.saveReviewAssessment(ctx, d, review, inboxReviewEvaluation{Decision: "revise", RemainingWork: "verification", Explanation: "Evidence already judged.", Revision: "Re-run the checks."}); err != nil {
		t.Fatal(err)
	}
	if _, found := reviewAssessment(d, ""); !found {
		t.Fatal("fixture did not store a current assessment")
	}

	for i := 0; i < 3; i++ {
		s.queueInboxTaskReview(ctx, d)
	}
	for _, suffix := range []string{":evaluation:", ":evaluation-v2:", ":evaluation-v3:"} {
		repeated := delegationMessageID(key + suffix + inboxReviewEvidenceDigest(d))
		for _, q := range reviewRequests(t, s, origin.RoomID) {
			if q.RequestID == repeated {
				t.Fatalf("identical evidence queued another provider review %q", suffix)
			}
		}
	}
}
