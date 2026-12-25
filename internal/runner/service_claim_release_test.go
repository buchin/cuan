package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

type failingGetTaskStore struct {
	*task.MemoryStore
	failGet error
	calls   int
}

func (s *failingGetTaskStore) GetTask(ctx context.Context, id string) (*task.Task, error) {
	s.calls++
	if s.calls == 1 && s.failGet != nil {
		return nil, s.failGet
	}
	return s.MemoryStore.GetTask(ctx, id)
}

func TestClaimReleasesAttemptWhenPostClaimValidationFails(t *testing.T) {
	ctx := context.Background()
	memTasks := task.NewMemoryStore()
	runnerStore := NewMemoryStore(memTasks)

	now := time.Now().UTC()
	created := &task.Task{
		ID:           "task_claim_defer_release",
		ProjectID:    "proj_test",
		Title:        "Test claim release",
		Instructions: "Ensure failed claim releases attempt immediately",
		Status:       task.TaskStatusQueued,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := memTasks.CreateTask(ctx, created); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{
		ID:            "att_claim_defer_1",
		TaskID:        created.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusQueued,
		CreatedAt:     now,
	}
	if err := memTasks.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	wrapped := &failingGetTaskStore{
		MemoryStore: memTasks,
		failGet:     errors.New("simulated post-claim read failure"),
	}
	svc := NewService(runnerStore, wrapped)

	_, err := svc.Claim(ctx, ClaimTaskRequest{RunnerID: "runner-01"}, 2*time.Minute)
	if err == nil || !strings.Contains(err.Error(), "simulated post-claim read failure") {
		t.Fatalf("expected simulated post-claim error, got: %v", err)
	}

	got, getErr := memTasks.GetAttempt(ctx, att.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if got.Status != task.AttemptStatusFailed {
		t.Fatalf("expected attempt to be released as failed immediately, got %q", got.Status)
	}
	if !strings.Contains(got.ErrorMessage, "simulated post-claim read failure") {
		t.Fatalf("expected original error in attempt error_message, got %q", got.ErrorMessage)
	}
}
