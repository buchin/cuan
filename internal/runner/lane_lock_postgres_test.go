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

// The observation slot must also free its owner task's own implementation from
// the project's git lane. A task whose verification is running is still listed
// in status "doing" with its historical code category, so the deployment lock
// kept every queued code task waiting behind a read-only attempt for hours. The
// live case: one task's verification sat queued behind six code tasks that were
// themselves waiting on that same verification's lane.
func TestObservationWaitsForNoProjectCodeLanePostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-observe"
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	var room string
	if err := db.QueryRowContext(ctx, `INSERT INTO project_rooms(project_id,title) VALUES($1,'Lane fixture') RETURNING id::text`, project).Scan(&room); err != nil {
		t.Fatal(err)
	}

	ts := task.NewDBStore(db)

	// The source task is still "doing" because its verification is the current
	// stage; it must not keep holding the git lane.
	source := &task.Task{ID: project + "-source", ProjectID: project, Title: "Implement approved fixture", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, source); err != nil {
		t.Fatal(err)
	}
	verificationAttempt := source.ID + "-verify"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: verificationAttempt, TaskID: source.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 2, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	proof, err := json.Marshal(task.VerificationIntent{
		IsolatedWorkspace:   true,
		SourceAttemptID:     source.ID + "-impl",
		SourceCommit:        "0123456789012345678901234567890123456789",
		InstructionsHash:    task.LaunchInstructionsHash(source.Instructions),
		OwnerID:             "owner",
		RoomID:              room,
		SourceRequestID:     "source-request",
		AssessmentRequestID: "assessment-request",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,state,available_at,expires_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'source-request','agy','hash',$7,'started',$8,$9,$8,$8)`,
		project+"-verify-launch", source.ID, project, verificationAttempt, verificationAttempt, room, task.VerificationIntentMarker+string(proof), now.Add(time.Minute), now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "observer", Name: "observer", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, claimedTask, err := rs.ClaimNextQueuedAttempt(ctx, "observer", time.Minute, []string{task.ExecutionCategoryCode, task.ExecutionCategoryReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimedTask == nil {
		t.Fatal("a queued read-only verification must not wait behind the git lane its own task holds")
	}
	if claimed.ID != verificationAttempt {
		t.Fatalf("claimed %s want the verification attempt %s", claimed.ID, verificationAttempt)
	}
}

// A read-only observation writes nothing, so it must not wait behind another
// task's implementation. In the live case the queue held six code tasks, one of
// them running, and a finished task's verification waited behind all of them.
// The observation stages work from an isolated snapshot, so running one beside
// an implementation cannot corrupt either working tree.
func TestObservationDoesNotWaitBehindAnotherTaskPostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-cross-task"
	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	var room string
	if err := db.QueryRowContext(ctx, `INSERT INTO project_rooms(project_id,title) VALUES($1,'Lane fixture') RETURNING id::text`, project).Scan(&room); err != nil {
		t.Fatal(err)
	}
	ts := task.NewDBStore(db)

	// Another task's implementation is running and holds the git lane.
	other := &task.Task{ID: project + "-other", ProjectID: project, Title: "Fix the terminal layout", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: other.ID + "-attempt", TaskID: other.ID, AgentName: "agy", RunnerID: "writer", Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,state,available_at,expires_at,created_at,updated_at,lease_until)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'req','agy','hash','',$7,$8,$9,$8,$8,$9)`,
		other.ID+"-launch", other.ID, project, other.ID+"-attempt", other.ID+"-attempt", room, "started", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// A different task's verification is waiting.
	source := &task.Task{ID: project + "-done", ProjectID: project, Title: "Show project name", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)}
	if err := ts.CreateTask(ctx, source); err != nil {
		t.Fatal(err)
	}
	verificationAttempt := source.ID + "-verify"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: verificationAttempt, TaskID: source.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 2, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	proof, err := json.Marshal(task.VerificationIntent{
		IsolatedWorkspace: true, SourceAttemptID: source.ID + "-impl",
		SourceCommit:     "0123456789012345678901234567890123456789",
		InstructionsHash: task.LaunchInstructionsHash(source.Instructions),
		OwnerID:          "owner", RoomID: room, SourceRequestID: "req2", AssessmentRequestID: "assess2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,state,available_at,expires_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'req2','agy','hash',$7,'started',$8,$9,$8,$8)`,
		source.ID+"-verify-launch", source.ID, project, verificationAttempt, verificationAttempt, room, task.VerificationIntentMarker+string(proof), now.Add(time.Minute), now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "observer2", Name: "observer2", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := rs.ClaimNextQueuedAttempt(ctx, "observer2", time.Minute, []string{task.ExecutionCategoryCode, task.ExecutionCategoryReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil {
		t.Fatal("a read-only verification must not wait behind another task's implementation")
	}
	if claimed.ID != verificationAttempt {
		t.Fatalf("claimed %s want the verification attempt %s", claimed.ID, verificationAttempt)
	}
}

// A task parked in review (or any non-terminal status) with no live execution
// must not hold the project's code lane. Bookkeeping activities bump the task's
// updated_at, which used to re-arm the affinity window forever and starve every
// queued task in the project (observed live: one review task blocked the whole
// queue while the runner was otherwise idle).
func TestParkedReviewTaskDoesNotStarveProjectCodeLanePostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-review"

	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })

	ts := task.NewDBStore(db)

	// A code task awaiting review: no running attempt, no live launch, but very
	// recently touched by activity bookkeeping.
	parked := &task.Task{ID: project + "-parked", ProjectID: project, Title: "Approved work awaiting review", Instructions: "Implement approved fixture", Status: task.TaskStatusReview, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, parked); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: parked.ID + "-attempt", TaskID: parked.ID, AgentName: "agy", RunnerID: "runner-01", Status: task.AttemptStatusSucceeded, AttemptNumber: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	queued := &task.Task{ID: project + "-queued", ProjectID: project, Title: "Fix frontend bug", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute)}
	if err := ts.CreateTask(ctx, queued); err != nil {
		t.Fatal(err)
	}
	queuedAttemptID := queued.ID + "-attempt"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: queuedAttemptID, TaskID: queued.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "review-lane-runner", Name: "review-lane-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, claimedTask, err := rs.ClaimNextQueuedAttempt(ctx, "review-lane-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimedTask == nil {
		t.Fatal("a task parked in review with no live execution must not block the project's queued code task")
	}
	if claimed.ID != queuedAttemptID {
		t.Fatalf("claimed %s want %s", claimed.ID, queuedAttemptID)
	}
}

