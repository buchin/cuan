package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestTaskActiveSubstage(t *testing.T) {
	tests := []struct {
		name            string
		effectiveStatus string
		attemptKind     string
		launchKind      string
		want            string
	}{
		{name: "doing native release", effectiveStatus: "doing", attemptKind: "native_release", want: "Deploying"},
		{name: "running native release", effectiveStatus: "running", attemptKind: "native_release", want: "Deploying"},
		{name: "in_progress verification", effectiveStatus: "in_progress", attemptKind: "verification", want: "Checking result"},
		{name: "working inspection", effectiveStatus: "working", attemptKind: "inspection", want: "Checking result"},
		{name: "doing ordinary execution", effectiveStatus: "doing", attemptKind: "execution", want: ""},
		{name: "queued native release", effectiveStatus: "queued", launchKind: "native_release", want: "Waiting to deploy"},
		{name: "pending verification", effectiveStatus: "pending", launchKind: "verification", want: "Waiting for checks"},
		{name: "queued inspection", effectiveStatus: "queued", launchKind: "inspection", want: "Waiting for checks"},
		{name: "queued ordinary execution", effectiveStatus: "queued", launchKind: "execution", want: ""},
		{name: "done ignores kinds", effectiveStatus: "done", attemptKind: "native_release", launchKind: "verification", want: ""},
		{name: "review ignores kinds", effectiveStatus: "review", attemptKind: "verification", launchKind: "native_release", want: ""},
		{name: "idle empty", effectiveStatus: "", attemptKind: "", launchKind: "", want: ""},
		{name: "case and whitespace trimmed", effectiveStatus: "  DOING ", attemptKind: "native_release", want: "Deploying"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := taskActiveSubstage(tc.effectiveStatus, tc.attemptKind, tc.launchKind); got != tc.want {
				t.Fatalf("taskActiveSubstage(%q, %q, %q) = %q, want %q",
					tc.effectiveStatus, tc.attemptKind, tc.launchKind, got, tc.want)
			}
		})
	}
}

