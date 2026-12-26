package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

func TestReportAbandonedDetachedWorkerUploadsTailAndFails(t *testing.T) {
	var (
		mu         sync.Mutex
		streamed   []string
		completion *CompleteAttemptRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/logs"):
			var req StreamLogsRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
				mu.Lock()
				for _, l := range req.Logs {
					streamed = append(streamed, l.Line)
				}
				mu.Unlock()
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case strings.HasSuffix(r.URL.Path, "/complete"):
			var req CompleteAttemptRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
				mu.Lock()
				completion = &req
				mu.Unlock()
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	logFile := filepath.Join(t.TempDir(), "att_abandoned.log")
	if err := os.WriteFile(logFile, []byte("booting worker\nFailed to initialize agent adapter: agy not found\n"), 0644); err != nil {
		t.Fatal(err)
	}

	r := NewRunner(&config.Config{
		RunnerID:        "instabox",
		RunnerServerURL: srv.URL,
	}, nil)
	r.reportAbandonedDetachedWorker("att_abandoned", &DetachedWorkerRecord{
		AttemptID: "att_abandoned",
		LogFile:   logFile,
	})

	mu.Lock()
	defer mu.Unlock()
	if len(streamed) != 2 {
		t.Fatalf("expected 2 streamed stderr lines, got %v", streamed)
	}
	if !strings.Contains(streamed[1], "agy not found") {
		t.Fatalf("expected stderr line to contain root cause, got %q", streamed[1])
	}
	if completion == nil {
		t.Fatal("expected failed completion report to be sent")
	}
	if completion.Status != task.AttemptStatusFailed || completion.ExitCode != 1 {
		t.Fatalf("unexpected completion payload: %+v", completion)
	}
	if !strings.Contains(completion.ErrorMessage, "agy not found") {
		t.Fatalf("expected error message to include last stderr line, got %q", completion.ErrorMessage)
	}
}

func TestMemoryStoreExternalRunnerScopedToProjectAndCodeLane(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	store := NewMemoryStore(taskStore)
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "instabox", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}

	queueTask := func(id, projectID, category, title string) *task.Task {
		created := &task.Task{
			ID:                id,
			ProjectID:         projectID,
			Title:             title,
			Instructions:      "test",
			Status:            task.TaskStatusQueued,
			ExecutionCategory: category,
			CreatedAt:         time.Now().UTC(),
			UpdatedAt:         time.Now().UTC(),
		}
		if err := taskStore.CreateTask(ctx, created); err != nil {
			t.Fatal(err)
		}
		if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
			ID:        "att_" + id,
			TaskID:    created.ID,
			AgentName: "agent_dev",
			Status:    task.AttemptStatusQueued,
			CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		return created
	}

	// Other project readonly task (like dojo HTTP check) must NOT be claimed.
	queueTask("dojo_ro", "proj_dojo", task.ExecutionCategoryReadOnly, "Cek HTTP dojo.cc/up")
	// Same project readonly task (not verification) must NOT be claimed.
	queueTask("cuan_ro", "proj_cuan", task.ExecutionCategoryReadOnly, "Readonly cuan")
	// Same project ops task must NOT be claimed.
	queueTask("cuan_ops", "proj_cuan", task.ExecutionCategoryOps, "Ops cuan")
	// Other project code task must NOT be claimed.
	queueTask("dojo_code", "proj_dojo", task.ExecutionCategoryCode, "Code dojo")

	extCtx := WithExternalVerification(ctx, true, "proj_cuan")
	if att, _, err := store.ClaimNextQueuedAttempt(extCtx, "instabox", time.Minute); err != nil || att != nil {
		t.Fatalf("expected external runner to skip out-of-scope tasks, got att=%+v err=%v", att, err)
	}

	// Same project code task MUST be claimable.
	expected := queueTask("cuan_code", "proj_cuan", task.ExecutionCategoryCode, "Code cuan")
	att, gotTask, err := store.ClaimNextQueuedAttempt(extCtx, "instabox", time.Minute)
	if err != nil || att == nil || gotTask == nil || gotTask.ID != expected.ID {
		t.Fatalf("expected external runner to claim proj_cuan code task, got att=%+v task=%+v err=%v", att, gotTask, err)
	}
}

