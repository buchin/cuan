package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// managedAnswerHandoffDetail builds the saved signature of a managed-release
// completion rejected only at the handoff: authenticated answer-kind final
// report, runner-recorded passing checks, runner-verified unchanged source.
func managedAnswerHandoffDetail(kind string) *task.TaskDetailResponse {
	commit := strings.Repeat("c", 40)
	attID := "a8v"
	finished := time.Now().UTC()
	exit0 := 0
	verification, _ := json.Marshal(map[string]any{
		"summary": "Project verification: test.sh --fast (exit 0)",
		"changes": map[string]any{
			"result_commit": commit,
			"summary":       "Native comparison found no code changes relative to the execution baseline; existing clean source retained for independent verification.",
		},
	})
	return &task.TaskDetailResponse{
		Task: task.Task{ID: "t8v", Status: task.TaskStatusBlocked, CommitSHA: commit, Summary: "Audit selesai tanpa perubahan kode.", CompleteNote: "Project verification: test.sh --fast (exit 0)"},
		LatestAttempt: &task.TaskAttempt{
			ID: attID, Status: task.AttemptStatusFailed, ExitCode: &exit0,
			ErrorMessage: task.ManagedReleaseHandoffFailureMessage, RunnerID: "runner", FinishedAt: &finished,
		},
		Activities: []*task.TaskActivity{
			{ID: "report", TaskID: "t8v", AttemptID: &attID, ActivityType: "agent_report", NewStatus: task.TaskStatusReview, CreatedAt: finished},
			{ID: "kind", TaskID: "t8v", AttemptID: &attID, ActivityType: "agent_result_kind", NewStatus: kind, CreatedAt: finished},
			{ID: "verification:a8v", TaskID: "t8v", AttemptID: &attID, ActivityType: task.ActivityTypeRunnerVerification, Author: "runner", Message: string(verification), CreatedAt: finished},
		},
	}
}

