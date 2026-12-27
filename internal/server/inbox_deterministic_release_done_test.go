package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestTryDeterministicNativeReleaseCompletion(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	s := &Server{taskSvc: task.NewService(store, nil)}
	attID := "att_release_ok"
	item := &task.Task{
		ID:                "msg_det_done",
		Status:            task.TaskStatusReview,
		ExecutionCategory: task.ExecutionCategoryCode,
		Instructions:      "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nAdd unit test.",
		Summary:           "Unit test added and deployed.",
		CompleteNote:      "All checks passed.",
		CommitSHA:         "1111111111111111111111111111111111111111",
		DoDChecklist: []task.DoDItem{
			{Text: "Unit test passes.", Completed: true, Evidence: "go test -count=1 PASS"},
		},
	}
	att := &task.TaskAttempt{
		ID:     attID,
		TaskID: item.ID,
		Kind:   "native_release",
		Status: task.AttemptStatusSucceeded,
	}
	if err := store.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	detail := &task.TaskDetailResponse{
		Task:          *item,
		LatestAttempt: att,
		Activities: []*task.TaskActivity{
			{ID: "a1", TaskID: item.ID, ActivityType: "native_source_review_approved", Author: "coordinator", Message: "{}"},
			{ID: "a2", TaskID: item.ID, AttemptID: &attID, ActivityType: "deployment_verified", Author: "cuan-deploy", Message: `{"health":"healthy","commit_sha":"abc123"}`},
		},
	}

	if !s.tryDeterministicNativeReleaseCompletion(ctx, detail) {
		t.Fatal("expected deterministic completion to succeed")
	}
	got, err := store.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != task.TaskStatusDone {
		t.Fatalf("expected status=done, got %q", got.Status)
	}
}

func TestTryDeterministicNativeReleaseCompletionSkipsWhenIncomplete(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	s := &Server{taskSvc: task.NewService(store, nil)}
	attID := "att_release_inc"
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:                "msg_det_skip",
			Status:            task.TaskStatusReview,
			ExecutionCategory: task.ExecutionCategoryCode,
			DoDChecklist:      []task.DoDItem{{Text: "Item 1", Completed: false}},
		},
		LatestAttempt: &task.TaskAttempt{
			ID:     attID,
			TaskID: "msg_det_skip",
			Kind:   "native_release",
			Status: task.AttemptStatusSucceeded,
		},
		Activities: []*task.TaskActivity{
			{ID: "a1", TaskID: "msg_det_skip", ActivityType: "native_source_review_approved", Author: "coordinator", Message: "{}"},
			{ID: "a2", TaskID: "msg_det_skip", AttemptID: &attID, ActivityType: "deployment_verified", Author: "cuan-deploy", Message: `{"health":"healthy"}`},
		},
	}
	if s.tryDeterministicNativeReleaseCompletion(ctx, detail) {
		t.Fatal("must not close task when DoD item is incomplete")
	}
}

func TestTryDeterministicNativeReleaseCompletionClosesPublicationOnlyDoD(t *testing.T) {
	for _, tc := range []struct {
		name     string
		filePath string
		dodText  string
		wantDone bool
	}{
		{
			name:     "pure backend refactor with pub/health DoD closes directly",
			filePath: "internal/server/inbox_failover_pool_policy.go",
			dodText:  "Publikasi dan verifikasi kesehatan rilis live ditangani otomatis oleh pipeline rilis Cuan setelah implementasi dan verifikasi selesai.",
			wantDone: true,
		},
		{
			name:     "ui file stays open for live inspection",
			filePath: "web/src/features/inbox/InboxView.tsx",
			dodText:  "Publikasi dan verifikasi kesehatan rilis live ditangani otomatis oleh pipeline rilis Cuan.",
			wantDone: false,
		},
		{
			name:     "screenshot DoD stays open for live inspection",
			filePath: "internal/server/inbox_failover_pool_policy.go",
			dodText:  "Publish ke dev dan lampirkan screenshot mobile 390px.",
			wantDone: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			repo := t.TempDir()
			run := func(args ...string) string {
				t.Helper()
				out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			run("init", "--initial-branch=dev")
			os.WriteFile(filepath.Join(repo, "README.md"), []byte("init\n"), 0600)
			run("add", "README.md")
			run("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "init")
			fullPath := filepath.Join(repo, tc.filePath)
			os.MkdirAll(filepath.Dir(fullPath), 0700)
			os.WriteFile(fullPath, []byte("package fixture\n"), 0600)
			run("add", tc.filePath)
			run("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "change")
			commitSHA := run("rev-parse", "HEAD")

			projStore := project.NewMemoryStore()
			projStore.CreateProject(ctx, &project.Project{ID: "proj_det", Name: "Det", LocalPath: repo, DefaultBranch: "dev"})
			projSvc := project.NewService(projStore, nil, "", t.TempDir())

			store := task.NewMemoryStore()
			s := &Server{taskSvc: task.NewService(store, projSvc), projectSvc: projSvc}
			attID := "att_release_pub"
			item := &task.Task{
				ID:                "msg_det_pub",
				ProjectID:         "proj_det",
				Status:            task.TaskStatusReview,
				ExecutionCategory: task.ExecutionCategoryCode,
				Instructions:      "Publication policy contract: allow_push=true allow_deploy=true read_only_repository=false\nRefactor.",
				Summary:           "Refactored and deployed.",
				CompleteNote:      "Verified locally.",
				CommitSHA:         commitSHA,
				DoDChecklist: []task.DoDItem{
					{Text: "Pure refactor complete.", Completed: true, Evidence: "go test PASS"},
					{Text: tc.dodText, Completed: false},
				},
			}
			att := &task.TaskAttempt{ID: attID, TaskID: item.ID, Kind: "native_release", Status: task.AttemptStatusSucceeded}
			if err := store.CreateTask(ctx, item); err != nil {
				t.Fatal(err)
			}
			if err := store.CreateAttempt(ctx, att); err != nil {
				t.Fatal(err)
			}
			detail := &task.TaskDetailResponse{
				Task:          *item,
				LatestAttempt: att,
				Activities: []*task.TaskActivity{
					{ID: "a1", TaskID: item.ID, ActivityType: "native_source_review_approved", Author: "coordinator", Message: "{}"},
					{ID: "a2", TaskID: item.ID, AttemptID: &attID, ActivityType: "deployment_verified", Author: "cuan-deploy", Message: `{"health":"healthy","release_sha":"` + commitSHA + `"}`},
				},
			}

			got := s.tryDeterministicNativeReleaseCompletion(ctx, detail)
			if got != tc.wantDone {
				t.Fatalf("tryDeterministicNativeReleaseCompletion() = %v, want %v", got, tc.wantDone)
			}
			saved, err := store.GetTask(ctx, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantDone {
				if saved.Status != task.TaskStatusDone || !saved.DoDChecklist[1].Completed || !strings.Contains(saved.DoDChecklist[1].Evidence, commitSHA) {
					t.Fatalf("expected done with completed native receipt evidence, got status=%q dod=%+v", saved.Status, saved.DoDChecklist[1])
				}
			} else if saved.Status == task.TaskStatusDone || saved.DoDChecklist[1].Completed {
				t.Fatalf("must remain open, got status=%q dod=%+v", saved.Status, saved.DoDChecklist[1])
			}
		})
	}
}
