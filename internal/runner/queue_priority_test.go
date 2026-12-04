package runner

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

// A revision loop must not hold the head of the queue indefinitely. Production
// evidence: one task produced attempt #2..#10 back to back while a fresh first
// attempt sat queued for 9.9 hours and was only claimed after the loop stopped.
// The continuation advantage is bounded, so a retry that started after the
// waiting task arrived cannot keep overtaking it.
func TestContinuationDoesNotStarveOlderFirstAttempt(t *testing.T) {
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)
	ctx := context.Background()
	now := time.Now().UTC()

	waiting := &task.Task{
		ID:                "task_waiting",
		Title:             "Terminal layout fix",
		Status:            task.TaskStatusQueued,
		AssignedAgent:     "agy",
		ExecutionCategory: task.ExecutionCategoryCode,
		CreatedAt:         now.Add(-10 * time.Hour),
		UpdatedAt:         now.Add(-10 * time.Hour),
	}
	waitingAttempt := &task.TaskAttempt{
		ID:            "att_waiting_1",
		TaskID:        waiting.ID,
		Status:        task.AttemptStatusQueued,
		AttemptNumber: 1,
		CreatedAt:     now.Add(-10 * time.Hour),
	}

	looping := &task.Task{
		ID:                "task_looping",
		Title:             "Room split revamp",
		Status:            task.TaskStatusQueued,
		AssignedAgent:     "agy",
		ExecutionCategory: task.ExecutionCategoryCode,
		CreatedAt:         now.Add(-11 * time.Hour),
		UpdatedAt:         now,
	}
	retryAttempt := &task.TaskAttempt{
		ID:            "att_looping_10",
		TaskID:        looping.ID,
		Status:        task.AttemptStatusQueued,
		AttemptNumber: 10,
		CreatedAt:     now.Add(-time.Minute),
	}

	for _, item := range []*task.Task{waiting, looping} {
		if err := taskStore.CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for _, att := range []*task.TaskAttempt{waitingAttempt, retryAttempt} {
		if err := taskStore.CreateAttempt(ctx, att); err != nil {
			t.Fatal(err)
		}
	}

	claimed, claimedTask, err := runnerStore.ClaimNextQueuedAttempt(ctx, "starvation-runner", 10*time.Second, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatalf("claim failed: %v", err)
	}
	if claimed == nil || claimedTask == nil {
		t.Fatal("expected an attempt to be claimed")
	}
	if claimed.ID != waitingAttempt.ID {
		t.Fatalf("retry %s (attempt #%d, queued %v ago) overtook a first attempt waiting since %v",
			claimed.ID, claimed.AttemptNumber, time.Since(retryAttempt.CreatedAt).Round(time.Minute), waitingAttempt.CreatedAt.Format(time.RFC3339))
	}
}

// The bounded bonus must still do its original job: a continuation of work that
// just started wins the race against an attempt that arrived only slightly
// earlier. Without this the convoy effect the priority was added for returns.
func TestContinuationStillWinsShortCycle(t *testing.T) {
	taskStore := task.NewMemoryStore()
	runnerStore := NewMemoryStore(taskStore)
	ctx := context.Background()
	now := time.Now().UTC()

	earlier := &task.Task{
		ID:                "task_earlier",
		Title:             "Unrelated queued work",
		Status:            task.TaskStatusQueued,
		AssignedAgent:     "agy",
		ExecutionCategory: task.ExecutionCategoryCode,
		CreatedAt:         now.Add(-10 * time.Minute),
		UpdatedAt:         now.Add(-10 * time.Minute),
	}
	earlierAttempt := &task.TaskAttempt{
		ID:            "att_earlier_1",
		TaskID:        earlier.ID,
		Status:        task.AttemptStatusQueued,
		AttemptNumber: 1,
		CreatedAt:     now.Add(-10 * time.Minute),
	}

	cycle := &task.Task{
		ID:                "task_cycle",
		Title:             "Implementation with verifier",
		Status:            task.TaskStatusQueued,
		AssignedAgent:     "agy",
		ExecutionCategory: task.ExecutionCategoryCode,
		CreatedAt:         now.Add(-15 * time.Minute),
		UpdatedAt:         now.Add(-5 * time.Minute),
	}
	verifierAttempt := &task.TaskAttempt{
		ID:            "att_cycle_2",
		TaskID:        cycle.ID,
		Status:        task.AttemptStatusQueued,
		AttemptNumber: 2,
		CreatedAt:     now.Add(-5 * time.Minute),
	}

	for _, item := range []*task.Task{earlier, cycle} {
		if err := taskStore.CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for _, att := range []*task.TaskAttempt{earlierAttempt, verifierAttempt} {
		if err := taskStore.CreateAttempt(ctx, att); err != nil {
			t.Fatal(err)
		}
	}

	claimed, _, err := runnerStore.ClaimNextQueuedAttempt(ctx, "convoy-runner", 10*time.Second, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatalf("claim failed: %v", err)
	}
	if claimed == nil {
		t.Fatal("expected an attempt to be claimed")
	}
	if claimed.ID != verifierAttempt.ID {
		t.Fatalf("verifier %s of an in-flight cycle should win a short race, got %s", verifierAttempt.ID, claimed.ID)
	}
}

func TestQueueOrderTimeBonusIsBounded(t *testing.T) {
	created := time.Date(2026, 12, 3, 14, 4, 56, 0, time.UTC)
	if got := QueueOrderTime(created, 1); !got.Equal(created) {
		t.Fatalf("first attempt must not be discounted, got %v", got)
	}
	if got := QueueOrderTime(created, 4); !got.Equal(created.Add(-ContinuationPriorityBonus)) {
		t.Fatalf("continuation discount = %v, want %v", created.Sub(got), ContinuationPriorityBonus)
	}
}
