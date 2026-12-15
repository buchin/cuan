package server

import (
	"context"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// queuedReviewWork prepares a code task whose project lane is busy, so a
// correction launch is durably queued instead of starting a real agent process.
// The fixture is about the assessment's routing decision, not execution.
func queuedReviewWork(t *testing.T, s *Server, d *task.TaskDetailResponse) {
	t.Helper()
	ctx := context.Background()
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{ID: "repo-project", Name: "Repo", RepoURL: "https://example.com/repo.git"}); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{ID: "repo-project-busy", ProjectID: "repo-project", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	row, err := s.taskSvc.Store().GetTask(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.ProjectID = "repo-project"
	row.ExecutionCategory = task.ExecutionCategoryCode
	if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
		t.Fatal(err)
	}
}

// A review may name "verification" for an attempt that produced no retained
// result. That stage is not permission to launch a verifier: admission can never
// pass without the exact implemented commit, so honouring it blocked the task and
// re-asked the manager until its assessment budget was spent (production
// task_294f3162024c: one stalled attempt, three identical assessments, blocked
// with the saved workspace never retried).
//
// The saved revision stays the execution authority; only the stage is corrected.
func TestReviewAssessmentWithoutRetainedResultContinuesWork(t *testing.T) {
	s, d, q := stalledReviewFixture(t, "completed", task.AttemptStatusFailed)
	ctx := context.Background()
	queuedReviewWork(t, s, d)

	revision := "Continue the audit in the saved workspace and report every requested result."
	raw := `{"decision":"revise","finding":"Audit belum menghasilkan bukti.","explanation":"Audit dilanjutkan.","remaining_work":"verification","revision":"` + revision + `"}`
	out := s.applyInboxReviewEvaluation(ctx, q, raw)
	if strings.Contains(out, "sesi pemeriksaan terpisah") {
		t.Fatalf("unsupported verification stage was honoured: %s", out)
	}

	after, err := s.taskSvc.GetTaskDetail(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status == task.TaskStatusBlocked {
		t.Fatalf("task was blocked instead of continuing: %s", out)
	}
	assessment, ok := reviewAssessment(after, q.RequestID)
	if !ok {
		t.Fatal("review assessment was not saved")
	}
	if assessment.RemainingWork != "implementation" || assessment.Revision != revision {
		t.Fatalf("stage should follow the evidence while the revision stays authoritative, got %+v", assessment)
	}
	launch, err := s.taskSvc.LatestLaunch(ctx, d.ID)
	if err != nil || launch == nil || launch.State != "queued" {
		t.Fatalf("expected the saved work to continue, got launch=%v err=%v", launch, err)
	}
	if launch.Revision != revision {
		t.Fatalf("continuation did not use the saved revision: %q", launch.Revision)
	}
}

// A completed result still needs its independent verification stage. Correcting
// unsupported stages must never silently accept, or send, finished work.
func TestVerificationStageRequiresRetainedSource(t *testing.T) {
	s := &Server{taskSvc: task.NewService(task.NewMemoryStore(), nil)}
	ctx := context.Background()
	commit := strings.Repeat("a", 40)
	exitZero := 0
	base := func() *task.TaskDetailResponse {
		return &task.TaskDetailResponse{
			Task:          task.Task{ID: "stage-task", ProjectID: "p", Status: task.TaskStatusReview, ExecutionCategory: task.ExecutionCategoryCode},
			LatestAttempt: &task.TaskAttempt{ID: "stage-attempt", TaskID: "stage-task", Status: task.AttemptStatusSucceeded, ExitCode: &exitZero},
		}
	}
	for _, c := range []struct {
		name   string
		mutate func(*task.TaskDetailResponse)
		want   bool
	}{
		{"succeeded without a commit", func(d *task.TaskDetailResponse) {}, false},
		{"succeeded with a commit", func(d *task.TaskDetailResponse) { d.CommitSHA = commit }, true},
		{"failed after recording an implementation", func(d *task.TaskDetailResponse) {
			d.LatestAttempt.Status = task.AttemptStatusFailed
			d.CommitSHA = commit
			d.ResultKind = "implementation"
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := base()
			c.mutate(d)
			if got := s.currentAttemptSupportsVerification(ctx, d); got != c.want {
				t.Fatalf("currentAttemptSupportsVerification=%v want %v", got, c.want)
			}
		})
	}
	// A read-only account/artifact observation also uses the "verification"
	// stage, but its lane is chosen elsewhere. It must never be rewritten into
	// ordinary implementation.
	readOnly := base()
	readOnly.ExecutionCategory = task.ExecutionCategoryReadOnly
	readOnly.CommitSHA = ""
	decision := inboxReviewEvaluation{Decision: "revise", RemainingWork: "verification", Revision: "Observe the existing account read-only."}
	if got := s.requireVerifiableStage(ctx, readOnly, decision); got.RemainingWork != "verification" {
		t.Fatalf("read-only observation stage was rewritten: %+v", got)
	}
	// The deadlocked shape: a code review claims verification for a source that
	// was never produced.
	deadlocked := base()
	deadlocked.LatestAttempt.Status = task.AttemptStatusFailed
	if got := s.requireVerifiableStage(ctx, deadlocked, decision); got.RemainingWork != "implementation" {
		t.Fatalf("unsupported code verification stage was kept: %+v", got)
	}
	// A retained result without an exact commit (preserved pending Git work
	// after process-loss recovery) is not unfinished implementation: keep the
	// verification stage so admission refuses it safely and the task blocks
	// for a manager assessment, instead of launching a writable attempt that
	// carries the verifier revision.
	retainedDirty := base()
	if got := s.requireVerifiableStage(ctx, retainedDirty, decision); got.RemainingWork != "verification" {
		t.Fatalf("retained result without commit was rewritten to implementation: %+v", got)
	}
}
