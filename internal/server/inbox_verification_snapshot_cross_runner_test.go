package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestVerificationSnapshotRecoverySkipsCrossRunnerExternalCacheMiss(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	tasks := task.NewService(store, nil)
	s := &Server{
		cfg:       &config.Config{PreferredCodeRunnerID: "instabox"},
		taskSvc:   tasks,
		runnerSvc: runner.NewService(runner.NewMemoryStore(store), store, nil),
	}

	item, err := tasks.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:             "Cross-runner hardening",
		ProjectID:         "proj_cuan",
		Instructions:      "Harden webhook secret",
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	exit0, exit1 := 0, 1
	src, err := tasks.CreateAttempt(ctx, item.ID, "owner", task.CreateAttemptRequest{RunnerID: "instabox", AgentName: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	src.Status, src.ExitCode, src.FinishedAt = task.AttemptStatusSucceeded, &exit0, &now
	if err := store.UpdateAttempt(ctx, src); err != nil {
		t.Fatal(err)
	}

	ver, err := tasks.CreateAttempt(ctx, item.ID, "owner", task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	ver.Status, ver.ExitCode, ver.FinishedAt = task.AttemptStatusFailed, &exit1, &now
	ver.ErrorMessage = task.VerificationSnapshotUnavailableMessage
	if err := store.UpdateAttempt(ctx, ver); err != nil {
		t.Fatal(err)
	}

	detail, err := tasks.GetTaskDetail(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := db.InboxRequest{OwnerID: "owner", RoomID: "room-1"}
	prior := &task.VerificationIntent{
		SourceAttemptID: src.ID,
		SourceCommit:    strings.Repeat("a", 40),
		OwnerID:         "owner",
		RoomID:          "room-1",
	}

	if got := s.verificationSnapshotRecoveryProof(ctx, q, detail, prior); got != nil {
		t.Fatalf("expected cross-runner snapshot miss to skip blind retry, got %+v", got)
	}
}
