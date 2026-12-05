package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/task"
)

// A project such as a custom PHP test runner has no supported native verifier.
// The runner still completes the implementation and records the authoritative
// "no verifier" outcome. That source must reach the independent read-only
// verifier; demanding a project-check summary that can never exist for the
// stack stranded the task in review/blocked with no reachable acceptance path.
func TestVerificationFollowupAdmitsSourceWithoutSupportedProjectVerifier(t *testing.T) {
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
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: task.NoSupportedProjectVerifierSummary})
	if err = store.CreateActivity(ctx, &task.TaskActivity{ID: "source-checks", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: stamp}); err != nil {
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
	if !task.ProjectVerificationUnavailable(d) || !task.VerificationSourceSettled(d) {
		t.Fatal("authoritative no-verifier outcome was not recognized as settled")
	}
	assessment := inboxReviewEvaluation{Decision: "revise", Finding: "Independent verification remains.", RemainingWork: "verification", Explanation: "The source needs a separate read-only verification.", Revision: "Run the project's own test script in a separate read-only session and report observed evidence."}
	saved, err := s.saveReviewAssessment(ctx, d, q, assessment)
	if err != nil {
		t.Fatal(err)
	}
	notice, ok := s.startVerificationFollowup(ctx, q, d, saved)
	if !ok {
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
