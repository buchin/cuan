package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// A task that declares its stages decides publication itself. Declaring
// implement+verify without publish must not be overridden by observed code
// changes, which is what blocked finished work in production.
func TestDeclaredStagesWithoutPublishSkipReceipt(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)

	finder := &mockProjectFinder{projects: map[string]*project.ProjectResponse{
		"proj_declared": {
			ID:       "proj_declared",
			Metadata: json.RawMessage(`{"cuan_settings":{"auto_deploy":true}}`),
		},
	}}
	svc := NewService(runnerStore, taskStore, finder)

	tk := &task.Task{
		ID:             "task_declared",
		ProjectID:      "proj_declared",
		Title:          "Adjust hero copy",
		Status:         task.TaskStatusDoing,
		RequiredStages: []string{task.StageImplement, task.StageVerify},
	}
	if err := taskStore.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{ID: "att_declared", RunnerID: "runner_1", TaskID: tk.ID, Status: task.AttemptStatusRunning, CreatedAt: time.Now()}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	changed := true
	completed, err := svc.Complete(ctx, att.ID, CompleteAttemptRequest{
		RunnerID:             "runner_1",
		Status:               task.AttemptStatusSucceeded,
		ExitCode:             0,
		AgentReportConfirmed: true,
		AgentReportRequired:  true,
		CommitSHA:            strings.Repeat("c", 40),
		BranchName:           "cuan/task-declared",
		HasCodeChanges:       &changed,
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if completed.Status == task.AttemptStatusFailed {
		t.Fatalf("declaration without publish was ignored: %s", completed.ErrorMessage)
	}
}

// A declaration that includes publish still requires a verified receipt, so the
// exemption above cannot be used to skip real publication.
func TestDeclaredPublishStillRequiresReceipt(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)

	finder := &mockProjectFinder{projects: map[string]*project.ProjectResponse{
		"proj_publish": {
			ID:       "proj_publish",
			Metadata: json.RawMessage(`{"cuan_settings":{"auto_deploy":true,"environment":"CUAN_MANAGED_RELEASE=1"}}`),
		},
	}}
	svc := NewService(runnerStore, taskStore, finder)

	tk := &task.Task{
		ID:             "task_publish",
		ProjectID:      "proj_publish",
		Title:          "Ship the change",
		Status:         task.TaskStatusDoing,
		RequiredStages: []string{task.StageImplement, task.StagePublish},
	}
	if err := taskStore.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{ID: "att_publish", RunnerID: "runner_1", TaskID: tk.ID, Status: task.AttemptStatusRunning, CreatedAt: time.Now()}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	changed := true
	completed, err := svc.Complete(ctx, att.ID, CompleteAttemptRequest{
		RunnerID:             "runner_1",
		Status:               task.AttemptStatusSucceeded,
		ExitCode:             0,
		AgentReportConfirmed: true,
		AgentReportRequired:  true,
		CommitSHA:            strings.Repeat("d", 40),
		BranchName:           "cuan/task-publish",
		HasCodeChanges:       &changed,
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if completed.Status != task.AttemptStatusFailed {
		t.Fatal("declared publish was accepted without a verified receipt")
	}
}

// A repo-only project with no live deploy channel cannot physically satisfy a
// publish receipt; even if required_stages includes publish, code tasks finish
// cleanly once verified instead of looping blocked -> retry -> blocked.
func TestDeclaredPublishWithoutLiveChannelDoesNotLoop(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)

	finder := &mockProjectFinder{projects: map[string]*project.ProjectResponse{
		"proj_no_channel": {
			ID:       "proj_no_channel",
			RepoURL:  "https://github.com/imdojo/termapi",
			Metadata: json.RawMessage(`{"cuan_settings":{}}`),
		},
	}}
	svc := NewService(runnerStore, taskStore, finder)

	tk := &task.Task{
		ID:             "task_no_channel",
		ProjectID:      "proj_no_channel",
		Title:          "Magic link lokal Termapi",
		Status:         task.TaskStatusDoing,
		RequiredStages: []string{task.StageImplement, task.StageVerify, task.StagePublish},
	}
	if err := taskStore.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{ID: "att_no_channel", RunnerID: "runner_1", TaskID: tk.ID, Status: task.AttemptStatusRunning, CreatedAt: time.Now()}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	changed := true
	completed, err := svc.Complete(ctx, att.ID, CompleteAttemptRequest{
		RunnerID:             "runner_1",
		Status:               task.AttemptStatusSucceeded,
		ExitCode:             0,
		AgentReportConfirmed: true,
		AgentReportRequired:  true,
		CommitSHA:            strings.Repeat("f", 40),
		BranchName:           "cuan/task-no-channel",
		HasCodeChanges:       &changed,
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if completed.Status != task.AttemptStatusSucceeded {
		t.Fatalf("expected succeeded on repo without live deploy channel, got %s: %s", completed.Status, completed.ErrorMessage)
	}
}

// Undeclared tasks keep the previous behaviour, including the auto-deploy gate,
// so older work is not silently exempted.
func TestUndeclaredTaskKeepsLegacyPublicationGate(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)

	finder := &mockProjectFinder{projects: map[string]*project.ProjectResponse{
		"proj_legacy": {
			ID:       "proj_legacy",
			Metadata: json.RawMessage(`{"cuan_settings":{"auto_deploy":true,"environment":"CUAN_MANAGED_RELEASE=1"}}`),
		},
	}}
	svc := NewService(runnerStore, taskStore, finder)

	tk := &task.Task{ID: "task_legacy", ProjectID: "proj_legacy", Title: "Legacy work", Status: task.TaskStatusDoing}
	if err := taskStore.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{ID: "att_legacy", RunnerID: "runner_1", TaskID: tk.ID, Status: task.AttemptStatusRunning, CreatedAt: time.Now()}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	changed := true
	completed, err := svc.Complete(ctx, att.ID, CompleteAttemptRequest{
		RunnerID:             "runner_1",
		Status:               task.AttemptStatusSucceeded,
		ExitCode:             0,
		AgentReportConfirmed: true,
		AgentReportRequired:  true,
		CommitSHA:            strings.Repeat("e", 40),
		BranchName:           "cuan/task-legacy",
		HasCodeChanges:       &changed,
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if completed.Status != task.AttemptStatusFailed {
		t.Fatal("undeclared task lost its legacy publication gate")
	}
}
