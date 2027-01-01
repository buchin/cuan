package server

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
)

func TestZombieReaper_ReconcilesDeadProcessAndUnblocksProjectLane(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectID := "proj-zombie-test"
	taskID := "task-zombie-1"

	// 1. Create a task in doing status directly in store
	err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Zombie task",
		Instructions:      "Fix something",
		Status:            task.TaskStatusDoing,
		ProjectID:         projectID,
		ProjectIDs:        []string{projectID},
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// 2. Create a launch, claim it, and set its state to 'started' before the attempt runs
	now := time.Now().UTC()
	l1, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           taskID,
		ProjectID:        projectID,
		RequestID:        "req-orphan-1",
		SourceRequestID:  "req-source-orphan-1",
		OwnerID:          "owner",
		RoomID:           "room-1",
		AgentID:          "agent-1",
		InstructionsHash: task.LaunchInstructionsHash("Fix something"),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("failed to create launch: %v", err)
	}
	claimed, err := s.taskSvc.ClaimLaunch(ctx, now, "worker-1", l1.ID)
	if err != nil || claimed == nil {
		t.Fatalf("failed to claim launch: %v", err)
	}
	if err := s.taskSvc.FinishLaunch(ctx, claimed.ID, claimed.LeaseToken, "started", now, ""); err != nil {
		t.Fatalf("failed to start launch: %v", err)
	}

	// 3. Create an attempt with status 'running'
	attempt, err := s.taskSvc.CreateAttempt(ctx, taskID, "tester", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	attempt, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "tester", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	})
	if err != nil {
		t.Fatalf("failed to update attempt status to running: %v", err)
	}

	// 4. In terminal manager, simulate that the project has an active session pointing to this task
	// But without a running OS process
	_, _ = s.terminalManager.AcquireProjectExecutionLease(projectID)

	// Check that the project lane is currently considered active/blocked
	laneActive, err := s.taskSvc.IsProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, "")
	if err != nil || !laneActive {
		t.Fatalf("expected project lane to be active/blocked before reaper, got active=%v, err=%v", laneActive, err)
	}

	// 5. Trigger ReconcileZombies
	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies returned error: %v", err)
	}

	// 6. Verify attempt was marked as failed
	reapedAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get reaped attempt: %v", err)
	}
	if reapedAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("expected attempt status 'failed', got '%s'", reapedAttempt.Status)
	}

	// 7. A failed execution leaves the task blocked for recovery.
	reapedTask, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("failed to get reaped task: %v", err)
	}
	if reapedTask.Status != task.TaskStatusBlocked {
		t.Fatalf("expected task status 'blocked', got '%s'", reapedTask.Status)
	}

	// 8. Verify launch was marked as stopped
	reapedLaunch, err := s.taskSvc.GetLaunch(ctx, l1.ID)
	if err != nil {
		t.Fatalf("failed to get reaped launch: %v", err)
	}
	if reapedLaunch.State != "stopped" {
		t.Fatalf("expected launch state 'stopped', got '%s'", reapedLaunch.State)
	}

	// 9. Verify project lane is now completely UNBLOCKED and open
	laneActiveAfter, err := s.taskSvc.IsProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, "")
	if err != nil {
		t.Fatalf("error checking project lane active: %v", err)
	}
	if laneActiveAfter {
		t.Fatalf("expected project lane to be unblocked/free after reaper, but it is still active")
	}
}

func TestZombieReaper_ReconcilesHardTimeout(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectID := "proj-timeout-test"
	taskID := "task-timeout-1"

	err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Timed out task",
		Instructions:      "Long job",
		Status:            task.TaskStatusDoing,
		ProjectID:         projectID,
		ProjectIDs:        []string{projectID},
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attempt, err := s.taskSvc.CreateAttempt(ctx, taskID, "tester", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}

	// Set attempt startedAt to 25 minutes ago
	oldTime := time.Now().UTC().Add(-25 * time.Minute)
	attempt.Status = task.AttemptStatusRunning
	attempt.CreatedAt = oldTime
	attempt.StartedAt = &oldTime
	_ = s.taskSvc.Store().UpdateAttempt(ctx, attempt)

	// Trigger ReconcileZombies (default timeout 20m)
	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}

	reapedAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if reapedAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("expected timed out attempt to be marked 'failed', got '%s'", reapedAttempt.Status)
	}

	reapedTask, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if reapedTask.Status != task.TaskStatusBlocked {
		t.Fatalf("expected task status 'blocked', got '%s'", reapedTask.Status)
	}

	laneActive, err := s.taskSvc.IsProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, "")
	if err != nil || laneActive {
		t.Fatalf("expected project lane to be unblocked, got active=%v, err=%v", laneActive, err)
	}
}

