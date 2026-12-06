package server

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// The release sweep may only replay the platform's own failures. Anything that
// needs a human decision must be left alone, otherwise a new release would
// silently restart work the owner stopped.
func TestClassifyInboxRecoveryCause(t *testing.T) {
	exit := func(code int) *int { return &code }
	finished := time.Now().UTC()
	tests := []struct {
		name    string
		detail  *task.TaskDetailResponse
		want    inboxRecoveryCause
		retryOK bool
	}{
		{
			name:    "nil detail",
			detail:  nil,
			want:    recoveryCauseNone,
			retryOK: false,
		},
		{
			name: "cancelled by owner",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{ID: "t1", Status: task.TaskStatusCancelled},
				LatestAttempt: &task.TaskAttempt{ID: "a1", Status: task.AttemptStatusFailed},
			},
			want:    recoveryCauseOwnerCancelled,
			retryOK: false,
		},
		{
			name: "cancel requested on attempt",
			detail: &task.TaskDetailResponse{
				Task:          task.Task{ID: "t2", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{ID: "a2", Status: task.AttemptStatusFailed, CancelRequested: true},
			},
			want:    recoveryCauseOwnerCancelled,
			retryOK: false,
		},
		{
			name: "agent reported a blocker is a human decision",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t3", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a3",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: "Agent reported a blocker; saved findings require review.",
					ExitCode:     exit(0),
				},
			},
			want:    recoveryCauseOwnerBlocker,
			retryOK: false,
		},
		{
			name: "provider quota is not fixed by a release",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t4", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a4",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: "The AI provider reported a usage limit. The run was stopped; saved work will be continued when capacity is available.",
					ExitCode:     exit(75),
				},
			},
			want:    recoveryCauseNone,
			retryOK: false,
		},
		{
			name: "runner interruption is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t5", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a5",
					Status:       task.AttemptStatusInterrupted,
					ErrorMessage: "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun.",
					ExitCode:     exit(137),
				},
			},
			want:    recoveryCauseInterruption,
			retryOK: true,
		},
		{
			name: "progress-watchdog stall is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t5s", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a5s",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: task.ProgressStalledMessage,
					ExitCode:     exit(124),
				},
			},
			want:    recoveryCauseInterruption,
			retryOK: true,
		},
		{
			name: "project verification failure is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t5v", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a5v",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: "Project verification failed",
					ExitCode:     exit(1),
				},
			},
			want:    recoveryCauseVerification,
			retryOK: true,
		},
		{
			name: "read-only workspace scope fault is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t5r", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a5r",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: "Read-only scope verification failed: repository state changed or could not be verified. Preserve existing work; do not repair unrelated tests or publish changes.",
					ExitCode:     exit(1),
				},
			},
			want:    recoveryCauseInterruption,
			retryOK: true,
		},
		{
			name: "read-only snapshot preparation fault is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t5s", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a5s",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: "read-only audit snapshot could not be prepared: saved verification snapshot changed or could not be verified; existing files were preserved",
					ExitCode:     exit(1),
				},
			},
			want:    recoveryCauseInterruption,
			retryOK: true,
		},
		{
			name: "provider transport failure is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t6", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a6",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: `anthropic stream failed: Post "https://proxy.example.test/messages": dial tcp: lookup proxy.example.test on 127.0.0.53:53: no such host`,
					ExitCode:     exit(1),
					FinishedAt:   &finished,
				},
			},
			want:    recoveryCauseInterruption,
			retryOK: true,
		},
		{
			name: "unclassified failure stays put",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t7", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a7",
					Status:       task.AttemptStatusSucceeded,
					ErrorMessage: "",
				},
			},
			want:    recoveryCauseUnclassified,
			retryOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{}
			got := s.classifyInboxRecoveryCause(context.Background(), tt.detail)
			if got != tt.want {
				t.Fatalf("classifyInboxRecoveryCause = %q, want %q", got, tt.want)
			}
			if retryOK := isRetryableRecoveryCause(got); retryOK != tt.retryOK {
				t.Fatalf("isRetryableRecoveryCause(%q) = %v, want %v", got, retryOK, tt.retryOK)
			}
		})
	}
}

