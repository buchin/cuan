package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

// A project such as a custom PHP test runner has no supported native verifier.
// The runner still completes the implementation and records the authoritative
// "no verifier" outcome. That source must reach the independent read-only
// verifier; demanding a project-check summary that can never exist for the
// stack stranded the task in review/blocked with no reachable acceptance path.
func TestVerificationFollowupAdmitsSourceWithoutSupportedProjectVerifier(t *testing.T) {
	testVerificationFollowupWithoutProjectChecks(t, false)
}

func TestSavedDocumentationReviewStartsIndependentVerification(t *testing.T) {
	testVerificationFollowupWithoutProjectChecks(t, true)
}

func testVerificationFollowupWithoutProjectChecks(t *testing.T, documentation bool) {
	t.Helper()
	s, d, q := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	store := s.taskSvc.Store()

	row, err := store.GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.ExecutionCategory = task.ExecutionCategoryCode
	row.Status = task.TaskStatusReview
	row.CommitSHA = strings.Repeat("a", 40)
	row.Summary = "Custom PHP runner implementation ready"
	row.CompleteNote = "The project uses php tests/run-tests.php; the runner supports no native target."
	if err = store.UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	for _, event := range []struct{ id, kind, state string }{{"final", "agent_report", "review"}, {"kind", "agent_result_kind", "implementation"}} {
		if err = store.CreateActivity(ctx, &task.TaskActivity{ID: event.id, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: event.kind, NewStatus: event.state, Message: "Actual implementation report", CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	record := task.RunnerVerificationRecord{Summary: task.NoSupportedProjectVerifierSummary}
	if documentation {
		record.Summary = "Markdown-only diff verified: 2 readable nonempty UTF-8 file(s), 0 deletion(s). No code/config changes detected against main. Task-specific content and delivery criteria still require evidence."
		record.Changes = task.NewRunnerChangeRecord(row.CommitSHA, "README.md | 10 +")
		if err := store.CreateActivity(ctx, &task.TaskActivity{
			ID:     "manager-handoff-recovery:" + d.LatestAttempt.ID + ":" + q.RequestID,
			TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: "manager_handoff_recovery",
			Author: "coordinator", Message: q.RequestID, CreatedAt: stamp,
		}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(record)
	if err = store.CreateActivity(ctx, &task.TaskActivity{ID: "verification:" + d.LatestAttempt.ID, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: stamp}); err != nil {
		t.Fatal(err)
	}
	// Keep the project lane busy so admission proves a durable queued intent
	// rather than depending on a runnable agent in the fixture.
	if err = store.CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}
	d, err = s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.ProjectChecksPassed(d) {
		t.Fatal("no-verifier source claimed passing project checks")
	}
	if !task.VerificationSourceSettled(d) || task.ProjectVerificationUnavailable(d) == documentation {
		t.Fatal("authoritative no-verifier outcome was not recognized as settled")
	}
	assessment := inboxReviewEvaluation{Decision: "revise", Finding: "Independent verification remains.", RemainingWork: "verification", Explanation: "The source needs a separate read-only verification.", Revision: "Run the project's own test script in a separate read-only session and report observed evidence."}
	saved, err := s.saveReviewAssessment(ctx, d, q, assessment)
	if err != nil {
		t.Fatal(err)
	}
	if documentation {
		repo := s.projectStudioRepo.(db.InboxRequestRepository)
		requests, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
		if err != nil {
			t.Fatal(err)
		}
		var origin db.InboxRequest
		for _, req := range requests {
			if req.MessageID == d.SourceMessageID {
				origin = req
				break
			}
		}
		if !s.recoverManagerVerificationHandoff(ctx, d, origin, requests) {
			t.Fatal("saved documentation review did not recover automatically")
		}
		after, err := repo.ListInboxRequests(ctx, d.SourceRoomID)
		if err != nil || len(requests) != len(after) {
			t.Fatal("recovery created another provider review", err)
		}
	} else if notice, ok := s.startVerificationFollowup(ctx, q, d, saved); !ok {
		t.Fatalf("no-verifier source stranded independent verification: %s", notice)
	}
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, task.VerificationRequestID(d.ID, d.CommitSHA, d.LatestAttempt.ID)))
	if err != nil || launch == nil {
		t.Fatal("missing exact-source verification launch", err)
	}
	if launch.State != "queued" && launch.State != "claimed" && launch.State != "started" {
		t.Fatalf("verification intent was not admitted: %s", launch.State)
	}
	proof, err := task.VerificationIntentForLaunch(&d.Task, launch)
	if err != nil || proof == nil || !proof.IsolatedWorkspace || proof.SourceAttemptID != d.LatestAttempt.ID || proof.SourceCommit != d.CommitSHA {
		t.Fatal("source identity or isolation changed", err, proof)
	}
	limits := executionpolicy.FromInstructions(launch.Revision)
	if !limits.ReadOnlyRepository || !limits.DenyDeploy || !limits.DenyPush {
		t.Fatal("verification granted publication", limits)
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil || after.Status == task.TaskStatusDone || len(after.Attempts) != len(d.Attempts) {
		t.Fatal("admission rewrote history or accepted work", err, after.Status)
	}
}
