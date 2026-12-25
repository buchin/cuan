package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// A reviewer that verified the source but saw failing native checks answers
// source_review=pass with decision=revise. The contract reserves that shape for
// pending publication, so validation discarded the whole review and three
// consecutive attempts failed on the format rule instead of acting on the real
// check failure. Parse must normalise the source verdict first.
func TestParseReviewAcceptsVerifiedSourceWithFailedNativeChecks(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	now := time.Now().UTC()
	current := *d.LatestAttempt
	current.ID = "native-check-failed-attempt"
	current.Status = task.AttemptStatusFailed
	current.RunnerID = "fixture-runner"
	current.ExitCode = new(int)
	current.FinishedAt = &now
	current.CreatedAt = now
	current.ErrorMessage = "Project verification failed"
	d.LatestAttempt = &current
	if err := s.taskSvc.Store().CreateAttempt(ctx, &current); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: "Project verification: test.sh --fast (exit 1)\n# fail 4"})
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "verification:" + current.ID, TaskID: d.ID, AttemptID: &current.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: current.RunnerID, Message: string(raw), CreatedAt: now.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: "native-check-report", TaskID: d.ID, AttemptID: &current.ID, ActivityType: "agent_report", NewStatus: task.TaskStatusReview, Message: "Source verified; native project checks failed.", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if nativeProjectCheckFailure(fresh) == "" {
		t.Fatal("fixture did not establish a failed native check")
	}

	reply := `{"decision":"revise","source_review":"pass","finding":"Source verified; checks failed.","remaining_work":"implementation","explanation":"Source is correct but the project checks fail.","revision":"Fix the failing checks.","visual_inspection":""}`
	if _, err := parseInboxReviewEvaluation(reply); err == nil {
		t.Fatal("without task state the contradictory shape should still be rejected")
	}
	decision, err := parseInboxReviewEvaluationFor(fresh, reply)
	if err != nil {
		t.Fatalf("verified source with failed native checks was rejected: %v", err)
	}
	if decision.SourceReview != "not_checked" || decision.Decision != "revise" {
		t.Fatalf("expected source verdict normalised with revise preserved, got %+v", decision)
	}
}

func prerequisiteReviewFixture(t *testing.T) (*Server, *task.TaskDetailResponse) {
	t.Helper()
	s, d, _ := stalledReviewFixture(t, "completed")
	projects := project.NewMemoryStore()
	if err := projects.CreateProject(context.Background(), &project.Project{ID: d.ProjectID, Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	s.projectSvc = project.NewService(projects, nil, "", t.TempDir())
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "earlier-one", TaskID: d.ID, Status: task.AttemptStatusFailed, CreatedAt: d.LatestAttempt.CreatedAt.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	current := *d.LatestAttempt
	current.ID = "prerequisite-attempt"
	current.CreatedAt = now
	d.LatestAttempt = &current
	d.LatestAttempt.Status = task.AttemptStatusFailed
	d.LatestAttempt.FinishedAt = &now
	d.LatestAttempt.ErrorMessage = "Registered PHPUnit target or runtime is unavailable outside the private workspace"
	if err := s.taskSvc.Store().CreateAttempt(ctx, d.LatestAttempt); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: ""})
	for _, event := range []*task.TaskActivity{
		{ID: "native-final-report", TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: "agent_report", NewStatus: "review", Message: "Existing findings verified; no implementation changes needed.", CreatedAt: now},
		{ID: "verification:" + d.LatestAttempt.ID, TaskID: d.ID, AttemptID: &d.LatestAttempt.ID, ActivityType: task.ActivityTypeRunnerVerification, Author: d.LatestAttempt.RunnerID, Message: string(raw), CreatedAt: now},
	} {
		if err := s.taskSvc.Store().CreateActivity(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.queueInboxTaskReview(ctx, after)
	return s, after
}

func TestNativePrerequisiteGuardRejectsModelPassBeforeSavingContinuation(t *testing.T) {
	s, d := prerequisiteReviewFixture(t)
	ctx := context.Background()
	requests := reviewRequests(t, s, d.SourceRoomID)
	q := requests[len(requests)-1]
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "busy", ProjectID: d.ProjectID, Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode}); err != nil {
		t.Fatal(err)
	}
	s.applyInboxReviewEvaluation(ctx, q, `{"decision":"pass","finding":"All done","explanation":"Accepted","revision":"","remaining_work":"none","requested_outcome":"completed"}`)
	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved, ok := reviewAssessment(after, q.RequestID)
	if !ok || saved.Decision != "revise" || saved.RequestedOutcome != "unfinished" || saved.ManagerAction != "replan" || saved.ManagerReason == "" || !strings.Contains(saved.Revision, "Composer lock") {
		t.Fatal("stored pass lost native failure", saved)
	}
	launch, err := s.taskSvc.GetLaunch(ctx, task.LaunchID(d.ID, q.RequestID))
	if err != nil || launch == nil || launch.State != "queued" || launch.Revision != saved.Revision || after.Status == task.TaskStatusDone {
		t.Fatal("scoped recovery not persisted", err, launch, after.Status)
	}
	s.applyInboxReviewEvaluation(ctx, q, `{"decision":"pass","finding":"All done","explanation":"Accepted","revision":""}`)
	repeated, _ := s.taskSvc.GetTaskDetail(ctx, d.ID)
	count := 0
	for _, e := range repeated.Activities {
		if e.ActivityType == reviewAssessmentActivity {
			count++
		}
	}
	if count != 1 || repeated.Status == task.TaskStatusDone {
		t.Fatal("retry changed or duplicated native assessment")
	}
}

