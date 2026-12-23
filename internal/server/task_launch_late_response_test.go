package server

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestLateLaunchErrorPreservesRecordedExecution(t *testing.T) {
	for _, state := range []string{task.AttemptStatusQueued, task.AttemptStatusRunning, task.AttemptStatusFailed, task.AttemptStatusSucceeded, "unbound", "busy", "launch-busy", "session-starting", "active-process", "inconclusive", "inconclusive-exhausted", "other-queued", "other-running"} {
		t.Run(state, func(t *testing.T) { lateLaunchResponseContract(t, nil, state) })
	}
}

func TestAmbiguousAdmissionFailuresRemainQueued(t *testing.T) {
	for _, state := range []string{"authorization-unrecorded", "unconfirmed-stopped", "legacy-unconfirmed-stopped"} {
		t.Run(state, func(t *testing.T) { lateLaunchResponseContract(t, nil, state) })
	}
}

func TestLateLaunchErrorPreservesRecordedExecutionPostgres(t *testing.T) {
	for _, state := range []string{task.AttemptStatusRunning, task.AttemptStatusFailed, "unbound", "busy", "launch-busy"} {
		t.Run(state, func(t *testing.T) {
			withPhasePostgres(t, func(database *sql.DB) { lateLaunchResponseContract(t, database, state) })
		})
	}
}

func TestSessionStartingLaunchConflictStaysQueued(t *testing.T) {
	for _, reason := range []string{taskSessionStartingLaunchError, taskActiveExecutionLaunchError, task.ConcurrentTaskLaunchError, task.ActiveAttemptLaunchError} {
		if !isConcurrentTaskLaunchResponse("", reason) {
			t.Fatalf("launch contention was not recognized as retryable: %q", reason)
		}
		state, outcome := unconfirmedTaskLaunchResponse()
		if state != "queued" || outcome != unconfirmedLaunchResponseReason {
			t.Fatalf("inconclusive response should preserve a short retry: state=%q outcome=%q", state, outcome)
		}
	}
	if !isConcurrentTaskLaunchResponse(taskLaunchBusyCode, "") {
		t.Fatal("typed launch contention code was not recognized")
	}
	if !isConcurrentTaskLaunchResponse(taskExecutionActiveCode, "") {
		t.Fatal("typed active execution code was not recognized")
	}
	for _, checks := range []int{1, 4, 20, 1000} {
		if state, outcome := unconfirmedTaskLaunchResponse(); state != "queued" || outcome != unconfirmedLaunchResponseReason {
			t.Fatalf("inconclusive response must remain recoverable after %d checks: state=%q outcome=%q", checks, state, outcome)
		}
	}
	for _, tc := range []struct {
		checks int
		want   time.Duration
	}{{1, 5 * time.Second}, {2, 10 * time.Second}, {3, 20 * time.Second}, {4, 40 * time.Second}, {1000, maxUnconfirmedLaunchRetryDelay}} {
		if got := unconfirmedTaskLaunchRetryDelay(tc.checks); got != tc.want {
			t.Fatalf("retry delay after %d checks = %s, want %s", tc.checks, got, tc.want)
		}
	}
}

func TestTaskLaunchStorageFailureRemainsRetryable(t *testing.T) {
	if !isRetryableTaskLaunchProblem(taskLaunchStorageUnavailableCode) {
		t.Fatal("temporary launch-storage failures must remain queued for automatic retry")
	}
	if isRetryableTaskLaunchProblem("task_launch_conflict") {
		t.Fatal("a changed or conflicting request must not be retried as transient storage")
	}
	for _, code := range []string{"execution_storage", taskLaunchStorageUnavailableCode} {
		if got := normalizedTaskLaunchRetryReason(code, "Server storage is temporarily full. Saved work will continue after space is available."); got != taskLaunchStorageUnavailableText {
			t.Fatalf("%s retry was not presented as a storage wait: %q", code, got)
		}
	}
	if got := normalizedTaskLaunchRetryReason("provider_capacity", "AI capacity is temporarily full."); got != "AI capacity is temporarily full." {
		t.Fatalf("non-storage retry lost its specific reason: %q", got)
	}
}

