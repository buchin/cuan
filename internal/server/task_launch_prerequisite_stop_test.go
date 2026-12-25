package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestQueuedTaskLaunchStopsOnDeterministicPrerequisiteFailure(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	created := &task.Task{
		ID:           "task_prereq_stop",
		ProjectID:    "proj_dojo",
		Title:        "Buat Link DP Promo",
		Instructions: "Implement DP link flow",
		Status:       task.TaskStatusQueued,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	if err := s.taskSvc.Store().CreateTask(ctx, created); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	failedMsg := "Registered PHPUnit target tests/Unit/EmailAddressHeuristicValidatorTest.php is missing from this project; fix the project's declared checks before running this task."
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_prereq_1",
		TaskID:        created.ID,
		AttemptNumber: 1,
		RunnerID:      "runner-01",
		Status:        task.AttemptStatusFailed,
		ErrorMessage:  failedMsg,
		CreatedAt:     now,
		FinishedAt:    &now,
	}); err != nil {
		t.Fatal(err)
	}
	queued := task.TaskStatusQueued
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &queued}); err != nil {
		t.Fatal(err)
	}

	candidate := task.TaskLaunch{
		ID:               "launch_prereq_retry",
		TaskID:           created.ID,
		ProjectID:        "proj_dojo",
		RoomID:           "room_dojo",
		AgentID:          "agent_cuan",
		OwnerID:          "owner",
		RequestID:        "req_same",
		SourceRequestID:  "req_same",
		State:            "queued",
		InstructionsHash: task.LaunchInstructionsHash(created.Instructions),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}
	saved, err := s.taskSvc.SaveLaunch(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.taskSvc.ClaimLaunch(ctx, now, "lease_1", saved.ID)
	if err != nil {
		t.Fatal(err)
	}

	result := s.executeQueuedTaskLaunch(ctx, *claimed, true)
	if !strings.Contains(result, "missing from this project") {
		t.Fatalf("expected deterministic prerequisite stop message, got: %s", result)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Attempts) != 1 {
		t.Fatalf("expected no extra retry attempt, got %d attempts", len(detail.Attempts))
	}
	gotLaunch, err := s.taskSvc.GetLaunch(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotLaunch.State != "stopped" {
		t.Fatalf("expected launch state stopped, got %q", gotLaunch.State)
	}
}

func TestQueuedContinuationStopsAfterItsOwnPrerequisiteFailure(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	created := &task.Task{
		ID:           "task_prereq_cont_stop",
		ProjectID:    "proj_dojo",
		Title:        "Buat Link DP Promo",
		Instructions: "Implement DP link flow",
		Status:       task.TaskStatusQueued,
		CreatedAt:    time.Now().UTC().Add(-2 * time.Minute),
		UpdatedAt:    time.Now().UTC().Add(-2 * time.Minute),
	}
	if err := s.taskSvc.Store().CreateTask(ctx, created); err != nil {
		t.Fatal(err)
	}
	launchCreatedAt := time.Now().UTC().Add(-time.Minute)
	attemptAt := launchCreatedAt.Add(20 * time.Second)
	failedMsg := "Registered PHPUnit checks cannot run because the project workspace is empty (no repository files present); reconnect or re-clone the project repository before running this task."
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:            "att_prereq_cont_1",
		TaskID:        created.ID,
		AttemptNumber: 1,
		RunnerID:      "runner-01",
		Status:        task.AttemptStatusFailed,
		ErrorMessage:  failedMsg,
		CreatedAt:     attemptAt,
		FinishedAt:    &attemptAt,
	}); err != nil {
		t.Fatal(err)
	}
	candidate := task.TaskLaunch{
		ID:               "launch_prereq_cont_retry",
		TaskID:           created.ID,
		ProjectID:        "proj_dojo",
		RoomID:           "room_dojo",
		AgentID:          "agent_cuan",
		OwnerID:          "owner",
		RequestID:        "req_continuation",
		SourceRequestID:  "req_original_approval",
		State:            "queued",
		InstructionsHash: task.LaunchInstructionsHash(created.Instructions),
		CreatedAt:        launchCreatedAt,
		AvailableAt:      time.Now().UTC(),
		ExpiresAt:        time.Now().UTC().Add(time.Hour),
	}
	saved, err := s.taskSvc.SaveLaunch(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.taskSvc.ClaimLaunch(ctx, time.Now().UTC(), "lease_cont_1", saved.ID)
	if err != nil {
		t.Fatal(err)
	}

	result := s.executeQueuedTaskLaunch(ctx, *claimed, true)
	if !strings.Contains(result, "project workspace is empty") {
		t.Fatalf("expected deterministic prerequisite stop message, got: %s", result)
	}
	gotLaunch, err := s.taskSvc.GetLaunch(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotLaunch.State != "stopped" {
		t.Fatalf("expected launch state stopped, got %q", gotLaunch.State)
	}
}
