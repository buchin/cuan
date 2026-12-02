package server

import (
	"context"
	"testing"
	"time"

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