func TestZombieReaper_PreservesProjectTerminalTask(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectID := "proj-preserve-test"
	taskID := "task-preserve-1"

	// 1. Create a dedicated project terminal task
	err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Terminal · cuan",
		Instructions:      "Interactive terminal",
		Status:            task.TaskStatusDoing,
		ProjectID:         projectID,
		ProjectIDs:        []string{projectID},
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// 2. Create an attempt with status 'running'
	attempt, err := s.taskSvc.CreateAttempt(ctx, taskID, "tester", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	attempt, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "tester", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	})
	if err != nil {
		t.Fatalf("failed to update attempt status to running: %v", err)
	}

	// Simulate expired execution deadline (created hours ago)
	past := time.Now().UTC().Add(-2 * time.Hour)
	attempt.CreatedAt = past
	attempt.ExecutionDeadline = &past
	_ = s.taskSvc.Store().UpdateAttempt(ctx, attempt)

	// 3. Start a persistent project session under the project ID and attach the
	// task to it the way a terminal client does.
	tempDir := t.TempDir()
	sess, err := s.terminalManager.GetOrCreateProjectSession(ctx, projectID, tempDir, "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("failed to create project session: %v", err)
	}
	s.terminalManager.RegisterTaskAlias(taskID, terminal.ProjectSessionKey(projectID))

	// 4. Run ReconcileZombies while project terminal PTY is alive
	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}

	// 5. Verify the attempt and task were NOT reaped, and its lease was renewed
	runningAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if runningAttempt.Status != task.AttemptStatusRunning {
		t.Fatalf("expected running attempt to be preserved, got '%s'", runningAttempt.Status)
	}
	if runningAttempt.LeaseExpiresAt == nil || !runningAttempt.LeaseExpiresAt.After(time.Now().UTC().Add(5*time.Minute)) {
		t.Fatalf("expected a live attached attempt to renew its lease, got %v", runningAttempt.LeaseExpiresAt)
	}

	runningTask, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if runningTask.Status != task.TaskStatusDoing {
		t.Fatalf("expected task status to remain 'doing', got '%s'", runningTask.Status)
	}

	// 6. Now close the project session and verify it is reaped
	_ = sess.Close()
	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}

	reapedAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if reapedAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("expected closed attempt to be marked 'failed', got '%s'", reapedAttempt.Status)
	}
}

func TestZombieReaper_PreservesDecoupledProjectSocketWorker(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectID := "proj-preserve-sock-test"
	taskID := "task-preserve-sock-1"

	// 1. Create a dedicated project terminal task
	err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Terminal · test",
		Instructions:      "Interactive terminal",
		Status:            task.TaskStatusDoing,
		ProjectID:         projectID,
		ProjectIDs:        []string{projectID},
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// 2. Create an attempt with status 'running'
	attempt, err := s.taskSvc.CreateAttempt(ctx, taskID, "tester", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	attempt, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "tester", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	})
	if err != nil {
		t.Fatalf("failed to update attempt status to running: %v", err)
	}

	// Simulate expired execution deadline (created hours ago)
	past := time.Now().UTC().Add(-2 * time.Hour)
	attempt.CreatedAt = past
	attempt.ExecutionDeadline = &past
	_ = s.taskSvc.Store().UpdateAttempt(ctx, attempt)

	// 3. Simulate decoupled project runner Unix domain socket
	sockPath := terminal.ProjectSocketPath(projectID, taskID)
	_ = os.Remove(sockPath)
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("failed to create fake decoupled socket: %v", err)
	}
	defer func() {
		_ = listener.Close()
		_ = os.Remove(sockPath)
	}()
	s.terminalManager.RegisterTaskAlias(taskID, terminal.ProjectSessionKey(projectID, taskID))

	// 4. Run ReconcileZombies while decoupled Unix socket is active
	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}

	// 5. Verify attempt was NOT reaped
	runningAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if _, ok := s.terminalManager.TaskAlias(taskID); !ok {
		t.Fatal("reaper removed the alias for the live task-scoped socket")
	}
	if runningAttempt.Status != task.AttemptStatusRunning {
		t.Fatalf("expected running attempt to be preserved for decoupled socket, got '%s'", runningAttempt.Status)
	}

	runningTask, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if runningTask.Status != task.TaskStatusDoing {
		t.Fatalf("expected task status to remain 'doing', got '%s'", runningTask.Status)
	}
}

