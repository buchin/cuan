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
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,read_only,state,available_at,expires_at,created_at,updated_at,lease_until)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'source-request','agy','hash',$7,TRUE,'started',$8,$9,$8,$8,$10)`,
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
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,read_only,state,available_at,expires_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'source-request','agy','hash',$7,TRUE,'started',$8,$9,$8,$8)`,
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
	if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,read_only,state,available_at,expires_at,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,'owner',$6,'req2','agy','hash',$7,TRUE,'started',$8,$9,$8,$8)`,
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

// Lane affinity must not hold a project's code lane for a preferred task
// whose next launch is future-dated by a quota/stall backoff: that task
// cannot use the lane yet, so the hold only idles the runner beside ready
// queued work. Production measured exactly that idle window (15 minutes)
// after a quota refusal. The control case proves the hold itself survives
// for a preferred task in review with no future launch pending.
func TestAffinityDoesNotHoldLaneWhilePreferredWaitsOnBackoffPostgres(t *testing.T) {
	dsn := envTestDSN(t)
	db := laneLockDB(t, dsn)
	defer db.Close()
	ctx := context.Background()
	now := time.Now().UTC()

	setup := func(t *testing.T, project string, prefStatus string, futureLaunch bool) (prefTaskID, readyAttemptID string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES($1,'Affinity fixture','')`, project); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.ExecContext(ctx, `DELETE FROM projects WHERE id=$1`, project) })
		var room string
		if err := db.QueryRowContext(ctx, `INSERT INTO project_rooms(project_id,title) VALUES($1,'Affinity fixture') RETURNING id::text`, project).Scan(&room); err != nil {
			t.Fatal(err)
		}
		ts := task.NewDBStore(db)

		pref := &task.Task{ID: project + "-pref", ProjectID: project, Title: "Preferred task", Instructions: "Implement approved fixture", Status: prefStatus, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(-10 * time.Minute), UpdatedAt: now}
		if err := ts.CreateTask(ctx, pref); err != nil {
			t.Fatal(err)
		}
		quotaExit := 75
		if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: pref.ID + "-attempt-1", TaskID: pref.ID, AgentName: "agy", RunnerID: "runner-01", Status: task.AttemptStatusFailed, AttemptNumber: 1, ExitCode: &quotaExit, ErrorMessage: "The AI provider reported a usage limit.", CreatedAt: now.Add(-time.Minute)}); err != nil {
			t.Fatal(err)
		}
		if futureLaunch {
			if _, err := db.ExecContext(ctx, `INSERT INTO task_launches(id,task_id,project_id,request_id,attempt_id,owner_id,room_id,source_request_id,agent_id,instructions_hash,revision,state,available_at,expires_at,created_at,updated_at)
				VALUES($1,$2,$3,$4,$5,'owner',$6,'resume-request','agy','hash','','queued',$7,$8,$9,$9)`,
				project+"-launch", pref.ID, project, project+"-req", pref.ID+"-attempt-2", room, now.Add(10*time.Minute), now.Add(time.Hour), now); err != nil {
				t.Fatal(err)
			}
		}

		ready := &task.Task{ID: project + "-ready", ProjectID: project, Title: "Ready queued task", Instructions: "Implement approved fixture", Status: task.TaskStatusQueued, Priority: task.PriorityNormal, ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now.Add(-5 * time.Minute), UpdatedAt: now.Add(-5 * time.Minute)}
		if err := ts.CreateTask(ctx, ready); err != nil {
			t.Fatal(err)
		}
		readyAttemptID = ready.ID + "-attempt"
		if err := ts.CreateAttempt(ctx, &task.TaskAttempt{ID: readyAttemptID, TaskID: ready.ID, AgentName: "agy", Status: task.AttemptStatusQueued, AttemptNumber: 1, CreatedAt: now.Add(-5 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		return pref.ID, readyAttemptID
	}

	rs := NewDBStore(db)

	t.Run("future backoff launch releases the lane", func(t *testing.T) {
		prefID, readyAttemptID := setup(t, "lane-lock-affinity-backoff", task.TaskStatusQueued, true)
		if err := rs.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "affinity-runner", Name: "affinity-runner", Status: StatusIdle}); err != nil {
			t.Fatal(err)
		}
		claimCtx := context.WithValue(ctx, preferredTaskClaimKey{}, prefID)
		claimed, _, err := rs.ClaimNextQueuedAttempt(claimCtx, "affinity-runner", time.Minute, []string{task.ExecutionCategoryCode})
		if err != nil {
			t.Fatal(err)
		}
		if claimed == nil || claimed.ID != readyAttemptID {
			t.Fatalf("ready task not leased while preferred task waits on backoff: %+v", claimed)
		}
	})

	t.Run("review hold survives without a future launch", func(t *testing.T) {
		prefID, _ := setup(t, "lane-lock-affinity-review", task.TaskStatusReview, false)
		claimCtx := context.WithValue(ctx, preferredTaskClaimKey{}, prefID)
		claimed, _, err := rs.ClaimNextQueuedAttempt(claimCtx, "affinity-runner", time.Minute, []string{task.ExecutionCategoryCode})
		if err != nil {
			t.Fatal(err)
		}
		if claimed != nil {
			t.Fatalf("lane affinity hold broken for in-review preferred task: claimed %s", claimed.ID)
		}
	})
}

func TestExternalRunnerClaimsOnlyTransferableVerificationPostgres(t *testing.T) {
	db := laneLockDB(t, envTestDSN(t))
	defer db.Close()
	ctx := context.Background()
	_, verification := laneLockFixture(t, db, "lane-lock-transfer", time.Now().UTC())
	if _, err := db.ExecContext(ctx, `UPDATE task_attempts SET status='queued' WHERE id=$1`, verification); err != nil {
		t.Fatal(err)
	}
	store := NewDBStore(db)
	const worker = "transfer-runner"
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: worker, Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	lanes := []string{task.ExecutionCategoryReadOnly}
	if claim, _, err := store.ClaimNextQueuedAttempt(WithExternalVerification(ctx, false, "lane-lock-transfer"), worker, time.Minute, lanes); err != nil || claim != nil {
		t.Fatalf("legacy external worker should leave verification queued: %+v %v", claim, err)
	}

	if claim, _, err := store.ClaimNextQueuedAttempt(WithExternalVerification(ctx, true, "another-project"), worker, time.Minute, lanes); err != nil || claim != nil {
		t.Fatalf("external worker should leave other projects' verification queued: %+v %v", claim, err)
	}

	// Legacy non-isolated verification uses the original task checkout and
	// cannot be moved to a remote worker by reconstructing only its commit.
	if _, err := db.ExecContext(ctx, `UPDATE task_launches SET revision=replace(revision, '"isolated_workspace":true', '"isolated_workspace":false') WHERE attempt_id=$1`, verification); err != nil {
		t.Fatal(err)
	}
	if claim, _, err := store.ClaimNextQueuedAttempt(WithExternalVerification(ctx, true, "lane-lock-transfer"), worker, time.Minute, lanes); err != nil || claim != nil {
		t.Fatalf("original-checkout verification should stay local: %+v %v", claim, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE task_launches SET revision=replace(revision, '"isolated_workspace":false', '"isolated_workspace":true') WHERE attempt_id=$1`, verification); err != nil {
		t.Fatal(err)
	}
	if claim, _, err := store.ClaimNextQueuedAttempt(WithExternalVerification(ctx, true, "lane-lock-transfer"), worker, time.Minute, lanes); err != nil || claim == nil || claim.ID != verification {
		t.Fatalf("transfer-capable worker should claim isolated verification: %+v %v", claim, err)
	}
}
