package runner

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

func TestCodeClaimGraceMemory(t *testing.T) {
	tasks := task.NewMemoryStore()
	codeClaimGraceContract(t, tasks, NewMemoryStore(tasks), "preferred-project")
}

func codeClaimGraceContract(t *testing.T, tasks task.Store, workers Store, project string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, id := range []string{"offload-local", "offload-external"} {
		if err := workers.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: id, Status: StatusIdle}); err != nil {
			t.Fatal(err)
		}
	}
	for _, fixture := range []struct {
		id, lane string
	}{
		{"offload-code", task.ExecutionCategoryCode},
		{"offload-ops", task.ExecutionCategoryOps},
	} {
		item := &task.Task{ID: fixture.id, ProjectID: project, Title: fixture.id, Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: fixture.lane, CreatedAt: now, UpdatedAt: now}
		if err := tasks.CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		if err := tasks.CreateAttempt(ctx, &task.TaskAttempt{ID: fixture.id + "-attempt", TaskID: fixture.id, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(claimCtx context.Context, runnerID, lane, want string) {
		t.Helper()
		attempt, _, err := workers.ClaimNextQueuedAttempt(claimCtx, runnerID, time.Minute, []string{lane})
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if attempt != nil {
			got = attempt.TaskID
		}
		if got != want {
			t.Fatalf("runner %s in %s lane claimed %q, want %q", runnerID, lane, got, want)
		}
	}
	grace := WithCodeClaimGrace(ctx, project, now.Add(-15*time.Second))
	claim(grace, "offload-local", task.ExecutionCategoryCode, "")
	claim(grace, "offload-local", task.ExecutionCategoryOps, "offload-ops")
	claim(ctx, "offload-external", task.ExecutionCategoryCode, "offload-code")

	// If the preferred runner doesn't claim, the same local runner can still
	// claim as soon as the attempt ages out of the grace period.
	item := &task.Task{ID: "offload-fallback", ProjectID: project, Title: "Fallback", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := tasks.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := tasks.CreateAttempt(ctx, &task.TaskAttempt{ID: "offload-fallback-attempt", TaskID: item.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(-20 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	code, err := tasks.GetAttempt(ctx, "offload-code-attempt")
	if err != nil {
		t.Fatal(err)
	}
	code.Status = task.AttemptStatusSucceeded
	if err := tasks.UpdateAttempt(ctx, code); err != nil {
		t.Fatal(err)
	}
	itemCode, err := tasks.GetTask(ctx, "offload-code")
	if err != nil {
		t.Fatal(err)
	}
	itemCode.Status = task.TaskStatusDone
	if err := tasks.UpdateTask(ctx, itemCode); err != nil {
		t.Fatal(err)
	}
	claim(grace, "offload-local", task.ExecutionCategoryCode, "offload-fallback")
}