// A "Terminal ·" task launched as its own process keeps dying while the
// project's terminal stays open. The project session is shared infrastructure,
// not a heartbeat for this attempt, so the reaper must reclaim it once the
// attempt's own execution is gone even if the deadline was already exceeded.
func TestZombieReaper_ReapsDeadTerminalAttemptWithLiveProjectTerminal(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectID := "proj-dead-attempt-test"
	taskID := "task-dead-attempt-1"

	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Terminal · cuan",
		Instructions:      "Interactive terminal",
		Status:            task.TaskStatusDoing,
		ProjectID:         projectID,
		ProjectIDs:        []string{projectID},
		ExecutionCategory: task.ExecutionCategoryCode,
	}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attempt, err := s.taskSvc.CreateAttempt(ctx, taskID, "tester", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	attempt, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "tester", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	})
	if err != nil {
		t.Fatalf("failed to update attempt status to running: %v", err)
	}
	// The brain process burned through its execution deadline and is no longer
	// running, exactly like a one-shot task-agent launch.
	past := time.Now().UTC().Add(-2 * time.Hour)
	attempt.CreatedAt = past
	attempt.ExecutionDeadline = &past
	_ = s.taskSvc.Store().UpdateAttempt(ctx, attempt)

	// The project terminal itself is still open, and no terminal is attached to
	// this task, so nothing proves the attempt's own execution is alive.
	tempDir := t.TempDir()
	if _, err := s.terminalManager.GetOrCreateProjectSession(ctx, projectID, tempDir, "/bin/sh", 80, 24); err != nil {
		t.Fatalf("failed to create project session: %v", err)
	}

	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}

	reapedAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if reapedAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("expected dead attempt to be reaped, got '%s'", reapedAttempt.Status)
	}

	reapedTask, err := s.taskSvc.Store().GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if reapedTask.Status != task.TaskStatusBlocked {
		t.Fatalf("expected task status 'blocked', got '%s'", reapedTask.Status)
	}

	laneActive, err := s.taskSvc.IsProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, "")
	if err != nil || laneActive {
		t.Fatalf("expected project lane to be released, got active=%v, err=%v", laneActive, err)
	}
}

// A task-agent launch holds its own execution lock even before any terminal
// session exists. That is the attempt's own execution, so the reaper must not
// reclaim it just because no project terminal is open.
func TestZombieReaper_PreservesAttemptWhoseOwnExecutionHoldsLock(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()

	projectID := "proj-locked-attempt-test"
	taskID := "task-locked-attempt-1"

	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:                taskID,
		Title:             "Terminal · cuan",
		Instructions:      "Interactive terminal",
		Status:            task.TaskStatusDoing,
		ProjectID:         projectID,
		ProjectIDs:        []string{projectID},
		ExecutionCategory: task.ExecutionCategoryCode,
	}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	attempt, err := s.taskSvc.CreateAttempt(ctx, taskID, "tester", task.CreateAttemptRequest{
		RunnerID: "local_terminal",
	})
	if err != nil {
		t.Fatalf("failed to create attempt: %v", err)
	}
	if _, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "tester", task.UpdateAttemptRequest{
		Status: task.AttemptStatusRunning,
	}); err != nil {
		t.Fatalf("failed to update attempt status to running: %v", err)
	}
	attempt, err = s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to reload attempt: %v", err)
	}
	past := time.Now().UTC().Add(-2 * time.Hour)
	attempt.CreatedAt = past
	attempt.ExecutionDeadline = &past
	_ = s.taskSvc.Store().UpdateAttempt(ctx, attempt)

	lease, err := s.terminalManager.AcquireTaskExecutionLease(taskID)
	if err != nil {
		t.Fatalf("failed to acquire task execution lease: %v", err)
	}

	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}
	runningAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if runningAttempt.Status != task.AttemptStatusRunning {
		t.Fatalf("expected attempt with live execution lock to be preserved, got '%s'", runningAttempt.Status)
	}
	if runningAttempt.LeaseExpiresAt == nil || !runningAttempt.LeaseExpiresAt.After(time.Now().UTC().Add(5*time.Minute)) {
		t.Fatalf("expected live execution to renew the lease, got %v", runningAttempt.LeaseExpiresAt)
	}

	_ = lease.Close()
	if err := s.ReconcileZombies(ctx); err != nil {
		t.Fatalf("ReconcileZombies failed: %v", err)
	}
	reapedAttempt, err := s.taskSvc.GetAttempt(ctx, attempt.ID)
	if err != nil {
		t.Fatalf("failed to get attempt: %v", err)
	}
	if reapedAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("expected attempt to be reaped after its lock was released, got '%s'", reapedAttempt.Status)
	}
}