// The once-per-(task, cause, release) bound must survive a restart, so it is
// derived from recorded activity rather than the in-process cooldown map.
func TestReleaseReEvaluationBoundIsPersistent(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID: "default",
		Title:     "Blocked release bound",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail unavailable: %v", err)
	}
	const release = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

	if s.releaseReEvaluationAttempted(ctx, detail, recoveryCauseInterruption, release) {
		t.Fatal("a fresh task must not be reported as already re-evaluated")
	}
	s.recordReleaseReEvaluation(ctx, detail, recoveryCauseInterruption, release)

	// Re-read through the store, exactly like a restarted process would.
	stored, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || stored == nil {
		t.Fatalf("stored detail unavailable: %v", err)
	}
	if !s.releaseReEvaluationAttempted(ctx, stored, recoveryCauseInterruption, release) {
		t.Fatal("the bound was not recoverable from recorded activity")
	}
	// A different release must still be allowed: the fix may have landed there.
	if s.releaseReEvaluationAttempted(ctx, stored, recoveryCauseInterruption, "cafebabecafebabecafebabecafebabecafebabe") {
		t.Fatal("a different release must not be blocked by an earlier bound")
	}
	// A different cause on the same release is its own decision.
	if s.releaseReEvaluationAttempted(ctx, stored, recoveryCausePublication, release) {
		t.Fatal("a different cause must not be blocked by an earlier bound")
	}
	_ = attempt
}

// The sweep must act at most once per (task, cause, release) and stay quiet
// afterwards, even though it runs every watchdog cycle.
func TestReleaseSweepActsOncePerRelease(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	s.cfg.CommitSHA = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	roomID := "99999999-9999-4999-8999-999999999999"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Sweep room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Interrupted work",
		SourceRoomID: roomID,
		Instructions: "Cuan managed delegation v1.\nDo the approved work.",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{})
	if err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	exitCode := 137
	finished := time.Now().UTC()
	if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{
		Status:       task.AttemptStatusInterrupted,
		ExitCode:     &exitCode,
		ErrorMessage: "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun.",
	}); err != nil {
		t.Fatalf("update attempt: %v", err)
	}
	_ = finished
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatalf("block task: %v", err)
	}

	countReceipts := func() int {
		detail, dErr := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if dErr != nil || detail == nil {
			t.Fatalf("detail unavailable: %v", dErr)
		}
		n := 0
		for _, event := range detail.Activities {
			if event != nil && event.ActivityType == releaseReEvaluationActivity {
				n++
			}
		}
		return n
	}

	s.sweepReleaseReEvaluations(ctx)
	if got := countReceipts(); got != 1 {
		t.Fatalf("first sweep must record exactly one re-evaluation, got %d", got)
	}
	s.sweepReleaseReEvaluations(ctx)
	if got := countReceipts(); got != 1 {
		t.Fatalf("second sweep must not record another re-evaluation for the same release, got %d", got)
	}

	// A genuinely new release may act again: the fix may have landed there.
	s.cfg.CommitSHA = "cafebabecafebabecafebabecafebabecafebabe"
	s.sweepReleaseReEvaluations(ctx)
	if got := countReceipts(); got != 2 {
		t.Fatalf("a new release must be allowed one more re-evaluation, got %d", got)
	}
}

// task_activities.id is VARCHAR(64). A longer id is rejected by the database, and
// a silently rejected receipt disables the once-per-release bound entirely — the
// exact failure observed in production.
func TestRecoveryActivityIDsFitTheColumn(t *testing.T) {
	taskID := "msg_84d73fa3-7cfb-4ab5-9937-c7b4d32d0a0d"
	release := "54aa4a961e889e268c5db6b7de80fc32bb900a7b"
	for _, id := range []string{
		recoveryCauseEventID(taskID, recoveryCauseInterruption, release),
		recoveryOutcomeEventID(taskID, recoveryCauseInterruption, release, "failed"),
		assessmentExhaustedEventID(taskID, "att_a5c5e5a301b831daac82dc13cf187a57"),
	} {
		if len(id) > 64 {
			t.Fatalf("activity id %q is %d chars, the column allows 64", id, len(id))
		}
		if id == "" {
			t.Fatal("activity id must not be empty")
		}
	}
	// Different inputs must not collide.
	a := recoveryCauseEventID(taskID, recoveryCauseInterruption, release)
	b := recoveryCauseEventID(taskID, recoveryCausePublication, release)
	if a == b {
		t.Fatal("different causes must produce different activity ids")
	}
}

// Three read-only scope failures plus one provider failure previously counted as
// four business revisions, which permanently tripped the 3-attempt budget and
// blocked the retry a fixed release would have allowed. Workspace faults must not
// consume that budget.
func TestReadOnlyScopeFailuresDoNotConsumeRevisionBudget(t *testing.T) {
	exit := func(code int) *int { return &code }
	finished := time.Now().UTC()
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_budget", Status: task.TaskStatusBlocked}}
	for i := 0; i < 3; i++ {
		detail.Attempts = append(detail.Attempts, &task.TaskAttempt{
			ID:           "scope-" + string(rune('a'+i)),
			Status:       task.AttemptStatusFailed,
			ExitCode:     exit(0),
			FinishedAt:   &finished,
			ErrorMessage: "Read-only scope verification failed: repository state changed or could not be verified. Preserve existing work; do not repair unrelated tests or publish changes.",
		})
	}
	detail.LatestAttempt = &task.TaskAttempt{
		ID:           "provider",
		Status:       task.AttemptStatusFailed,
		ExitCode:     exit(1),
		FinishedAt:   &finished,
		ErrorMessage: `anthropic stream failed: Post "https://proxy.example.test/messages": dial tcp: lookup proxy.example.test: no such host`,
	}
	detail.Attempts = append(detail.Attempts, detail.LatestAttempt)

	if got := taskRevisionAttemptCount(detail); got != 0 {
		t.Fatalf("workspace faults must not count as business revisions, got %d", got)
	}
	if !task.ReadOnlyScopeStoppedVerification(detail.Attempts[0]) {
		t.Fatal("the read-only scope failure must be recognised")
	}
}