func TestHigherPrioritySubstage(t *testing.T) {
	tests := []struct {
		a, b string
		want string
	}{
		{"", "", ""},
		{"", "Waiting for checks", "Waiting for checks"},
		{"Waiting for checks", "Waiting to deploy", "Waiting to deploy"},
		{"Waiting to deploy", "Checking result", "Checking result"},
		{"Checking result", "Deploying", "Deploying"},
		{"Deploying", "Checking result", "Deploying"},
		{"Deploying", "Waiting to deploy", "Deploying"},
		{"Checking result", "Waiting for checks", "Checking result"},
		{"Waiting to deploy", "", "Waiting to deploy"},
	}

	for _, tc := range tests {
		if got := higherPrioritySubstage(tc.a, tc.b); got != tc.want {
			t.Fatalf("higherPrioritySubstage(%q, %q) = %q, want %q", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestQueryTaskCountsActiveSubstageInMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	type taskSpec struct {
		id            string
		status        string
		attemptStatus string
		revision      string
	}

	cases := []struct {
		name  string
		tasks []taskSpec
		want  string
	}{
		{
			name:  "deploying",
			tasks: []taskSpec{{id: "t-deploy", status: task.TaskStatusDoing, attemptStatus: task.AttemptStatusRunning, revision: task.NativeReleaseIntentMarker + `{}`}},
			want:  "Deploying",
		},
		{
			name:  "checking result verification",
			tasks: []taskSpec{{id: "t-verify", status: task.TaskStatusDoing, attemptStatus: task.AttemptStatusRunning, revision: task.VerificationIntentMarker + `{}`}},
			want:  "Checking result",
		},
		{
			name:  "checking result inspection",
			tasks: []taskSpec{{id: "t-inspect", status: task.TaskStatusDoing, attemptStatus: task.AttemptStatusRunning, revision: task.LiveInspectionMarker + `{}`}},
			want:  "Checking result",
		},
		{
			name:  "waiting to deploy",
			tasks: []taskSpec{{id: "t-wait-deploy", status: task.TaskStatusQueued, revision: task.NativeReleaseIntentMarker + `{}`}},
			want:  "Waiting to deploy",
		},
		{
			name:  "waiting for checks verification",
			tasks: []taskSpec{{id: "t-wait-verify", status: task.TaskStatusQueued, revision: task.VerificationIntentMarker + `{}`}},
			want:  "Waiting for checks",
		},
		{
			name:  "waiting for checks inspection",
			tasks: []taskSpec{{id: "t-wait-inspect", status: task.TaskStatusQueued, revision: task.LiveInspectionMarker + `{}`}},
			want:  "Waiting for checks",
		},
		{
			name:  "done is empty",
			tasks: []taskSpec{{id: "t-done", status: task.TaskStatusDone, revision: task.NativeReleaseIntentMarker + `{}`}},
			want:  "",
		},
		{
			name:  "idle ordinary execution is empty",
			tasks: []taskSpec{{id: "t-ordinary", status: task.TaskStatusDoing, attemptStatus: task.AttemptStatusRunning, revision: "Ordinary execution"}},
			want:  "",
		},
		{
			name: "highest priority wins across tasks in room and project",
			tasks: []taskSpec{
				{id: "t-1", status: task.TaskStatusQueued, revision: task.VerificationIntentMarker + `{}`},
				{id: "t-2", status: task.TaskStatusQueued, revision: task.NativeReleaseIntentMarker + `{}`},
				{id: "t-3", status: task.TaskStatusDoing, attemptStatus: task.AttemptStatusRunning, revision: task.LiveInspectionMarker + `{}`},
				{id: "t-4", status: task.TaskStatusDoing, attemptStatus: task.AttemptStatusRunning, revision: task.NativeReleaseIntentMarker + `{}`},
			},
			want: "Deploying",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := task.NewMemoryStore()
			s := &Server{taskSvc: task.NewService(store, nil)}
			roomID := "room-" + tc.name
			projectID := "proj-" + tc.name

			for _, spec := range tc.tasks {
				if err := store.CreateTask(ctx, &task.Task{
					ID:           spec.id,
					ProjectID:    projectID,
					SourceRoomID: roomID,
					Status:       spec.status,
					CreatedAt:    now,
					UpdatedAt:    now,
				}); err != nil {
					t.Fatal(err)
				}
				if spec.attemptStatus != "" {
					if err := store.CreateAttempt(ctx, &task.TaskAttempt{
						ID:        "att-" + spec.id,
						TaskID:    spec.id,
						AgentName: "agent",
						Status:    spec.attemptStatus,
						CreatedAt: now,
					}); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := store.SaveLaunch(ctx, task.TaskLaunch{
					TaskID:           spec.id,
					ProjectID:        projectID,
					RequestID:        "req-" + spec.id,
					OwnerID:          "owner",
					RoomID:           roomID,
					SourceRequestID:  "src-" + spec.id,
					AgentID:          "agent",
					Revision:         spec.revision,
					InstructionsHash: "hash",
					State:            "queued",
					CreatedAt:        now,
					AvailableAt:      now,
					ExpiresAt:        now.Add(time.Hour),
				}); err != nil {
					t.Fatal(err)
				}
				if spec.attemptStatus == task.AttemptStatusRunning {
					if err := store.FinishTaskLaunches(ctx, spec.id, "started"); err != nil {
						t.Fatal(err)
					}
				}
			}

			counts, err := s.queryTaskCounts(ctx)
			if err != nil {
				t.Fatalf("queryTaskCounts failed: %v", err)
			}
			if got := counts.Rooms[roomID].ActiveSubstage; got != tc.want {
				t.Fatalf("room ActiveSubstage = %q, want %q", got, tc.want)
			}
			if got := counts.Projects[projectID].ActiveSubstage; got != tc.want {
				t.Fatalf("project ActiveSubstage = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHandleListInboxThreadsIncludesActiveSubstage(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	store := task.NewMemoryStore()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj-substage",
		Title:     "Deploy Room",
		Topic:     "deploy",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateTask(ctx, &task.Task{
		ID:           "t-inbox-deploy",
		ProjectID:    "proj-substage",
		SourceRoomID: room.ID,
		Status:       task.TaskStatusDoing,
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{
		ID:        "att-inbox-deploy",
		TaskID:    "t-inbox-deploy",
		AgentName: "agent",
		Status:    task.AttemptStatusRunning,
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           "t-inbox-deploy",
		ProjectID:        "proj-substage",
		RequestID:        "req-inbox-deploy",
		OwnerID:          "owner",
		RoomID:           room.ID,
		SourceRequestID:  "src-inbox-deploy",
		AgentID:          "agent",
		Revision:         task.NativeReleaseIntentMarker + `{}`,
		InstructionsHash: "hash",
		State:            "running",
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	if err := store.FinishTaskLaunches(ctx, "t-inbox-deploy", "started"); err != nil {
		t.Fatal(err)
	}

	s := &Server{
		projectStudioRepo: repo,
		taskSvc:           task.NewService(store, nil),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/inbox", nil)
	rec := httptest.NewRecorder()
	s.handleListInboxThreads(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Threads []InboxThreadItem `json:"threads"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Threads) != 1 {
		t.Fatalf("got %d threads, want 1", len(resp.Threads))
	}
	if got := resp.Threads[0].ActiveSubstage; got != "Deploying" {
		t.Fatalf("ActiveSubstage = %q, want %q", got, "Deploying")
	}
}

func TestQueryTaskCountsActiveProjectVerificationStageInMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	store := task.NewMemoryStore()
	s := &Server{taskSvc: task.NewService(store, nil)}

	if err := store.CreateTask(ctx, &task.Task{ID: "t-code", ProjectID: "proj-1", SourceRoomID: "room-1", Status: task.TaskStatusDoing, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAttempt(ctx, &task.TaskAttempt{ID: "att-code", TaskID: "t-code", Status: task.AttemptStatusRunning, RunnerID: "runner-1", StartedAt: &now, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendLogs(ctx, "att-code", []task.LogRecord{{AttemptID: "att-code", Stream: "system", Line: `{"event":"execution_stage","stage":"project_verification","state":"started"}`, LoggedAt: now}}, 100); err != nil {
		t.Fatal(err)
	}

	counts, err := s.queryTaskCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := counts.Rooms["room-1"].ActiveSubstage; got != "Checking result" {
		t.Fatalf("room ActiveSubstage=%q, want Checking result", got)
	}
	if got := counts.Projects["proj-1"].ActiveSubstage; got != "Checking result" {
		t.Fatalf("project ActiveSubstage=%q, want Checking result", got)
	}

	// Repair round flips back to agent: ActiveSubstage clears.
	if err := store.AppendLogs(ctx, "att-code", []task.LogRecord{{AttemptID: "att-code", Stream: "system", Line: `{"event":"execution_stage","stage":"agent","state":"started"}`, LoggedAt: now.Add(time.Second)}}, 100); err != nil {
		t.Fatal(err)
	}
	counts, err = s.queryTaskCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := counts.Rooms["room-1"].ActiveSubstage; got != "" {
		t.Fatalf("after repair agent start: room ActiveSubstage=%q, want empty", got)
	}
}
