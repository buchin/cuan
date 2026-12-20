package runner

import (
	"context"
	"database/sql"
	"errors"
	database "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
	_ "github.com/jackc/pgx/v5/stdlib"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestExecutionLifecyclePostgres(t *testing.T) {
	dsn := os.Getenv("CUAN_EXECUTION_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Hostname() != "127.0.0.1" || !strings.HasPrefix(u.Path, "/cuan_execution_") {
		t.Fatal("dedicated loopback cuan_execution_* database required")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err = database.Run(ctx, db, "up"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('execution-project','Execution fixture','')`); err != nil {
		t.Fatal(err)
	}
	ts := task.NewDBStore(db)
	rs := NewDBStore(db)
	svc := NewService(rs, ts)
	now := time.Now().UTC()
	item := &task.Task{ID: "sql-execution", ProjectID: "execution-project", Title: "Scoped change", Instructions: "Check output", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, Summary: "Scoped work complete", CompleteNote: "Fixture output verified", DoDChecklist: []task.DoDItem{{Text: "Output", Completed: true, Evidence: "Actual fixture output matched"}}, CreatedAt: now, UpdatedAt: now}
	if err = ts.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	const revision = "Verify the corrected result against the saved acceptance criteria."
	a, err := task.NewService(ts, nil).CreateAttempt(ctx, item.ID, "owner", task.CreateAttemptRequest{
		RunnerID: "cuan-runner", AgentName: "agy", InitializeQueuedTask: true,
		PreserveQueuedReport: true, QueuedRevision: revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "sql-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claim, err := svc.Claim(ctx, ClaimTaskRequest{RunnerID: "sql-runner"}, time.Minute)
	if err != nil || claim.Attempt == nil {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if claim.Attempt.QueuedRevision != revision {
		t.Fatal("claimed attempt lost its saved revision")
	}
	if claim.Attempt.ExecutionDeadline == nil || claim.Attempt.StartedAt == nil || claim.Attempt.ExecutionDeadline.Sub(*claim.Attempt.StartedAt) != 60*time.Minute {
		t.Fatalf("missing shared deadline: %+v", claim.Attempt)
	}
	persisted, err := ts.GetAttempt(ctx, a.ID)
	if err != nil || persisted.ExecutionDeadline == nil {
		t.Fatalf("deadline persistence: %+v %v", persisted, err)
	}
	if _, err = rs.RenewLease(ctx, a.ID, "foreign", time.Minute); !errors.Is(err, task.ErrAttemptFinal) {
		t.Fatalf("foreign heartbeat accepted: %v", err)
	}
	summary := "Scoped work checked in SQL transaction"
	if _, err = task.NewService(ts, nil).ReportAgent(ctx, item.ID, a.ID, "agy", task.AgentReport{State: "progress", Summary: &summary, Progress: "Validated fixture output"}); err != nil {
		t.Fatal(err)
	}
	req := lifecycleResult()
	req.RunnerID = "sql-runner"
	req.TestSummary = "Project verification: SQL fixture passed"
	req.CommitSHA, req.DiffSummary = strings.Repeat("a", 40), "fixture.go | 1 +"
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			other := NewService(NewDBStore(db), task.NewDBStore(db))
			_, e := other.Complete(ctx, a.ID, req)
			results <- e
		}()
	}
	accepted := 0
	for i := 0; i < 2; i++ {
		e := <-results
		if e == nil {
			accepted++
		} else if !errors.Is(e, task.ErrAttemptFinal) && !errors.Is(e, task.ErrRequestConflict) {
			t.Fatal(e)
		}
	}
	if accepted != 1 {
		t.Fatalf("concurrent SQL completions accepted %d times", accepted)
	}
	activities, err := ts.ListActivities(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	evidence := task.AttemptVerificationEvidence(&task.TaskDetailResponse{Task: *item, LatestAttempt: a, Activities: activities})
	if evidence.Current != req.TestSummary || evidence.AttemptID != a.ID {
		t.Fatalf("SQL completion lost bound verification: %+v", evidence)
	}
	currentTask, err := ts.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	currentAttempt, err := ts.GetAttempt(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	changes := task.AttemptChangeEvidence(&task.TaskDetailResponse{Task: *currentTask, LatestAttempt: currentAttempt, Activities: activities})
	if changes.RunnerChangeRecord == nil || changes.ResultCommit != req.CommitSHA || changes.Summary != req.DiffSummary || changes.AttemptID != a.ID {
		t.Fatal("SQL completion lost bound change evidence", changes)
	}
	verificationCount := 0
	for _, activity := range activities {
		if activity.ActivityType == task.ActivityTypeRunnerVerification {
			verificationCount++
		}
	}
	if verificationCount != 1 {
		t.Fatalf("SQL completion persisted %d verification records", verificationCount)
	}
	after, err := ts.GetTask(ctx, item.ID)
	if err != nil || after.Status != task.TaskStatusDone || after.DoDChecklist[0].Evidence == "" {
		t.Fatalf("atomic completion: %+v %v", after, err)
	}
	if _, err = svc.Complete(ctx, a.ID, req); !errors.Is(err, task.ErrAttemptFinal) {
		t.Fatalf("duplicate completion accepted: %v", err)
	}
	if _, err = rs.RenewLease(ctx, a.ID, req.RunnerID, time.Minute); !errors.Is(err, task.ErrAttemptFinal) {
		t.Fatalf("ended lease revived: %v", err)
	}
	// Expired ownership must not let a delayed success write a task result.
	second := &task.Task{ID: "sql-expired", ProjectID: item.ProjectID, Title: "Expired", Instructions: "Preserve state", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, CreatedAt: now, UpdatedAt: now}
	if err = ts.CreateTask(ctx, second); err != nil {
		t.Fatal(err)
	}
	expiry, deadline := now.Add(-time.Minute), now.Add(time.Minute)
	expired := &task.TaskAttempt{ID: "sql-expired-attempt", TaskID: second.ID, AgentName: "agy", RunnerID: "sql-runner", Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: now, LeaseExpiresAt: &expiry, ExecutionDeadline: &deadline}
	if err = ts.CreateAttempt(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Complete(ctx, expired.ID, req); !errors.Is(err, task.ErrAttemptFinal) {
		t.Fatalf("expired completion: %v", err)
	}
	if _, err = rs.MarkInterruptedLeases(ctx); err != nil {
		t.Fatal(err)
	}
	blocked, _ := ts.GetTask(ctx, second.ID)
	if blocked.Status != task.TaskStatusBlocked {
		t.Fatalf("expired lease not blocked: %s", blocked.Status)
	}
	// Migration is additive and reversible without changing task/attempt history.
	if _, err = db.ExecContext(ctx, `ALTER TABLE task_attempts DROP COLUMN execution_deadline; ALTER TABLE task_attempts ADD COLUMN execution_deadline TIMESTAMPTZ`); err != nil {
		t.Fatal(err)
	}
	legacy, err := ts.GetAttempt(ctx, a.ID)
	if err != nil || legacy.Status != task.AttemptStatusSucceeded {
		t.Fatalf("legacy row lost: %+v %v", legacy, err)
	}
	queuedLaunchClaimPostgresContract(t, db)
	t.Run("pause fences claims without changing other runners", func(t *testing.T) {
		const project, primary, fallback = "lifecycle-pause-project", "lifecycle-primary", "lifecycle-fallback"
		if _, err := db.ExecContext(ctx, `INSERT INTO projects(id, name, repo_url) VALUES($1,'Pause fixture','')`, project); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{primary, fallback} {
			if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: id, Status: StatusIdle}); err != nil {
				t.Fatal(err)
			}
		}
		item := &task.Task{ID: "lifecycle-pause-task", ProjectID: project, Title: "Pause fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
		if err := ts.CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: "lifecycle-pause-attempt", TaskID: item.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := rs.UpdateClaimPause(ctx, primary, func(paused, busy bool) (bool, error) {
			if paused || busy {
				t.Fatal("new runner is not idle")
			}
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: primary, Status: StatusIdle}); err != nil {
			t.Fatal(err)
		}
		info, err := rs.GetRunner(ctx, primary)
		if err != nil || !info.ClaimsPaused {
			t.Fatalf("heartbeat erased pause: %+v %v", info, err)
		}
		claimCtx := context.WithValue(ctx, preferredTaskClaimKey{}, item.ID)
		if attempt, _, err := rs.ClaimNextQueuedAttempt(claimCtx, primary, time.Minute); err != nil || attempt != nil {
			t.Fatalf("paused runner got a claim: %+v %v", attempt, err)
		}
		attempt, _, err := rs.ClaimNextQueuedAttempt(claimCtx, fallback, time.Minute)
		if err != nil || attempt == nil || attempt.TaskID != item.ID {
			t.Fatalf("fallback did not claim: %+v %v", attempt, err)
		}
		if err := rs.UpdateClaimPause(ctx, fallback, func(paused, busy bool) (bool, error) {
			if !busy {
				t.Fatal("an active claim was not detected")
			}
			return paused, nil
		}); err != nil {
			t.Fatal(err)
		}
		attempt.Status = task.AttemptStatusSucceeded
		if err := ts.UpdateAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
		item.Status = task.TaskStatusDone
		if err := ts.UpdateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("optional code runner", func(t *testing.T) {
		const project = "optional-code-runner"
		if _, err := db.ExecContext(ctx, `INSERT INTO projects(id, name, repo_url) VALUES($1,'Offload fixture','')`, project); err != nil {
			t.Fatal(err)
		}
		codeClaimGraceContract(t, ts, rs, project)
	})

}