// The project-wide terminal socket must never prove an aliased task is alive.
// Production kept a single project shell open while every "Terminal ·" attempt
// on that project had its lease renewed forever: the alias branch resolved the
// project id and then checked the unscoped socket. Only the task's own scoped
// socket is evidence about that task.
func TestZombieReaper_AliasedTaskNeedsItsOwnScopedSocket(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	projectID := fmt.Sprintf("proj-scoped-liveness-%d", time.Now().UnixNano())
	taskID := "task-scoped-liveness-1"

	projectSock := terminal.ProjectSocketPath(projectID)
	_ = os.Remove(projectSock)
	projectListener, err := net.Listen("unix", projectSock)
	if err != nil {
		t.Fatalf("failed to create project-wide socket: %v", err)
	}
	defer func() {
		_ = projectListener.Close()
		_ = os.Remove(projectSock)
	}()

	s.terminalManager.RegisterTaskAlias(taskID, terminal.ProjectSessionKey(projectID, taskID))

	if s.isTaskActiveOnHost(taskID) {
		t.Fatal("a project-wide terminal socket must not prove an aliased task is alive")
	}

	scopedSock := terminal.ProjectSocketPath(projectID, taskID)
	_ = os.Remove(scopedSock)
	scopedListener, err := net.Listen("unix", scopedSock)
	if err != nil {
		t.Fatalf("failed to create task-scoped socket: %v", err)
	}
	defer func() {
		_ = scopedListener.Close()
		_ = os.Remove(scopedSock)
	}()

	if !s.isTaskActiveOnHost(taskID) {
		t.Fatal("the task's own scoped socket must prove it is alive on the host")
	}
}

// Recovery must be able to discover a worker even when no browser or previous
// server recorded its task alias.
func TestZombieReaper_RecoversScopedTerminalWithoutAlias(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	projectID := fmt.Sprintf("proj-no-alias-%d", now.UnixNano())
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        projectID,
		Name:      "No Alias Project",
		LocalPath: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "tester", task.CreateTaskRequest{
		Title: "Terminal · existing worker", ProjectID: projectID, ProjectIDs: []string{projectID},
	})
	if err != nil {
		t.Fatal(err)
	}
	doing := task.TaskStatusDoing
	if _, err = s.taskSvc.UpdateTask(ctx, created.ID, "tester", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "tester", task.CreateAttemptRequest{RunnerID: "local_terminal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "tester", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	sock, err := net.Listen("unix", terminal.ProjectSocketPath(projectID, created.ID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close() })
	if _, exists := s.terminalManager.TaskAlias(created.ID); exists {
		t.Fatal("unexpected alias for the fixture task")
	}
	s.taskSvc.SetLocalAttemptActiveChecker(s.isTaskActiveOnHost)
	if err = s.taskSvc.RecoverStartupLocalAttempts(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.ReconcileZombies(ctx); err != nil {
		t.Fatal(err)
	}
	running, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if running.Status != task.TaskStatusDoing || running.LatestAttempt.Status != task.AttemptStatusRunning || running.LatestAttempt.LeaseExpiresAt == nil {
		t.Fatalf("live worker lost task or running attempt: %s, %+v", running.Status, running.LatestAttempt)
	}
	if err = sock.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.ReconcileZombies(ctx); err != nil {
		t.Fatal(err)
	}
	dead, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dead.LatestAttempt.Status != task.AttemptStatusFailed {
		t.Fatalf("dead worker attempt was not reaped: %s", dead.LatestAttempt.Status)
	}
	if err = s.taskSvc.ReconcileOrphanLaunches(ctx, now.Add(6*time.Minute), s.isTaskActiveOnHost); err != nil {
		t.Fatal(err)
	}
	dead, err = s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || dead.Status != task.TaskStatusCancelled {
		t.Fatalf("abandoned terminal was not stopped: %+v, %v", dead, err)
	}
}
