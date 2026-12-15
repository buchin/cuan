package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/task"
)

// A detached worker used to depend entirely on its supervisor for the server
// lease: the supervisor heartbeat carries ActiveAttemptIDs, and a detached
// worker only ever wrote its local registry heartbeat file. When the supervisor
// was replaced by a deploy, survival required the new supervisor to adopt the
// worker by PID and start renewing the lease within the 120s lease window. When
// adoption missed, the server recorded "Runner heartbeat lost and lease
// expired" while the agent was still working.
//
// The worker must therefore be able to keep its own lease alive. This is the
// regression test for that contract.
func TestDetachedWorkerRenewsItsOwnLeaseWithoutSupervisor(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()

	now := time.Now().UTC()
	lease := now.Add(90 * time.Second)
	item := &task.Task{
		ID:                "task-self-lease",
		Title:             "Long audit",
		ExecutionCategory: task.ExecutionCategoryReadOnly,
		Status:            task.TaskStatusDoing,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := taskStore.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{
		ID:             "att-self-lease",
		TaskID:         item.ID,
		RunnerID:       "runner-01",
		Status:         task.AttemptStatusRunning,
		AttemptNumber:  1,
		StartedAt:      &now,
		CreatedAt:      now,
		LeaseExpiresAt: &lease,
	}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	runnerStore := NewMemoryStore(taskStore)
	svc := NewService(runnerStore, taskStore)

	var mu sync.Mutex
	var got RunnerInfo
	var heartbeats int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runner/heartbeat" {
			http.NotFound(w, r)
			return
		}
		var req HeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		heartbeats++
		mu.Unlock()
		resp, err := svc.Heartbeat(ctx, req, 2*time.Minute)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := &config.Config{
		RunnerID:                "runner-01",
		RunnerServerURL:         srv.URL,
		RunnerToken:             "test-token",
		RunnerWorkerRegistryDir: t.TempDir(),
	}
	r := NewRunner(cfg, nil)
	// No activeAttempts entry exists: the supervisor that spawned this worker is
	// gone, exactly like a worker that outlived a deploy without being adopted.

	cancel := r.startOwnLeaseKeepAlive(ctx, att.ID)
	if cancel == nil {
		t.Fatal("a detached worker must be able to renew its own lease")
	}
	defer cancel()

	deadline := time.Now().Add(10 * time.Second)
	var renewed *task.TaskAttempt
	for time.Now().Before(deadline) {
		cur, err := taskStore.GetAttempt(ctx, att.ID)
		if err == nil && cur != nil && cur.LeaseExpiresAt != nil && cur.LeaseExpiresAt.After(lease) {
			renewed = cur
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if renewed == nil {
		mu.Lock()
		n := heartbeats
		var info RunnerInfo
		info = got
		mu.Unlock()
		t.Fatalf("worker did not renew its own lease without a supervisor (heartbeats=%d, last runner row=%+v)", n, info)
	}
	if !renewed.LeaseExpiresAt.After(time.Now()) {
		t.Fatalf("renewed lease is not in the future: %s", renewed.LeaseExpiresAt)
	}
}

// Cancellation must still reach a worker that no supervisor is relaying for.
func TestDetachedWorkerSelfLeaseHonoursServerCancellation(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	now := time.Now().UTC()
	lease := now.Add(90 * time.Second)
	item := &task.Task{ID: "task-self-cancel", Title: "Cancelled audit", ExecutionCategory: task.ExecutionCategoryReadOnly, Status: task.TaskStatusDoing, CreatedAt: now, UpdatedAt: now}
	if err := taskStore.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	att := &task.TaskAttempt{ID: "att-self-cancel", TaskID: item.ID, RunnerID: "runner-01", Status: task.AttemptStatusRunning, AttemptNumber: 1, StartedAt: &now, CreatedAt: now, LeaseExpiresAt: &lease}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	cancelRequested := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cancel := cancelRequested
		mu.Unlock()
		var req HeartbeatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(HeartbeatResponse{
			Status:             "ok",
			LeaseDurationSec:   120,
			ShouldCancel:       cancel,
			CanceledAttemptIDs: []string{att.ID},
		})
	}))
	defer srv.Close()

	cfg := &config.Config{RunnerID: "runner-01", RunnerServerURL: srv.URL, RunnerToken: "test-token", RunnerWorkerRegistryDir: t.TempDir()}
	r := NewRunner(cfg, nil)

	stopped := make(chan string, 1)
	cancel := r.startOwnLeaseKeepAliveWithSignal(ctx, att.ID, func(id string) { stopped <- id })
	if cancel == nil {
		t.Fatal("keep-alive must start")
	}
	defer cancel()

	select {
	case id := <-stopped:
		if id != att.ID {
			t.Fatalf("cancelled attempt = %q, want %q", id, att.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server cancellation never reached the worker that owns the attempt")
	}
}