func TestLastNonEmptyLine(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "trailing blank lines",
			input: "first line\n  last line  \n\n   \t \n",
			want:  "last line",
		},
		{
			name:  "empty string",
			input: "",
			want:  "",
		},
		{
			name:  "whitespace only",
			input: "\n  \n\t\n",
			want:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := lastNonEmptyLine(tc.input); got != tc.want {
				t.Fatalf("lastNonEmptyLine(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestLastNonEmptyLineSingleLine(t *testing.T) {
	input := "  \t single line \t  "
	want := "single line"
	if got := lastNonEmptyLine(input); got != want {
		t.Fatalf("lastNonEmptyLine(%q) = %q, want %q", input, got, want)
	}
}

func TestDetachedLauncherForwardsAgentBin(t *testing.T) {
	reg := NewWorkerRegistry(t.TempDir())
	launcher := NewDetachedLauncher(reg)
	launcher.SetAgentBinary("/opt/custom/bin/agy")

	var capturedArgs []string
	launcher.customCommandRunner = func(cmd *exec.Cmd) error {
		capturedArgs = append([]string(nil), cmd.Args...)
		return nil
	}

	claim := ClaimTaskResponse{
		Attempt: &task.TaskAttempt{ID: "att_agent_bin", TaskID: "task_1"},
		Task:    &task.Task{ID: "task_1", ProjectID: "proj_cuan", ExecutionCategory: task.ExecutionCategoryCode},
	}
	if _, err := launcher.Spawn(context.Background(), &config.Config{
		RunnerID:        "instabox",
		RunnerServerURL: "https://app.cuan.work",
	}, claim); err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	if !slices.Contains(capturedArgs, "--agent-bin=/opt/custom/bin/agy") {
		t.Fatalf("expected --agent-bin flag in worker args, got %v", capturedArgs)
	}
}

func TestExternalRunnerCodesInParallelWithLocalRunner(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	store := NewMemoryStore(taskStore)
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "runner-01", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "instabox", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	for i, id := range []string{"task_a", "task_b"} {
		created := &task.Task{
			ID:                id,
			ProjectID:         "proj_cuan",
			Title:             "Parallel code " + id,
			Instructions:      "isolated coding",
			Status:            task.TaskStatusQueued,
			ExecutionCategory: task.ExecutionCategoryCode,
			CreatedAt:         now.Add(time.Duration(i) * time.Second),
			UpdatedAt:         now.Add(time.Duration(i) * time.Second),
		}
		if err := taskStore.CreateTask(ctx, created); err != nil {
			t.Fatal(err)
		}
		if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
			ID:        "att_" + id,
			TaskID:    created.ID,
			AgentName: "agent_dev",
			Status:    task.AttemptStatusQueued,
			CreatedAt: created.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Local runner claims task_a first.
	attA, taskA, err := store.ClaimNextQueuedAttempt(ctx, "runner-01", time.Minute)
	if err != nil || attA == nil || taskA == nil || taskA.ID != "task_a" {
		t.Fatalf("local runner should claim task_a, got att=%+v task=%+v err=%v", attA, taskA, err)
	}

	// External runner (instabox) MUST claim task_b in parallel in the same project.
	extCtx := WithExternalVerification(ctx, true, "proj_cuan")
	attB, taskB, err := store.ClaimNextQueuedAttempt(extCtx, "instabox", time.Minute)
	if err != nil || attB == nil || taskB == nil || taskB.ID != "task_b" {
		t.Fatalf("expected external runner to code task_b in parallel, got att=%+v task=%+v err=%v", attB, taskB, err)
	}
}

func TestLocalRunnerCodesInParallelWithExternalRunner(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	store := NewMemoryStore(taskStore)
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "runner-01", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "instabox", Status: StatusIdle}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	for i, id := range []string{"task_a", "task_b"} {
		created := &task.Task{
			ID:                id,
			ProjectID:         "proj_cuan",
			Title:             "Parallel code " + id,
			Instructions:      "isolated coding",
			Status:            task.TaskStatusQueued,
			ExecutionCategory: task.ExecutionCategoryCode,
			CreatedAt:         now.Add(time.Duration(i) * time.Second),
			UpdatedAt:         now.Add(time.Duration(i) * time.Second),
		}
		if err := taskStore.CreateTask(ctx, created); err != nil {
			t.Fatal(err)
		}
		if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
			ID:        "att_" + id,
			TaskID:    created.ID,
			AgentName: "agent_dev",
			Status:    task.AttemptStatusQueued,
			CreatedAt: created.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// External runner (instabox) claims task_a first.
	extCtx := WithExternalVerification(ctx, true, "proj_cuan")
	attA, taskA, err := store.ClaimNextQueuedAttempt(extCtx, "instabox", time.Minute)
	if err != nil || attA == nil || taskA == nil || taskA.ID != "task_a" {
		t.Fatalf("external runner should claim task_a, got att=%+v task=%+v err=%v", attA, taskA, err)
	}

	// Without preferred external runner context, local runner must remain serialized.
	t.Setenv("CUAN_MAX_CODE_SLOTS", "1")
	if att, _, err := store.ClaimNextQueuedAttempt(ctx, "runner-01", time.Minute); err != nil || att != nil {
		t.Fatalf("expected local runner without preferred external runner to wait, got att=%+v err=%v", att, err)
	}

	// With preferred external runner context, local runner (runner-01) MUST claim task_b in parallel.
	localCtx := WithPreferredExternalRunner(ctx, "instabox")
	attB, taskB, err := store.ClaimNextQueuedAttempt(localCtx, "runner-01", time.Minute)
	if err != nil || attB == nil || taskB == nil || taskB.ID != "task_b" {
		t.Fatalf("expected local runner to code task_b in parallel while instabox runs task_a, got att=%+v task=%+v err=%v", attB, taskB, err)
	}
}

type faultInjectTaskStore struct {
	*task.MemoryStore
	listErrByTask    map[string]error
	launchByAttempt  map[string]*task.TaskLaunch
	launchErrByAttID map[string]error
}

func (f *faultInjectTaskStore) ListAttempts(ctx context.Context, taskID string) ([]*task.TaskAttempt, error) {
	if err, ok := f.listErrByTask[taskID]; ok && err != nil {
		return nil, err
	}
	return f.MemoryStore.ListAttempts(ctx, taskID)
}

func (f *faultInjectTaskStore) LaunchForAttempt(_ context.Context, attemptID string) (*task.TaskLaunch, error) {
	if err, ok := f.launchErrByAttID[attemptID]; ok && err != nil {
		return nil, err
	}
	return f.launchByAttempt[attemptID], nil
}

func TestLocalRunnerParallelClaimFailsClosedOnStoreErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	boom := errors.New("injected store read failure")

	newFixture := func() (*faultInjectTaskStore, *MemoryStore) {
		base := task.NewMemoryStore()
		ts := &faultInjectTaskStore{
			MemoryStore:      base,
			listErrByTask:    map[string]error{},
			launchByAttempt:  map[string]*task.TaskLaunch{},
			launchErrByAttID: map[string]error{},
		}
		store := NewMemoryStore(ts)
		if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "runner-01", Status: StatusIdle}); err != nil {
			t.Fatal(err)
		}
		if err := store.RegisterOrUpdateHeartbeat(ctx, &RunnerInfo{ID: "instabox", Status: StatusIdle}); err != nil {
			t.Fatal(err)
		}
		for i, id := range []string{"task_a", "task_b"} {
			created := &task.Task{
				ID:                id,
				ProjectID:         "proj_cuan",
				Title:             "Parallel code " + id,
				Instructions:      "isolated coding",
				Status:            task.TaskStatusQueued,
				ExecutionCategory: task.ExecutionCategoryCode,
				CreatedAt:         now.Add(time.Duration(i) * time.Second),
				UpdatedAt:         now.Add(time.Duration(i) * time.Second),
			}
			if err := base.CreateTask(ctx, created); err != nil {
				t.Fatal(err)
			}
			if err := base.CreateAttempt(ctx, &task.TaskAttempt{
				ID:        "att_" + id,
				TaskID:    created.ID,
				AgentName: "agent_dev",
				Status:    task.AttemptStatusQueued,
				CreatedAt: created.CreatedAt,
			}); err != nil {
				t.Fatal(err)
			}
		}
		// External runner claims task_a first.
		attA, _, err := store.ClaimNextQueuedAttempt(WithExternalVerification(ctx, true, "proj_cuan"), "instabox", time.Minute)
		if err != nil || attA == nil {
			t.Fatalf("external runner should claim task_a, got att=%+v err=%v", attA, err)
		}
		return ts, store
	}

	localCtx := WithPreferredExternalRunner(ctx, "instabox")

	cases := []struct {
		name      string
		setup     func(ts *faultInjectTaskStore)
		wantErr   error
		wantClaim bool
	}{
		{
			name:    "active attempt LaunchForAttempt error fails closed",
			setup:   func(ts *faultInjectTaskStore) { ts.launchErrByAttID["att_task_a"] = boom },
			wantErr: boom,
		},
		{
			name:    "candidate attempt LaunchForAttempt error fails closed",
			setup:   func(ts *faultInjectTaskStore) { ts.launchErrByAttID["att_task_b"] = boom },
			wantErr: boom,
		},
		{
			name:    "active task ListAttempts error fails closed",
			setup:   func(ts *faultInjectTaskStore) { ts.listErrByTask["task_a"] = boom },
			wantErr: boom,
		},
		{
			name:    "candidate task ListAttempts error fails closed",
			setup:   func(ts *faultInjectTaskStore) { ts.listErrByTask["task_b"] = boom },
			wantErr: boom,
		},
		{
			name: "active native-release intent blocks local runner",
			setup: func(ts *faultInjectTaskStore) {
				ts.launchByAttempt["att_task_a"] = &task.TaskLaunch{Revision: "Cuan native-release intent v1"}
			},
			wantClaim: false,
		},
		{
			name: "candidate native-release intent blocks local runner",
			setup: func(ts *faultInjectTaskStore) {
				ts.launchByAttempt["att_task_b"] = &task.TaskLaunch{Revision: "Cuan native-release intent v1"}
			},
			wantClaim: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CUAN_MAX_CODE_SLOTS", "1")
			ts, store := newFixture()
			tc.setup(ts)
			att, gotTask, err := store.ClaimNextQueuedAttempt(localCtx, "runner-01", time.Minute)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error %v, got att=%+v task=%+v err=%v", tc.wantErr, att, gotTask, err)
				}
				if att != nil || gotTask != nil {
					t.Fatalf("expected no claim on error, got att=%+v task=%+v", att, gotTask)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantClaim != (att != nil) {
				t.Fatalf("wantClaim=%v, got att=%+v task=%+v", tc.wantClaim, att, gotTask)
			}
		})
	}
}
