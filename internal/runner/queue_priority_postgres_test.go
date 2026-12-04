package runner

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/task"
)

// The production scheduler is the PostgreSQL claim query, so the fairness bound
// has to be proven there too. Same shape as the live incident: a first attempt
// that has waited for hours must be claimed before a retry of another task that
// keeps re-entering the queue.
func TestRetryDoesNotStarveOlderFirstAttemptPostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-retry-fairness"
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Fairness fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })

	ts := task.NewDBStore(db)

	waiting := &task.Task{ID: project + "-waiting", ProjectID: project, Title: "Terminal layout fix", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(-10 * time.Hour), UpdatedAt: now.Add(-10 * time.Hour)}
	if err := ts.CreateTask(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	waitingAttemptID := waiting.ID + "-attempt"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: waitingAttemptID, TaskID: waiting.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(-10 * time.Hour)}); err != nil {
		t.Fatal(err)
	}

	// A separate project, because the code lane serializes within one project
	// and the fairness question is about the queue, not the lane lock.
	otherProject := project + "-other"
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Fairness fixture other','')`, otherProject); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, otherProject) })
	looping := &task.Task{ID: project + "-looping", ProjectID: otherProject, Title: "Room split revamp", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(-11 * time.Hour), UpdatedAt: now}
	if err := ts.CreateTask(ctx, looping); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: looping.ID + "-attempt", TaskID: looping.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 10, CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "fairness-runner", Name: "fairness-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := rs.ClaimNextQueuedAttempt(ctx, "fairness-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil {
		t.Fatal("expected a queued attempt to be claimable")
	}
	if claimed.ID != waitingAttemptID {
		t.Fatalf("retry %s (attempt #%d) overtook a first attempt that had waited 10h (%s)", claimed.ID, claimed.AttemptNumber, waitingAttemptID)
	}
}