// A dead runner leaves its attempt marked running with an expired lease. That
// zombie attempt must not hold the project's code lane: the queued task must be
// claimable immediately instead of waiting for the reaper to fail the attempt.
func TestExpiredRunningAttemptDoesNotHoldCodeLanePostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-dead-runner"

	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })

	ts := task.NewDBStore(db)

	// A code task whose runner died: attempt still marked running, but its lease
	// already expired.
	dead := &task.Task{ID: project + "-dead", ProjectID: project, Title: "Abandoned implementation", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, dead); err != nil {
		t.Fatal(err)
	}
	expired := now.Add(-5 * time.Minute)
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: dead.ID + "-attempt", TaskID: dead.ID, AgentName: "agy", RunnerID: "dead-runner", Status: task.AttemptStatusRunning, AttemptNumber: 1, LeaseExpiresAt: &expired, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	queued := &task.Task{ID: project + "-queued", ProjectID: project, Title: "Fix frontend bug", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute)}
	if err := ts.CreateTask(ctx, queued); err != nil {
		t.Fatal(err)
	}
	queuedAttemptID := queued.ID + "-attempt"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: queuedAttemptID, TaskID: queued.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "dead-lane-runner", Name: "dead-lane-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, claimedTask, err := rs.ClaimNextQueuedAttempt(ctx, "dead-lane-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimedTask == nil {
		t.Fatal("a running attempt with an expired lease must not block the project's queued code task")
	}
	if claimed.ID != queuedAttemptID {
		t.Fatalf("claimed %s want %s", claimed.ID, queuedAttemptID)
	}
}

// Two projects use separate workspaces and repositories, so a writable
// execution in one must not stop a queued code task in another. The old
// scheduler capped the code lane at one per runner across every project, so a
// long run in one project starved the rest of the host (observed live: cloke
// waited behind a dojo task with no shared files at all).
func TestCodeLaneRunsDifferentProjectsInParallelPostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	busyProject := "lane-lock-busy-project"
	queuedProject := "lane-lock-queued-project"

	for _, project := range []string{busyProject, queuedProject} {
		if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
			t.Fatal(err)
		}
		project := project
		t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })
	}

	ts := task.NewDBStore(db)

	running := &task.Task{ID: busyProject + "-running", ProjectID: busyProject, Title: "Implement approved fixture", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, running); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: running.ID + "-attempt", TaskID: running.ID, AgentName: "agy", RunnerID: "parallel-runner", Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	queued := &task.Task{ID: queuedProject + "-queued", ProjectID: queuedProject, Title: "Fix frontend bug", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(time.Minute), UpdatedAt: now.Add(time.Minute)}
	if err := ts.CreateTask(ctx, queued); err != nil {
		t.Fatal(err)
	}
	queuedAttemptID := queued.ID + "-attempt"
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: queuedAttemptID, TaskID: queued.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	rs := NewDBStore(db)
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "parallel-runner", Name: "parallel-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, claimedTask, err := rs.ClaimNextQueuedAttempt(ctx, "parallel-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimedTask == nil {
		t.Fatal("a writable code execution in another project must not block this project's queued code task")
	}
	if claimed.ID != queuedAttemptID {
		t.Fatalf("claimed %s want %s", claimed.ID, queuedAttemptID)
	}
}

// Same project, same runner: the git deployment lane still serializes two
// writable executions so they cannot fight over one working tree.
func TestCodeLaneStillSerializesSameProjectPostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	project := "lane-lock-same-project"

	if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Lane fixture','')`, project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })

	ts := task.NewDBStore(db)
	running := &task.Task{ID: project + "-running", ProjectID: project, Title: "Implement approved fixture", Instructions: "Implement approved fixture", Status: task.TaskStatusDoing, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
	if err := ts.CreateTask(ctx, running); err != nil {
		t.Fatal(err)
	}
	if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: running.ID + "-attempt", TaskID: running.ID, AgentName: "agy", RunnerID: "same-runner", Status: task.AttemptStatusRunning, AttemptNumber: 1, CreatedAt: now}); err != nil {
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
	if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "same-runner", Name: "same-runner", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := rs.ClaimNextQueuedAttempt(ctx, "same-runner", time.Minute, []string{task.ExecutionCategoryCode})
	if err != nil {
		t.Fatal(err)
	}
	if claimed != nil {
		t.Fatalf("two writable executions in one project must stay serialized, claimed %s", claimed.ID)
	}
}
