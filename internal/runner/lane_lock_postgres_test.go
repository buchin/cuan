package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	database "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// A read-only verification launch borrows the task's historical code lane but
// never writes the repository, so it must not serialize the project's git
// deployment lock. Otherwise one long verification starves every queued code
// task in that project for its whole execution window.
func laneLockFixture(t *testing.T, db *sql.DB, project string, queuedAt time.Time) (queuedAttemptID string, verificationAttemptID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })
	var room string
	if err := db.QueryRowContext(ctx, `INSERT INTO project_rooms(project_id,title) VALUES($1,'Lane fixture') RETURNING id::text`, project).Scan(&room); err != nil {
		t.Fatal(err)
	}

	ts := task.NewDBStore(db)

	// Running code task whose verification stage holds the lane today.
	source := &task.Task{ID: project + "-source", ProjectID: project, Title: "Implement approved fixture", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: queuedAt, UpdatedAt: queuedAt}
	if err := ts.CreateTask(ctx, source); err != nil {
		t.Fatal(err)
	}
	verificationAttemptID = source.ID + "-verify"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: verificationAttemptID, TaskID: source.ID, AgentName: "agy", RunnerID: "verify-runner", Status: task.AttemptStatusRunning, AttemptNumber: 2, CreatedAt: queuedAt}); err != nil {
		t.Fatal(err)
	}
	proof, err := json.Marshal(task.VerificationIntent{
		IsolatedWorkspace:      true,
		SourceAttemptID:        source.ID + "-impl",
		SourceCommit:           "0123456789012345678901234567890123456789",
		InstructionsHash:       task.LaunchInstructionsHash(source.Instructions),
		OwnerID:                "owner",
		RoomID:                 room,
		SourceRequestID:        "source-request",
		AssessmentRequestID:    "assessment-request",
		SourceVerificationHash: "hash",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,state,available_at,expires_at,created_at,updated_at,lease_until)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'source-request','agy','hash',$7,'started',$8,$9,$8,$8,$10)`,
		project+"-launch", source.ID, project, verificationAttemptID, verificationAttemptID, room, task.VerificationIntentMarker+string(proof), queuedAt, queuedAt.Add(time.Hour), queuedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// Queued code task in the same project that should be claimable.
	queued := &task.Task{ID: project + "-queued", ProjectID: project, Title: "Fix frontend bug", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: queuedAt.Add(time.Minute), UpdatedAt: queuedAt.Add(time.Minute)}
	if err := ts.CreateTask(ctx, queued); err != nil {
		t.Fatal(err)
	}
	queuedAttemptID = queued.ID + "-attempt"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: queuedAttemptID, TaskID: queued.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: queuedAt.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	return queuedAttemptID, verificationAttemptID
}

func laneLockDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := database.Run(ctx, db, "up"); err != nil {
		t.Fatal(err)
	}
	// A previous run can be killed before its cleanup, leaving tasks behind that
	// this fixture would then mistake for its own. Start from a clean slice.
	if _, err := db.ExecContext(ctx, `DELETE FROM projects WHERE id LIKE 'lane-lock-%'`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestVerificationLaneDoesNotStarveProjectCodeLanePostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	project := "lane-lock-readonly"
	queuedAttemptID, _ := laneLockFixture(t, db, project, time.Now().UTC())

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "code-runner", Name: "code-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, claimedTask, err := rs.ClaimNextQueuedAttempt(ctx, "code-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimedTask == nil {
		t.Fatal("a running read-only verification must not block the project's queued code task")
	}
	if claimed.ID != queuedAttemptID {
		t.Fatalf("claimed %s want %s", claimed.ID, queuedAttemptID)
	}
}

// The git deployment lock still has to serialize two real code executions.
func TestRealCodeLaneRemainsSerializedPostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-code"
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })

	ts := task.NewDBStore(db)
	running := &task.Task{ID: project + "-running", ProjectID: project, Title: "Implement approved fixture", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, running); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: running.ID + "-attempt", TaskID: running.ID, AgentName: "agy", RunnerID: "other-runner", Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	queued := &task.Task{ID: project + "-queued", ProjectID: project, Title: "Fix frontend bug", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute)}
	if err := ts.CreateTask(ctx, queued); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: queued.ID + "-attempt", TaskID: queued.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "second-runner", Name: "second-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := rs.ClaimNextQueuedAttempt(ctx, "second-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed != nil {
		t.Fatalf("two real code executions must not run concurrently, claimed %s", claimed.ID)
	}
}

func envTestDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("CUAN_EXECUTION_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	return dsn
}