func lateLaunchResponseContract(t *testing.T, database *sql.DB, state string) {
	t.Helper()
	s, _, _, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	if database != nil {
		s.taskSvc = task.NewService(task.NewDBStore(database), nil)
		s.projectStudioRepo = db.NewSQLProjectStudioRepository(database)
		if _, err := database.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('default','Default','') ON CONFLICT DO NOTHING`); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	item := &task.Task{ID: "late-response", ProjectID: "default", AssignedAgent: "agent_lifecycle", SourceRoomID: room.RoomID, Title: "Approved work", Instructions: "Preserve original work", Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.taskSvc.Store().CreateTask(ctx, item))
	j, err := s.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: item.ID, ProjectID: item.ProjectID, RequestID: db.GenerateUUID(), SourceRequestID: db.GenerateUUID(), OwnerID: "owner", RoomID: room.RoomID, AgentID: item.AssignedAgent, InstructionsHash: task.LaunchInstructionsHash(item.Instructions), CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour)})
	must(err)
	lease, err := s.taskSvc.ClaimLaunch(ctx, now, "late-dispatcher", j.ID)
	must(err)
	if lease == nil {
		t.Fatal("launch not claimable")
	}
	if state == "other-queued" || state == "other-running" {
		status := task.AttemptStatusQueued
		if state == "other-running" {
			status = task.AttemptStatusRunning
		}
		must(s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "other-launch-attempt-" + item.ID, TaskID: item.ID, RunnerID: "competing-launch", AgentName: item.AssignedAgent, Status: status, CreatedAt: now}))
	} else if state != "unbound" && state != "busy" && state != "launch-busy" && state != "session-starting" && state != "active-process" && state != "inconclusive" && state != "inconclusive-exhausted" && state != "authorization-unrecorded" && state != "unconfirmed-stopped" && state != "legacy-unconfirmed-stopped" {
		a, err := s.taskSvc.CreateAttempt(ctx, item.ID, j.OwnerID, task.CreateAttemptRequest{RunnerID: "fixture", AgentName: item.AssignedAgent, RequestID: j.RequestID})
		must(err)
		a.Status = state
		must(s.taskSvc.Store().UpdateAttempt(ctx, a))
		if state == task.AttemptStatusFailed || state == task.AttemptStatusSucceeded {
			status := task.TaskStatusBlocked
			if state == task.AttemptStatusSucceeded {
				status = task.TaskStatusReview
			}
			row, err := s.taskSvc.Store().GetTask(ctx, item.ID)
			must(err)
			row.Status = status
			must(s.taskSvc.Store().UpdateTask(ctx, row))
		}
	}
	before, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	must(err)
	messagesBefore, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room.RoomID)
	must(err)
	// Reproduce a dispatcher receiving a stale HTTP rejection after another
	// dispatcher already saved this exact request's execution.
	reason := "the saved result inspection no longer matches this task and running release"
	if state == "busy" {
		reason = task.ActiveAttemptLaunchError
	} else if state == "launch-busy" {
		reason = task.ConcurrentTaskLaunchError
	} else if state == "session-starting" {
		reason = taskSessionStartingLaunchError
	} else if state == "active-process" {
		reason = taskActiveExecutionLaunchError
	} else if state == "authorization-unrecorded" {
		reason = task.TaskAuthorizationRecordLaunchError
	} else if state == "unconfirmed-stopped" {
		reason = task.UnconfirmedExecutionLaunchError
	} else if state == "legacy-unconfirmed-stopped" {
		reason = "Execution could not be confirmed. Check the saved attempt before continuing."
	}
	launchState := "stopped"
	if state == "inconclusive" {
		launchState, reason = unconfirmedTaskLaunchResponse()
	} else if state == "inconclusive-exhausted" {
		launchState, reason = unconfirmedTaskLaunchResponse()
		lease.Checks = 100
	}
	out := s.finishQueuedTaskLaunch(ctx, *lease, true, launchState, reason)
	after, err := s.taskSvc.GetTaskDetail(ctx, item.ID)
	must(err)
	saved, err := s.taskSvc.GetLaunch(ctx, j.ID)
	must(err)
	messagesAfter, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room.RoomID)
	must(err)
	if len(before.Attempts) != len(after.Attempts) || (state != "unbound" && before.Status != after.Status) {
		t.Fatal("late response changed execution or task")
	}
	if state == "busy" || state == "launch-busy" || state == "session-starting" || state == "active-process" || state == "inconclusive" || state == "inconclusive-exhausted" || state == "other-queued" || state == "other-running" || state == "authorization-unrecorded" || state == "unconfirmed-stopped" || state == "legacy-unconfirmed-stopped" {
		if state == "other-queued" || state == "other-running" {
			if saved.State != "queued" || after.LatestAttempt == nil || after.LatestAttempt.Status != strings.TrimPrefix(state, "other-") || after.Status != before.Status {
				t.Fatal("active attempt owned by another launch did not keep this intent queued", saved, after.LatestAttempt)
			}
		} else if saved.State != "queued" || after.LatestAttempt != nil || after.Status != before.Status {
			t.Fatal("temporary reservation conflict stopped the intent or changed execution", saved)
		}
		if strings.Contains(strings.ToLower(out), "could not start") || strings.Contains(out, "Execution could not be confirmed") {
			t.Fatalf("temporary admission conflict was reported as a failed launch: %s", out)
		}
		if state == "inconclusive" || state == "inconclusive-exhausted" || state == "authorization-unrecorded" || state == "unconfirmed-stopped" || state == "legacy-unconfirmed-stopped" {
			wantDelay := unconfirmedTaskLaunchRetryDelay(1)
			if state == "inconclusive-exhausted" {
				wantDelay = unconfirmedTaskLaunchRetryDelay(100)
			}
			if !saved.AvailableAt.After(time.Now()) || saved.AvailableAt.After(time.Now().Add(wantDelay+time.Second)) {
				t.Fatalf("ambiguous response should stay queued with bounded backoff: available_at=%s want_delay=%s", saved.AvailableAt, wantDelay)
			}
		} else if (state == "launch-busy" || state == "session-starting" || state == "other-queued" || state == "other-running") && (!saved.AvailableAt.After(time.Now()) || saved.AvailableAt.After(time.Now().Add(6*time.Second))) {
			t.Fatalf("launch collision should retry shortly: available_at=%s", saved.AvailableAt)
		}
		if len(messagesAfter) != len(messagesBefore) {
			t.Fatal("temporary admission conflict posted a failure message")
		}
		return
	}
	if state == "unbound" {
		if saved.State != "stopped" || saved.SafeError == "" || !strings.Contains(out, "could not start") {
			t.Fatal("real admission failure was hidden")
		}
		return
	}
	want := "stopped"
	if state == task.AttemptStatusQueued || state == task.AttemptStatusRunning {
		want = "started"
	}
	if saved.State != want || saved.SafeError != "" || !strings.Contains(out, "recorded execution") || after.LatestAttempt.ID != before.LatestAttempt.ID || after.LatestAttempt.Status != state {
		t.Fatalf("late error replaced execution: %+v %s", saved, out)
	}
	if len(messagesAfter) != len(messagesBefore) {
		t.Fatal("late launch error added a misleading failure bubble")
	}
}
