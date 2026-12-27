package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestAutoApplySkipsCommitAlreadyInRunningRelease(t *testing.T) {
	ctx := context.Background()
	projStore := project.NewMemoryStore()
	taskStore := task.NewMemoryStore()
	liveCommit := strings.Repeat("a", 40)
	now := time.Now().UTC()

	srv := &Server{
		cfg: &config.Config{
			Environment:      "production",
			SourceRepository: "buchin/cuan",
			CommitSHA:        liveCommit,
		},
		projectSvc: project.NewService(projStore, nil, "", t.TempDir()),
		taskSvc:    task.NewService(taskStore, nil),
	}
	if err := projStore.CreateProject(ctx, &project.Project{
		ID:            "proj_cuan",
		Name:          "cuan",
		RepoOwner:     "buchin",
		RepoName:      "cuan",
		RepoURL:       "https://github.com/buchin/cuan.git",
		DefaultBranch: "dev",
		Metadata:      []byte(`{"auto_deploy":true}`),
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatal(err)
	}
	branch := "cuan/task-noop"
	if err := taskStore.CreateTask(ctx, &task.Task{
		ID:                "task_noop",
		ProjectID:         "proj_cuan",
		Title:             "Verify existing ops routing",
		Status:            task.TaskStatusReview,
		ExecutionCategory: task.ExecutionCategoryCode,
		CommitSHA:         liveCommit,
		BranchName:        branch,
		CompleteNote:      "Tidak ada perubahan baru; fix sudah ada di baseline.",
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatal(err)
	}
	attempt, err := srv.taskSvc.CreateAttempt(ctx, "task_noop", "owner", task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner-01", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded}); err != nil {
		t.Fatal(err)
	}

	detail, err := srv.taskSvc.GetTaskDetail(ctx, "task_noop")
	if err != nil {
		t.Fatal(err)
	}
	if !srv.commitAlreadyPublished(ctx, detail) {
		t.Fatal("expected commitAlreadyPublished=true when task CommitSHA matches running release")
	}
	if srv.autoApplyAndDeployTask(ctx, detail.ID, detail.ProjectID) {
		t.Fatal("autoApplyAndDeployTask must skip commits already contained in the running release")
	}

	after, err := srv.taskSvc.GetTaskDetail(ctx, "task_noop")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(after.CompleteNote, "Perubahan telah berhasil diterapkan") {
		t.Fatalf("no-op task must not be stamped with applied commit marker: %s", after.CompleteNote)
	}
}

func TestAutoApplySkipsAlreadyDoneTask(t *testing.T) {
	ctx := context.Background()
	projStore := project.NewMemoryStore()
	taskStore := task.NewMemoryStore()
	commit := strings.Repeat("b", 40)
	now := time.Now().UTC()

	srv := &Server{
		cfg:        &config.Config{Environment: "testing"},
		projectSvc: project.NewService(projStore, nil, "", t.TempDir()),
		taskSvc:    task.NewService(taskStore, nil),
	}
	_ = projStore.CreateProject(ctx, &project.Project{
		ID:            "proj_done",
		Name:          "demo",
		DefaultBranch: "main",
		Metadata:      []byte(`{"auto_deploy":true}`),
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	_ = taskStore.CreateTask(ctx, &task.Task{
		ID:                "task_already_done",
		ProjectID:         "proj_done",
		Title:             "Completed task",
		Status:            task.TaskStatusReview,
		ExecutionCategory: task.ExecutionCategoryCode,
		CommitSHA:         commit,
		BranchName:        "cuan/task-done",
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	attempt, err := srv.taskSvc.CreateAttempt(ctx, "task_already_done", "owner", task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_cuan"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = srv.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner-01", task.UpdateAttemptRequest{Status: task.AttemptStatusSucceeded})
	done := task.TaskStatusDone
	note := "Verified complete."
	summary := "Completed and verified."
	if _, err := srv.taskSvc.UpdateTask(ctx, "task_already_done", "coordinator", task.UpdateTaskRequest{
		Status:       &done,
		Summary:      &summary,
		CompleteNote: &note,
	}); err != nil {
		t.Fatal(err)
	}

	if srv.autoApplyAndDeployTask(ctx, "task_already_done", "proj_done") {
		t.Fatal("autoApplyAndDeployTask must never re-apply or downgrade an already-done task")
	}
	after, err := srv.taskSvc.GetTaskDetail(ctx, "task_already_done")
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != task.TaskStatusDone {
		t.Fatalf("expected task status to stay done, got %q", after.Status)
	}
}
