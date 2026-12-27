package task

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestIsProjectVerificationStageActive(t *testing.T) {
	cases := []struct {
		name string
		logs []*LogRecord
		want bool
	}{
		{name: "empty", logs: nil, want: false},
		{
			name: "agent started only",
			logs: []*LogRecord{{Stream: "system", Line: `{"event":"execution_stage","stage":"agent","state":"started"}`}},
			want: false,
		},
		{
			name: "project verification started",
			logs: []*LogRecord{
				{Stream: "system", Line: `{"event":"execution_stage","stage":"agent","state":"finished","outcome":"returned","elapsed_ms":1000}`},
				{Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"started"}`},
				{Stream: "stdout", Line: "running tests..."},
			},
			want: true,
		},
		{
			name: "project verification finished",
			logs: []*LogRecord{
				{Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"started"}`},
				{Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"finished","outcome":"passed","elapsed_ms":500}`},
			},
			want: false,
		},
		{
			name: "in-attempt repair switches back to agent",
			logs: []*LogRecord{
				{Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"started"}`},
				{Stream: "system", Line: `{"event":"execution_stage","stage":"agent","state":"started"}`},
			},
			want: false,
		},
		{
			name: "ignores non-system stream",
			logs: []*LogRecord{
				{Stream: "stdout", Line: `{"event":"execution_stage","stage":"project_verification","state":"started"}`},
			},
			want: false,
		},
		{
			name: "ignores oversized line",
			logs: []*LogRecord{
				{Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"started","pad":"` + strings.Repeat("a", 1024) + `"}`},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsProjectVerificationStageActive(tc.logs); got != tc.want {
				t.Fatalf("IsProjectVerificationStageActive() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestServiceProjectsActiveProjectVerificationAsReviewState(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	store := NewMemoryStore()
	svc := NewService(store, nil)

	if err := store.CreateTask(ctx, &Task{ID: "t1", ProjectID: "p1", Status: TaskStatusDoing, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &TaskAttempt{ID: "a1", TaskID: "t1", Status: AttemptStatusRunning, RunnerID: "runner-1", StartedAt: &now, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// Initially agent is working: ReviewState must stay empty.
	if err := store.AppendLogs(ctx, "a1", []LogRecord{{AttemptID: "a1", Stream: "system", Line: `{"event":"execution_stage","stage":"agent","state":"started"}`, LoggedAt: now}}, 100); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.GetTaskDetail(ctx, "t1")
	if err != nil || detail.ReviewState != "" {
		t.Fatalf("agent started: detail.ReviewState=%q err=%v, want empty", detail.ReviewState, err)
	}

	// Runner enters project verification: both GetDetail and ListTasks report ReviewState="running".
	if err := store.AppendLogs(ctx, "a1", []LogRecord{{AttemptID: "a1", Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"started"}`, LoggedAt: now.Add(time.Second)}}, 100); err != nil {
		t.Fatal(err)
	}
	detail, err = svc.GetTaskDetail(ctx, "t1")
	if err != nil || detail.ReviewState != AttemptStatusRunning {
		t.Fatalf("verification started: detail.ReviewState=%q err=%v, want %q", detail.ReviewState, err, AttemptStatusRunning)
	}
	items, err := svc.ListTasks(ctx, TaskFilter{})
	if err != nil || len(items) != 1 || items[0].ReviewState != AttemptStatusRunning {
		t.Fatalf("verification started: list=%v err=%v, want ReviewState=%q", items, err, AttemptStatusRunning)
	}

	// Runner finishes project verification: ReviewState clears.
	if err := store.AppendLogs(ctx, "a1", []LogRecord{{AttemptID: "a1", Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"finished","outcome":"passed","elapsed_ms":1000}`, LoggedAt: now.Add(2 * time.Second)}}, 100); err != nil {
		t.Fatal(err)
	}
	detail, err = svc.GetTaskDetail(ctx, "t1")
	if err != nil || detail.ReviewState != "" {
		t.Fatalf("verification finished: detail.ReviewState=%q err=%v, want empty", detail.ReviewState, err)
	}
}
