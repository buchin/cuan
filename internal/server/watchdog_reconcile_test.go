package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestRecentlyRestoredToBlocked(t *testing.T) {
	now := time.Now().UTC()
	recent := now.Add(-2 * time.Minute)
	old := now.Add(-20 * time.Minute)
	olderAttempt := recent.Add(-5 * time.Minute)
	newerAttempt := recent.Add(time.Minute)

	cases := []struct {
		name   string
		detail *task.TaskDetailResponse
		want   bool
	}{
		{
			name:   "nil detail",
			detail: nil,
			want:   false,
		},
		{
			name: "review task never backed off",
			detail: &task.TaskDetailResponse{
				Task: task.Task{Status: task.TaskStatusReview},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
				},
			},
			want: false,
		},
		{
			name: "recent review->blocked with no newer attempt backs off",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: olderAttempt, FinishedAt: &olderAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
				},
			},
			want: true,
		},
		{
			name: "old review->blocked allows retry",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: olderAttempt, FinishedAt: &olderAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: old},
				},
			},
			want: false,
		},
		{
			name: "healthy deployment receipt after block allows immediate reconcile",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: olderAttempt, FinishedAt: &olderAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
					{ActivityType: "deployment_verified", Author: "cuan-deploy", Message: `{"health":"healthy","release_sha":"9be81fd4ccc7137ebceb244865fdd0ea0719ab2c"}`, CreatedAt: newerAttempt},
				},
			},
			want: false,
		},
		{
			name: "newer attempt after block allows immediate reconcile",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{CreatedAt: newerAttempt, FinishedAt: &newerAttempt},
				Activities: []*task.TaskActivity{
					{ActivityType: "status_change", OldStatus: task.TaskStatusReview, NewStatus: task.TaskStatusBlocked, CreatedAt: recent},
				},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := recentlyRestoredToBlocked(tc.detail, now); got != tc.want {
				t.Fatalf("recentlyRestoredToBlocked() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTaskHasFailedDeployment(t *testing.T) {
	ctx := context.Background()
	depRepo := db.NewMemoryProjectDeploymentRepository()
	failedSHA := strings.Repeat("a", 40)
	okSHA := strings.Repeat("b", 40)
	otherProjSHA := strings.Repeat("c", 40)
	if err := depRepo.Create(ctx, &db.ProjectDeployment{
		ID:        "dep_" + failedSHA[:16],
		ProjectID: "proj_dojo",
		CommitSHA: failedSHA,
		Status:    db.DeploymentStatusFailed,
	}); err != nil {
		t.Fatal(err)
	}
	if err := depRepo.Create(ctx, &db.ProjectDeployment{
		ID:        "dep_" + okSHA[:16],
		ProjectID: "proj_dojo",
		CommitSHA: okSHA,
		Status:    db.DeploymentStatusSuccess,
	}); err != nil {
		t.Fatal(err)
	}
	if err := depRepo.Create(ctx, &db.ProjectDeployment{
		ID:        "dep_" + otherProjSHA[:16],
		ProjectID: "proj_other",
		CommitSHA: otherProjSHA,
		Status:    db.DeploymentStatusFailed,
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{projectDeploymentRepo: depRepo}
	if !srv.taskHasFailedDeployment(ctx, &task.TaskDetailResponse{Task: task.Task{ProjectID: "proj_dojo", CommitSHA: failedSHA}}) {
		t.Fatal("expected failed deployment on matching project/commit to return true")
	}
	if srv.taskHasFailedDeployment(ctx, &task.TaskDetailResponse{Task: task.Task{ProjectID: "proj_dojo", CommitSHA: okSHA}}) {
		t.Fatal("expected successful deployment to return false")
	}
	if srv.taskHasFailedDeployment(ctx, &task.TaskDetailResponse{Task: task.Task{ProjectID: "proj_dojo", CommitSHA: otherProjSHA}}) {
		t.Fatal("expected failed deployment on different project to return false")
	}
}

func TestReconcileVerifiedPublicationClosesStalePublicationGapWithoutRereview(t *testing.T) {
	ctx := context.Background()
	depRepo := db.NewMemoryProjectDeploymentRepository()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	studioRepo := db.NewMemoryProjectStudioRepository()
	projectStore := project.NewMemoryStore()
	projectSvc := project.NewService(projectStore, nil, "", t.TempDir())
	if err := projectStore.CreateProject(ctx, &project.Project{
		ID:            "proj_dojo",
		Name:          "dojo",
		DefaultBranch: "main",
		Metadata:      []byte(`{"cuan_settings":{"auto_deploy":true}}`),
	}); err != nil {
		t.Fatal(err)
	}

	appliedSHA := "9be81fd4ccc7137ebceb244865fdd0ea0719ab2c"
	sourceSHA := "ec4f3811c33b6ee219b9972501547329fd9c4086"
	if err := depRepo.Create(ctx, &db.ProjectDeployment{
		ID:          "dep_" + appliedSHA[:16],
		ProjectID:   "proj_dojo",
		CommitSHA:   appliedSHA,
		Status:      db.DeploymentStatusSuccess,
		CompletedAt: ptrTime(time.Now().UTC()),
	}); err != nil {
		t.Fatal(err)
	}

	taskID := "msg_pr55_live"
	implAttID := "att_impl"
	obsAttID := "att_obs"
	instructions := "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false"
	note := "🚀 Perubahan telah berhasil diterapkan (Commit " + appliedSHA + ")."
	zero := 0
	if err := taskStore.CreateTask(ctx, &task.Task{
		ID:                taskID,
		ProjectID:         "proj_dojo",
		SourceRoomID:      "room_dojo",
		Title:             "Perjelas status transfer Dojo",
		Status:            task.TaskStatusBlocked,
		ExecutionCategory: task.ExecutionCategoryCode,
		CommitSHA:         sourceSHA,
		Summary:           "Transfer kedaluwarsa & email tamu diperbaiki.",
		CompleteNote:      note,
		Instructions:      instructions,
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{ID: implAttID, TaskID: taskID, RunnerID: "runner", Kind: "execution", Status: task.AttemptStatusSucceeded, ExitCode: &zero, CreatedAt: time.Now().UTC().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{ID: obsAttID, TaskID: taskID, RunnerID: "runner", Kind: "execution", Status: task.AttemptStatusFailed, ExitCode: &zero, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID: "repository-observation:" + obsAttID, TaskID: taskID, AttemptID: &obsAttID,
		ActivityType: "repository_scope_observed", Author: "runner", Message: `{"policy":"` + task.ScopeAuditPolicy + `"}`,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:               taskSvc,
		projectSvc:            projectSvc,
		projectStudioRepo:     studioRepo,
		projectDeploymentRepo: depRepo,
	}
	detail, err := taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	saveVerdict := func(sourceReview, remainingWork, finding string) {
		rec := reviewAssessmentRecord{
			RequestID:        "req_rev",
			InstructionsHash: task.LaunchInstructionsHash(instructions),
			EvidenceDigest:   inboxReviewEvidenceDigest(detail),
			Assessment: inboxReviewEvaluation{
				Decision:         "revise",
				SourceReview:     sourceReview,
				RemainingWork:    remainingWork,
				RequestedOutcome: "unfinished",
				Finding:          finding,
				Explanation:      finding,
				Revision:         "Reconcile publication state.",
			},
		}
		raw, _ := json.Marshal(rec)
		_ = taskStore.CreateActivity(ctx, &task.TaskActivity{
			ID: "verdict_" + db.GenerateUUID(), TaskID: taskID, AttemptID: &obsAttID,
			ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw),
			CreatedAt: time.Now().UTC(),
		})
	}

	// 1. A code-rejection verdict (source_review=revise) MUST stay blocked even if a commit is live.
	saveVerdict("revise", "implementation", "Ada bug yang perlu diperbaiki.")
	detail, _ = taskSvc.GetTaskDetail(ctx, taskID)
	if srv.latestUnfinishedReviewSatisfiedByLiveRelease(ctx, detail) {
		t.Fatal("source_review=revise must never be auto-closed by live release")
	}

	// 2. A stale publication-gap verdict ("Rilis hasil yang diperiksa belum tuntas.")
	// after the applied commit deployed successfully MUST be satisfied and close to done!
	saveVerdict("not_checked", "verification", db.PublicationGapUncontained)
	detail, _ = taskSvc.GetTaskDetail(ctx, taskID)
	if !srv.latestUnfinishedReviewSatisfiedByLiveRelease(ctx, detail) {
		t.Fatal("expected stale publication-gap verdict to be satisfied once applied commit is live")
	}

	// 3. A redundant "Hasil kode belum diperiksa..." gate on a task whose
	// required_stages omit verify and that already passed native checks + live
	// deploy (production: msg_f8c0ff01 / PR #56) MUST also close to done!
	_ = taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID: "rv_pass_" + implAttID, TaskID: taskID, AttemptID: &implAttID,
		ActivityType: task.ActivityTypeRunnerVerification, Author: "runner",
		Message:   `{"summary":"Project verification: registered PHPUnit targets (exit 0)"}`,
		CreatedAt: time.Now().UTC(),
	})
	saveVerdict("not_checked", "verification", "Hasil kode belum diperiksa dalam sesi verifikasi terpisah.")
	detail, _ = taskSvc.GetTaskDetail(ctx, taskID)
	if !srv.latestUnfinishedReviewSatisfiedByLiveRelease(ctx, detail) {
		t.Fatal("expected redundant verifier gate to be satisfied once checks passed and commit is live")
	}
	srv.reconcileVerifiedPublicationTasks(ctx)
	after, err := taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusDone {
		t.Fatalf("expected task to close deterministically to done, got %s", after.Status)
	}
}
