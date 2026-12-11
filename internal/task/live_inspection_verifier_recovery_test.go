package task

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A platform-interrupted inspection (progress stall, lease loss, runner
// kill) produced no verdict and no credit, but a fresh bounded inspection
// re-derives every verdict from scratch. It must gain the single verifier
// recovery allowance that infrastructure failures already had; without it
// the watchdog routed interrupted inspections to a recovery contract that
// refused them by construction and the task parked on an owner card.
func TestInspectionVerifierRecoveryAllowsPlatformInterruption(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	start := now.Add(-time.Minute)
	finish := now

	item := &Task{
		ID:            "task-inspection-interrupted",
		ProjectID:     "proj_test",
		Title:         "Interrupted inspection",
		Instructions:  "Cuan managed delegation v1.\nPerbaiki sesuatu.",
		Status:        TaskStatusBlocked,
		SourceRoomID:  "room-1",
		AssignedAgent: "agent_cuan",
		CreatedAt:     start,
		UpdatedAt:     finish,
	}
	hash := LaunchInstructionsHash(item.Instructions)
	previous := LiveInspectionIntent{
		Purpose:          CurrentOutcomeInspection,
		SourceAttemptID:  "att_source",
		SourceCommit:     strings.Repeat("a", 40),
		TargetCommit:     strings.Repeat("b", 40),
		Repository:       "owner/repo",
		OwnerID:          "owner-1",
		RoomID:           "room-1",
		SourceRequestID:  "req-1",
		InstructionsHash: hash,
		ObservedAt:       start,
	}
	raw, _ := json.Marshal(previous)
	launch := &TaskLaunch{
		ID:               LaunchID(item.ID, previous.RequestID(item.ID)),
		TaskID:           item.ID,
		ProjectID:        item.ProjectID,
		RequestID:        previous.RequestID(item.ID),
		OwnerID:          previous.OwnerID,
		RoomID:           previous.RoomID,
		SourceRequestID:  previous.SourceRequestID,
		AgentID:          item.AssignedAgent,
		InstructionsHash: hash,
		Revision:         LiveInspectionMarker + string(raw),
		CreatedAt:        start,
		AvailableAt:      start,
		ExpiresAt:        start.Add(time.Hour),
	}
	attemptID := AttemptRequestID(item.ID, launch.RequestID)
	exit124 := 124
	attempt := &TaskAttempt{
		ID:            attemptID,
		TaskID:        item.ID,
		AttemptNumber: 2,
		Status:        AttemptStatusInterrupted,
		ExitCode:      &exit124,
		ErrorMessage:  ProgressStalledMessage,
		RunnerID:      "runner-1",
		StartedAt:     &start,
		FinishedAt:    &finish,
		CreatedAt:     start,
	}

	build := func(mutate func(a *TaskAttempt)) (*MemoryStore, LiveInspectionIntent) {
		store := NewMemoryStore()
		store.tasks[item.ID] = item
		store.launches[launch.ID] = launch
		copied := *attempt
		if mutate != nil {
			mutate(&copied)
		}
		store.attempts[copied.ID] = &copied
		recovery := previous
		recovery.VerifierRecoveryAttemptID = copied.ID
		recovery.TargetCommit = strings.Repeat("c", 40)
		recovery.ObservedAt = finish
		return store, recovery
	}

	if !PlatformInterruptedAttempt(attempt) {
		t.Fatal("progress-stalled inspection must classify as platform interrupted")
	}

	store, recovery := build(nil)
	if err := ValidateInspectionVerifierRecovery(ctx, store, item, &recovery); err != nil {
		t.Fatalf("platform-interrupted inspection refused verifier recovery: %v", err)
	}

	for name, mutate := range map[string]func(a *TaskAttempt){
		"owner cancelled":       func(a *TaskAttempt) { a.CancelRequested = true },
		"cancelled at":          func(a *TaskAttempt) { a.CanceledAt = &finish },
		"generic failure":       func(a *TaskAttempt) { a.Status = AttemptStatusFailed; a.ErrorMessage = "assertion failed" },
		"no runner":             func(a *TaskAttempt) { a.RunnerID = "" },
		"still running":         func(a *TaskAttempt) { a.Status = AttemptStatusRunning; a.FinishedAt = nil },
		"succeeded interrupted": func(a *TaskAttempt) { a.Status = AttemptStatusSucceeded },
	} {
		store, recovery := build(mutate)
		if err := ValidateInspectionVerifierRecovery(ctx, store, item, &recovery); err == nil {
			t.Fatalf("%s verifier recovery unexpectedly admitted", name)
		}
	}
}