// The release sweep may only replay the platform's own failures. Anything that
// needs a human decision must be left alone, otherwise a new release would
// silently restart work the owner stopped.
func TestClassifyInboxRecoveryCause(t *testing.T) {
	exit := func(code int) *int { return &code }
	finished := time.Now().UTC()
	managedAnswerDetail := managedAnswerHandoffDetail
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
			name: "native visual check failure is the platform's fault",
			detail: &task.TaskDetailResponse{
				Task: task.Task{ID: "t5n", Status: task.TaskStatusBlocked},
				LatestAttempt: &task.TaskAttempt{
					ID:           "a5n",
					Status:       task.AttemptStatusFailed,
					ErrorMessage: "native visual verification incomplete: Project verification failed; output retained in session:native-visual/check-output.log",
					ExitCode:     exit(1),
				},
			},
			want:    recoveryCauseVerification,
			retryOK: true,
		},
		{
			name:    "managed handoff rejected a verified answer",
			detail:  managedAnswerDetail("answer"),
			want:    recoveryCauseVerification,
			retryOK: true,
		},
		{
			name:    "managed handoff message over an implementation is not an answer recovery",
			detail:  managedAnswerDetail("implementation"),
			want:    recoveryCauseUnclassified,
			retryOK: false,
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

func TestReleaseSweepRecoversExhaustedAndValidationFailedTasksOncePerRelease(t *testing.T) {
	t.Run("exhausted verifier startup failure retries once per release", func(t *testing.T) {
		s, _, _, _, _, _, _ := setupFailoverFixture(t)
		ctx := context.Background()
		relA := strings.Repeat("a", 40)
		relB := strings.Repeat("b", 40)
		s.cfg.CommitSHA = relA

		ownerID, err := s.authSvc.OwnerID(ctx)
		if err != nil || ownerID == "" {
			t.Fatalf("owner unavailable: %v", err)
		}
		roomID := "88888888-8888-4888-8888-888888888881"
		if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Release retry room"}); err != nil {
			t.Fatalf("create room: %v", err)
		}
		originMsgID := db.GenerateUUID()
		created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
			ProjectID:       "default",
			Title:           "Python verifier fix",
			SourceRoomID:    roomID,
			SourceMessageID: originMsgID,
			Instructions:    "Cuan managed delegation v1.\nRun python tests and report.",
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{RunnerID: "runner"})
		if err != nil {
			t.Fatalf("create attempt: %v", err)
		}
		neg := -1
		if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{
			Status:       task.AttemptStatusFailed,
			ExitCode:     &neg,
			ErrorMessage: "Project verifier could not start",
		}); err != nil {
			t.Fatalf("update attempt: %v", err)
		}
		blocked := task.TaskStatusBlocked
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
			t.Fatalf("block task: %v", err)
		}
		d, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			t.Fatalf("detail: %v", err)
		}
		// Seed a prior-release completed review request & assessment + exhausted marker so
		// plain queueInboxTaskReview sees a current completed verdict and stays quiet.
		repo := s.projectStudioRepo.(db.InboxRequestRepository)
		if _, _, err := repo.AcceptInboxRequest(ctx, db.InboxRequest{
			OwnerID:   ownerID,
			AgentID:   db.AgentIDCuan,
			RoomID:    roomID,
			RequestID: "origin-req-exhausted",
			MessageID: originMsgID,
			ReplyID:   "origin-reply-exhausted",
			State:     "completed",
		}, &db.ProjectMessage{
			ID:         originMsgID,
			RoomID:     roomID,
			AuthorType: "user",
			AuthorID:   ownerID,
			Content:    "Run python tests",
		}); err != nil {
			t.Fatalf("seed origin request: %v", err)
		}
		baseKey := "task-review:" + att.ID
		oldReqID := delegationMessageID(baseKey)
		oldMsg := &db.ProjectMessage{
			ID:         delegationMessageID(baseKey + ":input"),
			RoomID:     roomID,
			AuthorType: "system",
			AuthorID:   "cuan_work_review",
			AuthorName: "Cuan",
			Content:    "Review for /tasks/" + d.ID + "\n\nReview evidence digest: " + inboxReviewEvidenceDigest(d) + "\n" + inboxReviewPolicyBundleMarker(),
		}
		if _, _, err := repo.AcceptInboxRequest(ctx, db.InboxRequest{
			OwnerID:   ownerID,
			RoomID:    roomID,
			RequestID: oldReqID,
			MessageID: oldMsg.ID,
			ReplyID:   delegationMessageID(baseKey + ":reply"),
			State:     "completed",
		}, oldMsg); err != nil {
			t.Fatalf("seed completed review request: %v", err)
		}
		assessmentRaw, _ := json.Marshal(map[string]any{
			"request_id":        oldReqID,
			"instructions_hash": task.LaunchInstructionsHash(d.Instructions),
			"evidence_digest":   inboxReviewEvidenceDigest(d),
			"assessment": map[string]any{
				"decision":       "revise",
				"manager_action": "continue",
				"remaining_work": "verification",
				"revision":       "Retry verification",
			},
		})
		for _, act := range []*task.TaskActivity{
			{
				ID:           "coord-old-rev",
				TaskID:       d.ID,
				AttemptID:    &att.ID,
				ActivityType: "coordinator_review_assessment",
				Author:       "coordinator",
				Message:      string(assessmentRaw),
				CreatedAt:    time.Now().UTC(),
			},
			{
				ID:           assessmentExhaustedEventID(d.ID, att.ID),
				TaskID:       d.ID,
				AttemptID:    &att.ID,
				ActivityType: assessmentExhaustedActivity,
				Author:       "coordinator",
				NewStatus:    "exhausted",
				Message:      "parked on old release",
				CreatedAt:    time.Now().UTC(),
			},
		} {
			if err := s.taskSvc.Store().CreateActivity(ctx, act); err != nil {
				t.Fatalf("seed activity: %v", err)
			}
		}

		// Plain review queueing without release context must stay paused.
		dFresh, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			t.Fatalf("refresh detail: %v", err)
		}
		if s.queueInboxTaskReview(ctx, dFresh) {
			t.Fatal("expected plain queueInboxTaskReview to stay quiet when verdict is exhausted")
		}

		// Watchdog release sweep on relA queues one review & unlocks blocker bypass once.
		s.sweepReleaseReEvaluations(ctx)
		reqs, err := repo.ListInboxRequests(ctx, roomID)
		if err != nil {
			t.Fatalf("list requests: %v", err)
		}
		if len(reqs) != 3 {
			t.Fatalf("expected 1 new release-driven review request on relA (total 3), got %d", len(reqs))
		}
		dAfterA, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			t.Fatalf("detail after relA: %v", err)
		}
		if hasReleaseReEvaluationSinceAttempt(dAfterA, relA, dAfterA.LatestAttempt) {
			t.Fatal("must not bypass identicalBlocker before fresh post-release assessment arrives")
		}
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
			ID:           "coord-fresh-relA",
			TaskID:       d.ID,
			AttemptID:    &att.ID,
			ActivityType: reviewAssessmentActivity,
			Author:       "coordinator",
			Message:      "{}",
			CreatedAt:    time.Now().UTC().Add(time.Second),
		}); err != nil {
			t.Fatalf("seed fresh assessment: %v", err)
		}
		dAfterA, err = s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			t.Fatalf("detail after fresh assessment: %v", err)
		}
		if !hasReleaseReEvaluationSinceAttempt(dAfterA, relA, dAfterA.LatestAttempt) {
			t.Fatal("expected hasReleaseReEvaluationSinceAttempt=true after relA verification sweep and fresh assessment")
		}
		// Second sweep on relA must do nothing.
		s.sweepReleaseReEvaluations(ctx)
		reqs, _ = repo.ListInboxRequests(ctx, roomID)
		if len(reqs) != 3 {
			t.Fatalf("second sweep on relA must not queue another review, got %d", len(reqs))
		}
		// New release relB queues one more review.
		s.cfg.CommitSHA = relB
		s.sweepReleaseReEvaluations(ctx)
		reqs, _ = repo.ListInboxRequests(ctx, roomID)
		if len(reqs) != 4 {
			t.Fatalf("expected 4th review request on relB, got %d", len(reqs))
		}
	})

	t.Run("validation-failed live inspection checks retry once per release", func(t *testing.T) {
		s, _, _, _, _, _, _ := setupFailoverFixture(t)
		ctx := context.Background()
		relA := strings.Repeat("c", 40)
		relB := strings.Repeat("d", 40)
		s.cfg.CommitSHA = relA

		ownerID, err := s.authSvc.OwnerID(ctx)
		if err != nil || ownerID == "" {
			t.Fatalf("owner unavailable: %v", err)
		}
		roomID := "88888888-8888-4888-8888-888888888882"
		if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Validation retry room"}); err != nil {
			t.Fatalf("create room: %v", err)
		}
		originMsgID := db.GenerateUUID()
		created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
			ProjectID:       "default",
			Title:           "Live check failure",
			SourceRoomID:    roomID,
			SourceMessageID: originMsgID,
			Instructions:    "Cuan managed delegation v1.\nVerify deployed UI and test suite.",
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{RunnerID: "runner"})
		if err != nil {
			t.Fatalf("create attempt: %v", err)
		}
		zero := 0
		if _, err := s.taskSvc.UpdateAttemptStatus(ctx, att.ID, "runner", task.UpdateAttemptRequest{
			Status:       task.AttemptStatusFailed,
			ExitCode:     &zero,
			ErrorMessage: "Live result inspection project checks did not pass",
		}); err != nil {
			t.Fatalf("update attempt: %v", err)
		}
		blocked := task.TaskStatusBlocked
		if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "runner", task.UpdateTaskRequest{Status: &blocked}); err != nil {
			t.Fatalf("block task: %v", err)
		}
		d, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
		if err != nil {
			t.Fatalf("detail: %v", err)
		}
		repo := s.projectStudioRepo.(db.InboxRequestRepository)
		if _, _, err := repo.AcceptInboxRequest(ctx, db.InboxRequest{
			OwnerID:   ownerID,
			AgentID:   db.AgentIDCuan,
			RoomID:    roomID,
			RequestID: "origin-req-validation",
			MessageID: originMsgID,
			ReplyID:   "origin-reply-validation",
			State:     "completed",
		}, &db.ProjectMessage{
			ID:         originMsgID,
			RoomID:     roomID,
			AuthorType: "user",
			AuthorID:   ownerID,
			Content:    "Verify deployed UI and test suite",
		}); err != nil {
			t.Fatalf("seed origin request: %v", err)
		}
		// Seed baseKey, :reconcile:<digest>, and :retry in failed state from validation bug.
		baseKey := "task-review:" + d.LatestAttempt.ID
		evalKey := baseKey + ":reconcile:" + inboxReviewEvidenceDigest(d)
		for _, key := range []string{baseKey, evalKey, evalKey + ":retry"} {
			reqID := delegationMessageID(key)
			msg := &db.ProjectMessage{ID: delegationMessageID(key + ":input"), RoomID: roomID, AuthorType: "system", AuthorID: "cuan_work_review", AuthorName: "Cuan", Content: "Review for /tasks/" + d.ID + "\n" + inboxReviewPolicyBundleMarker()}
			q := db.InboxRequest{OwnerID: ownerID, RoomID: roomID, RequestID: reqID, MessageID: msg.ID, ReplyID: delegationMessageID(key + ":reply"), State: "failed", SafeError: "The task review response could not be validated. Saved evidence remains unaccepted."}
			if _, _, err := repo.AcceptInboxRequest(ctx, q, msg); err != nil {
				t.Fatalf("seed request %s: %v", key, err)
			}
		}

		// Plain queueInboxTaskReview cannot proceed past exhausted :retry without release context.
		if s.queueInboxTaskReview(ctx, d) {
			t.Fatal("plain queueInboxTaskReview should stay stopped at failed :retry")
		}
		// Release sweep on relA advances once to :release:<relA>.
		s.sweepReleaseReEvaluations(ctx)
		reqs, err := repo.ListInboxRequests(ctx, roomID)
		if err != nil {
			t.Fatalf("list requests: %v", err)
		}
		if len(reqs) != 5 {
			t.Fatalf("expected 5 requests after relA sweep (4 old + 1 relA), got %d", len(reqs))
		}
		// Repeated sweep on relA does nothing.
		s.sweepReleaseReEvaluations(ctx)
		reqs, _ = repo.ListInboxRequests(ctx, roomID)
		if len(reqs) != 5 {
			t.Fatalf("expected still 5 requests on repeated relA sweep, got %d", len(reqs))
		}
		// Moving to relB queues once more.
		s.cfg.CommitSHA = relB
		s.sweepReleaseReEvaluations(ctx)
		reqs, _ = repo.ListInboxRequests(ctx, roomID)
		if len(reqs) != 6 {
			t.Fatalf("expected 6th request after relB sweep, got %d", len(reqs))
		}
		if resolved := s.inboxReviewedTask(ctx, reqs[len(reqs)-1]); resolved == nil || resolved.ID != created.ID {
			t.Fatalf("expected inboxReviewedTask to resolve release-scoped review request %s -> task %s, got %v", reqs[len(reqs)-1].RequestID, created.ID, resolved)
		}
	})
}