func TestPrerequisiteGuardRequiresCurrentNativeCompletion(t *testing.T) {
	for _, scenario := range []string{"current", "old report", "wrong runner", "old attempt", "cancelled", "test assertion failure", "succeeded"} {
		t.Run(scenario, func(t *testing.T) {
			_, d := prerequisiteReviewFixture(t)
			for _, e := range d.Activities {
				if scenario == "old report" && e.ID == "native-final-report" {
					other := "older"
					e.AttemptID = &other
				}
				if e.ID == "verification:"+d.LatestAttempt.ID {
					if scenario == "wrong runner" {
						e.Author = "agent"
					}
					if scenario == "old attempt" {
						other := "older"
						e.AttemptID = &other
					}
				}
			}
			switch scenario {
			case "cancelled":
				d.LatestAttempt.CancelRequested = true
			case "test assertion failure":
				d.LatestAttempt.ErrorMessage = "Project verification failed"
			case "succeeded":
				d.LatestAttempt.Status = task.AttemptStatusSucceeded
			}
			decision := inboxReviewEvaluation{Decision: "pass", RemainingWork: "none"}
			got := requireNativePrerequisiteReview(d, decision)
			if (got.Decision == "revise") != (scenario == "current") {
				t.Fatal("untrusted state became prerequisite continuation", got)
			}
		})
	}
}

func TestPrerequisitePolicyRefreshesOnlyAffectedReviewDigest(t *testing.T) {
	_, d := prerequisiteReviewFixture(t)
	current := inboxReviewEvidenceDigest(d)
	d.LatestAttempt.ErrorMessage = "Project verification failed"
	previous := inboxReviewEvidenceDigest(d)
	if current == previous {
		t.Fatal("legacy pass assessment remained current after prerequisite policy change")
	}
	d.LatestAttempt.ErrorMessage = "Another ordinary failure"
	if inboxReviewEvidenceDigest(d) != previous {
		t.Fatal("unaffected failure gained a policy replay")
	}
}

func TestNativeInspectionCheckFailureNormalizesSourceVerdict(t *testing.T) {
	s, d, _ := stalledReviewFixture(t, "completed")
	ctx := context.Background()
	now := time.Now().UTC()
	zero := 0
	attempt := *d.LatestAttempt
	attempt.ID = "att-live-check-failed"
	attempt.Status = task.AttemptStatusFailed
	attempt.RunnerID = "fixture-runner"
	attempt.ExitCode = &zero
	attempt.ErrorMessage = "Live result inspection project checks did not pass"
	attempt.CreatedAt = now
	attempt.FinishedAt = &now
	d.LatestAttempt = &attempt
	if err := s.taskSvc.Store().CreateAttempt(ctx, &attempt); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(task.RunnerVerificationRecord{Summary: "Project verification: test.sh --fast (exit 1)\n# fail 4"})
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           "verification:" + attempt.ID,
		TaskID:       d.ID,
		AttemptID:    &attempt.ID,
		ActivityType: task.ActivityTypeRunnerVerification,
		Author:       attempt.RunnerID,
		Message:      string(raw),
		CreatedAt:    now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if nativeInspectionCheckFailure(fresh) == "" {
		t.Fatal("fixture did not detect failed live inspection project checks")
	}

	reply := `{"decision":"revise","source_review":"pass","finding":"Live inspection verified features, but test.sh failed.","remaining_work":"verification","explanation":"UI OK but test.sh failed.","revision":"Fix scripts/test.sh or re-run checks.","visual_inspection":""}`
	if _, err := parseInboxReviewEvaluation(reply); err == nil {
		t.Fatal("without task state the contradictory shape should still be rejected")
	}
	decision, err := parseInboxReviewEvaluationFor(fresh, reply)
	if err != nil {
		t.Fatalf("failed live inspection project check was rejected by validator: %v", err)
	}
	if decision.SourceReview != "not_checked" || decision.Decision != "revise" || decision.RemainingWork != "verification" {
		t.Fatalf("expected source verdict normalized with verification remaining, got %+v", decision)
	}
}

func TestEmptyWorkspacePrerequisiteReviewBlocksWithoutRevise(t *testing.T) {
	_, d := prerequisiteReviewFixture(t)
	exitCode := 1
	d.LatestAttempt.ExitCode = &exitCode
	d.LatestAttempt.ErrorMessage = "Registered PHPUnit checks cannot run because the project workspace is empty (no repository files present); reconnect or re-clone the project repository before running this task."

	decision := inboxReviewEvaluation{Decision: "pass", RemainingWork: "none"}
	got := requireNativePrerequisiteReview(d, decision)
	if got.Decision != "blocked" {
		t.Fatalf("expected blocked decision for empty workspace, got %q (%+v)", got.Decision, got)
	}
	if got.RemainingWork != "external" {
		t.Fatalf("expected remaining_work=external, got %q", got.RemainingWork)
	}
	if got.Revision != "" {
		t.Fatalf("empty workspace must not trigger a revise continuation, got %q", got.Revision)
	}
}