// A typed verification or live inspection observes the revision it was launched
// for. It is part of that revision's cycle, not another business revision.
// Counting both made every correction cost two budget units, so the third
// authorized correction was unreachable and tasks blocked after ~1.5 real
// revisions.
func TestReadOnlyObservationDoesNotConsumeRevisionBudget(t *testing.T) {
	exit := func(code int) *int { return &code }
	finished := time.Now().UTC()
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_budget", Status: task.TaskStatusBlocked}}
	add := func(kind, status, message string) *task.TaskAttempt {
		attempt := &task.TaskAttempt{
			ID:           fmt.Sprintf("att-%d", len(detail.Attempts)),
			Kind:         kind,
			Status:       status,
			ExitCode:     exit(0),
			FinishedAt:   &finished,
			ErrorMessage: message,
		}
		detail.Attempts = append(detail.Attempts, attempt)
		return attempt
	}

	// Two real implementation revisions, each followed by its own observation.
	add("execution", task.AttemptStatusSucceeded, "")
	add("verification", task.AttemptStatusSucceeded, "")
	add("execution", task.AttemptStatusSucceeded, "")
	add("inspection", task.AttemptStatusSucceeded, "")

	if got := taskRevisionAttemptCount(detail); got != 2 {
		t.Fatalf("read-only observations must not spend the revision budget, got %d", got)
	}
	if !task.ReadOnlyObservationAttempt(detail.Attempts[1]) || !task.ReadOnlyObservationAttempt(detail.Attempts[3]) {
		t.Fatal("typed observation attempts must be recognised")
	}
	if task.ReadOnlyObservationAttempt(detail.Attempts[0]) {
		t.Fatal("a real implementation attempt must never be treated as an observation")
	}

	// Attempts without typed provenance (legacy rows, plain executions) keep
	// counting, so the bounded retry limit is not loosened for real work.
	add("", task.AttemptStatusSucceeded, "")
	add("execution", task.AttemptStatusFailed, "unit test failed: expected 200 OK, got 500")
	if got := taskRevisionAttemptCount(detail); got != 4 {
		t.Fatalf("ordinary attempts must keep consuming the budget, got %d", got)
	}

	// A failed observation is still not a business revision: the workspace or
	// verifier failed, not the owner's approved work.
	add("verification", task.AttemptStatusFailed, "verification command exited 3")
	if got := taskRevisionAttemptCount(detail); got != 4 {
		t.Fatalf("a failed read-only observation must not spend the budget, got %d", got)
	}
}

// A private read-only snapshot that cannot be prepared never ran an agent, so it
// produced no business revision. Every retry used to spend one budget unit and
// production audits locked at seven attempts (msg_c848687d) without a single
// correction attempt.
func TestReadOnlySnapshotPreparationFaultsDoNotConsumeRevisionBudget(t *testing.T) {
	exit := func(code int) *int { return &code }
	finished := time.Now().UTC()
	detail := &task.TaskDetailResponse{Task: task.Task{ID: "task_budget", Status: task.TaskStatusBlocked}}
	for i := 0; i < 3; i++ {
		detail.Attempts = append(detail.Attempts, &task.TaskAttempt{
			ID:           fmt.Sprintf("snapshot-%d", i),
			Status:       task.AttemptStatusFailed,
			ExitCode:     exit(0),
			FinishedAt:   &finished,
			ErrorMessage: "read-only audit snapshot could not be prepared: saved verification snapshot changed or could not be verified; existing files were preserved",
		})
	}
	detail.Attempts = append(detail.Attempts, &task.TaskAttempt{
		ID:         "revision",
		Kind:       "execution",
		Status:     task.AttemptStatusSucceeded,
		ExitCode:   exit(0),
		FinishedAt: &finished,
	})
	detail.LatestAttempt = detail.Attempts[len(detail.Attempts)-1]

	if got := taskRevisionAttemptCount(detail); got != 1 {
		t.Fatalf("snapshot preparation faults must not spend the revision budget, got %d", got)
	}
	if !task.ReadOnlyScopeStoppedVerification(detail.Attempts[0]) {
		t.Fatal("a snapshot preparation fault must be recognised as a read-only workspace fault")
	}
}