// Production regression (Fase 2 task, 2026-12-11): a blocked task whose
// latest verdict is revise and whose autonomous continuation is hard-capped
// by the >=4 attempt budget was re-assessed by the release sweep at every
// deploy — identical evidence, identical verdict, one burned coordinator
// call per release. It can never progress without a new attempt, which the
// cap forbids; skip it until the detail actually changes.
func TestReleaseReEvaluationSkipsBudgetCappedRevise(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	ctx := context.Background()
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	zero := 0
	exit137 := 137
	seed := func(id string, succeededBefore int) *task.TaskDetailResponse {
		t.Helper()
		now := time.Now().UTC()
		item := &task.Task{ID: id, ProjectID: "default", Title: "Capped revise", Instructions: "Finish the classifier work.", Status: task.TaskStatusQueued, SourceRoomID: room.RoomID, AssignedAgent: "agent_cuan", ExecutionCategory: task.ExecutionCategoryCode, CreatedAt: now, UpdatedAt: now}
		if err := s.taskSvc.Store().CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < succeededBefore; i++ {
			att, err := s.taskSvc.CreateAttempt(ctx, id, "owner", task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_cuan"})
			if err != nil {
				t.Fatal(err)
			}
			att.Status = task.AttemptStatusSucceeded
			att.ExitCode = &zero
			finished := att.CreatedAt.Add(time.Minute)
			att.FinishedAt = &finished
			if err := s.taskSvc.Store().UpdateAttempt(ctx, att); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
		latest, err := s.taskSvc.CreateAttempt(ctx, id, "owner", task.CreateAttemptRequest{RunnerID: "runner-01", AgentName: "agent_cuan"})
		if err != nil {
			t.Fatal(err)
		}
		latest.Status = task.AttemptStatusInterrupted
		latest.ExitCode = &exit137
		latest.ErrorMessage = "Runner heartbeat lost and lease expired; marked interrupted and recoverable without auto-rerun."
		finished := latest.CreatedAt.Add(time.Minute)
		latest.FinishedAt = &finished
		if err := s.taskSvc.Store().UpdateAttempt(ctx, latest); err != nil {
			t.Fatal(err)
		}
		row, err := s.taskSvc.Store().GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		row.Status = task.TaskStatusBlocked
		row.Summary = "Mostly proven; one classifier gap remains."
		if err := s.taskSvc.Store().UpdateTask(ctx, row); err != nil {
			t.Fatal(err)
		}
		detail, err := s.taskSvc.GetTaskDetail(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(reviewAssessmentRecord{
			RequestID: "req-" + id, InstructionsHash: task.LaunchInstructionsHash(detail.Instructions),
			EvidenceDigest: inboxReviewEvidenceDigest(detail),
			Assessment:     inboxReviewEvaluation{Decision: "revise", RemainingWork: "verification", Finding: "classifier gap", Explanation: "One phrase still passes without escalation.", Revision: "Fix the classifier phrase."},
		})
		latestID := detail.LatestAttempt.ID
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
			ID: "assessment:" + id, TaskID: id, AttemptID: &latestID, Author: "coordinator",
			ActivityType: reviewAssessmentActivity, Message: string(raw), CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		detail, err = s.taskSvc.GetTaskDetail(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}

	capped := seed("capped-revise", 4)
	if !s.terminalBudgetCappedRevise(ctx, capped) {
		t.Fatal("budget-capped revise must be terminal for the release sweep")
	}
	control := seed("under-cap-revise", 2)
	if s.terminalBudgetCappedRevise(ctx, control) {
		t.Fatal("revise below the attempt budget must stay sweep-eligible")
	}
	candidates := s.releaseReEvaluationCandidates(ctx, "release-test-1", 5)
	found := map[string]bool{}
	for _, candidate := range candidates {
		found[candidate.ID] = true
	}
	if found["capped-revise"] {
		t.Fatal("release sweep re-queues a budget-capped revise with unchanged evidence")
	}
	if !found["under-cap-revise"] {
		t.Fatalf("release sweep dropped an eligible revise candidate: %v", found)
	}
}

// A release can help a typed verifier or recover a saved report. With neither
// and the execution budget exhausted, reviewing the same silent stall again
// cannot make progress.
func TestReleaseSweepSkipsExhaustedStallWithoutReviewEvidence(t *testing.T) {
	ctx := context.Background()
	store := task.NewMemoryStore()
	repo := db.NewMemoryProjectStudioRepository()
	s := &Server{taskSvc: task.NewService(store, nil), projectStudioRepo: repo}
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "default", Title: "Runner verification"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, tc := range []struct {
		id, kind, report string
		count            int
	}{
		{id: "exhausted", count: maxInfrastructureAttempts},
		{id: "retry-available", count: maxInfrastructureAttempts - 1},
		{id: "saved-report", count: maxInfrastructureAttempts, report: "The check output is retained for review."},
		{id: "typed-verifier", count: maxInfrastructureAttempts, kind: "verification"},
	} {
		item := &task.Task{
			ID: tc.id, SourceRoomID: room.ID, ProjectID: room.ProjectID, Title: tc.id,
			Status: task.TaskStatusBlocked, CompleteNote: tc.report, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.CreateTask(ctx, item); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= tc.count; i++ {
			exit := 124
			if err := store.CreateAttempt(ctx, &task.TaskAttempt{
				ID: fmt.Sprintf("%s-%d", tc.id, i), TaskID: tc.id, Kind: tc.kind,
				AttemptNumber: i, Status: task.AttemptStatusInterrupted,
				ExitCode: &exit, ErrorMessage: task.ProgressStalledMessage, CreatedAt: now.Add(time.Duration(i) * time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, release := range []string{"release-1", "release-2"} {
		var found []string
		for _, item := range s.releaseReEvaluationCandidates(ctx, release, 5) {
			found = append(found, item.ID)
		}
		if len(found) != 3 || !slices.Contains(found, "retry-available") ||
			!slices.Contains(found, "saved-report") || !slices.Contains(found, "typed-verifier") {
			t.Fatalf("unexpected recovery candidates on %s: %v", release, found)
		}
	}
	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil || len(messages) != 1 || !strings.Contains(messages[0].Content, "recovery-breaker:exhausted:interruption") {
		t.Fatalf("expected one recovery notice across releases, got %v, err=%v", messages, err)
	}
}

// A saved answer rejected only by the managed handoff must reach the bounded
// read-only saved-evidence recovery; the same message over an implementation
// report or with changed source must not.
func TestManagedAnswerHandoffRecoveryCandidate(t *testing.T) {
	if !savedEvidenceRecoveryCandidate(managedAnswerHandoffDetail("answer")) {
		t.Fatal("verified answer rejected at the managed handoff must be a saved-evidence recovery candidate")
	}
	if savedEvidenceRecoveryCandidate(managedAnswerHandoffDetail("implementation")) {
		t.Fatal("an implementation report must not enter answer saved-evidence recovery")
	}
	changed := managedAnswerHandoffDetail("answer")
	changed.Activities[2].Message = strings.Replace(changed.Activities[2].Message, "Native comparison found no code changes", "main.go | 1 +", 1)
	if savedEvidenceRecoveryCandidate(changed) {
		t.Fatal("runner-verified code changes must not enter answer saved-evidence recovery")
	}
}

// A queued/claimed launch blocks review only while the runner can actually
// claim it. ClaimLaunch excludes blocked tasks, so on a blocked task the
// launch is stranded and must not veto the recovery review — that circular
// wait parked a production task blocked across releases.
func TestLaunchBlocksReview(t *testing.T) {
	detail := func(status string, state string) *task.TaskDetailResponse {
		d := &task.TaskDetailResponse{Task: task.Task{ID: "t", Status: status}}
		if state != "" {
			d.Launch = &task.LaunchInfo{State: state}
		}
		return d
	}
	if launchBlocksReview(detail(task.TaskStatusBlocked, "queued")) {
		t.Fatal("queued launch on blocked task is stranded and must not block review")
	}
	if launchBlocksReview(detail(task.TaskStatusBlocked, "claimed")) {
		t.Fatal("claimed launch on blocked task is stranded and must not block review")
	}
	if !launchBlocksReview(detail(task.TaskStatusReview, "queued")) {
		t.Fatal("queued launch on a review task means the runner is driving it")
	}
	if !launchBlocksReview(detail(task.TaskStatusDoing, "claimed")) {
		t.Fatal("claimed launch on a doing task means the runner is driving it")
	}
	if launchBlocksReview(detail(task.TaskStatusReview, "")) || launchBlocksReview(detail(task.TaskStatusBlocked, "started")) || launchBlocksReview(nil) {
		t.Fatal("absent or non-pending launches must not block review")
	}
}

func TestPlatformSetupFailureClassifiesAndRecoversOncePerRelease(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatalf("owner unavailable: %v", err)
	}
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	repo, ok := s.projectStudioRepo.(db.InboxRequestRepository)
	if !ok {
		t.Fatal("expected InboxRequestRepository")
	}
	now := time.Now().UTC()
	origin := db.InboxRequest{
		OwnerID:     ownerID,
		AgentID:     "agent_lifecycle",
		RoomID:      room.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		PayloadHash: db.GenerateUUID(),
		State:       "completed",
		CreatedAt:   now.Add(-time.Hour),
		Deadline:    now.Add(time.Hour),
	}
	if _, _, err := repo.AcceptInboxRequest(ctx, origin, &db.ProjectMessage{
		ID:         origin.MessageID,
		RoomID:     room.RoomID,
		AuthorType: "user",
		Content:    "Buat repo GitHub",
		CreatedAt:  origin.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID:       "default",
		SourceRoomID:    room.RoomID,
		SourceMessageID: origin.MessageID,
		AssignedAgent:   origin.AgentID,
		Title:           "Buat repo GitHub",
		Instructions:    "Cuan managed delegation v1.\nBuat repo GitHub",
	})
	if err != nil {
		t.Fatal(err)
	}
	blockedStatus := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, ownerID, task.UpdateTaskRequest{Status: &blockedStatus}); err != nil {
		t.Fatal(err)
	}
	exitOne := 1
	for i := 0; i < 2; i++ {
		att, err := s.taskSvc.CreateAttempt(ctx, created.ID, ownerID, task.CreateAttemptRequest{
			AgentName: origin.AgentID,
		})
		if err != nil {
			t.Fatal(err)
		}
		finished := now.Add(time.Duration(i-10) * time.Minute)
		att.Status = task.AttemptStatusFailed
		att.ExitCode = &exitOne
		att.ErrorMessage = "open task Codex profile: Codex runtime profile is not private"
		att.FinishedAt = &finished
		if err := s.taskSvc.Store().UpdateAttempt(ctx, att); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail == nil {
		t.Fatal(err)
	}
	if got := s.classifyInboxRecoveryCause(ctx, detail); got != recoveryCausePlatformSetup || !isRetryableRecoveryCause(got) {
		t.Fatalf("classifyInboxRecoveryCause = %q (retryable=%v), want %q (true)", got, isRetryableRecoveryCause(got), recoveryCausePlatformSetup)
	}
	if got := taskRevisionAttemptCount(detail); got != 0 {
		t.Fatalf("taskRevisionAttemptCount = %d, want 0 for pre-execution setup failures", got)
	}

	const releaseA = "rel_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	s.cfg.CommitSHA = releaseA
	s.sweepReleaseReEvaluations(ctx)

	expectedLaunchID := task.LaunchID(created.ID, delegationMessageID("task-platform-setup-recovery:"+detail.LatestAttempt.ID+":"+releaseA))
	launch, err := s.taskSvc.GetLaunch(ctx, expectedLaunchID)
	if err != nil || launch == nil {
		t.Fatalf("expected recovery launch for releaseA, err=%v", err)
	}
	if launch.State != "queued" && launch.State != "claimed" && launch.State != "started" {
		t.Fatalf("expected active launch state, got %q", launch.State)
	}

	// Second sweep on the same release must not mint a duplicate launch.
	const releaseB = "rel_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	s.sweepReleaseReEvaluations(ctx)
	sameLaunch, err := s.taskSvc.LatestLaunch(ctx, created.ID)
	if err != nil || sameLaunch == nil || sameLaunch.ID != launch.ID {
		t.Fatalf("expected second sweep on same release not to replace launch %q", launch.ID)
	}
	_ = releaseB
}
