package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestRunnerComplete_StaleVerificationContextSettlesAttemptAndKeepsQueuedRevision(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	ctx := context.Background()
	now := time.Now().UTC()
	oldInstructions := "old verification instructions"
	revisedInstructions := "revised verification instructions"
	roomID := "91000000-0000-4000-8000-000000000001"
	tk := &task.Task{
		ID:           "task-stale-http",
		Title:        "Stale completion HTTP conflict test",
		ProjectID:    "proj-1",
		SourceRoomID: roomID,
		Status:       task.TaskStatusDoing,
		Instructions: oldInstructions,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := srv.taskSvc.Store().CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	reqOld := "req-verif-old"
	sum := sha256.Sum256([]byte(tk.ID + "\x00" + strings.ToLower(reqOld)))
	attID := "att_" + hex.EncodeToString(sum[:16])
	oldLaunch, err := srv.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           tk.ID,
		ProjectID:        "proj-1",
		RequestID:        reqOld,
		OwnerID:          "owner",
		RoomID:           roomID,
		SourceRequestID:  "src-old-http",
		AgentID:          "agent-1",
		Revision:         task.VerificationIntentMarker + `{"instructions_hash":"` + task.LaunchInstructionsHash(oldInstructions) + `"}`,
		InstructionsHash: task.LaunchInstructionsHash(oldInstructions),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimedOld, err := srv.taskSvc.ClaimLaunch(ctx, now, "worker-stale-http", oldLaunch.ID)
	if err != nil || claimedOld == nil {
		t.Fatalf("claim old launch: %v, %v", claimedOld, err)
	}
	if _, err := srv.runnerSvc.Heartbeat(ctx, runner.HeartbeatRequest{RunnerID: "runner-stale", Hostname: "host", CurrentAttemptID: attID}, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{
		ID:        attID,
		TaskID:    tk.ID,
		RunnerID:  "runner-stale",
		AgentName: "agent-1",
		Status:    task.AttemptStatusRunning,
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.taskSvc.FinishLaunch(ctx, claimedOld.ID, claimedOld.LeaseToken, "started", now, ""); err != nil {
		t.Fatal(err)
	}
	// Simulate owner updating instructions and queueing a revision while attID is running.
	if _, err := srv.taskSvc.UpdateTask(ctx, tk.ID, "owner", task.UpdateTaskRequest{Instructions: &revisedInstructions}); err != nil {
		t.Fatal(err)
	}
	revLaunch, err := srv.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           tk.ID,
		ProjectID:        "proj-1",
		RequestID:        "req-rev-http",
		OwnerID:          "owner",
		RoomID:           roomID,
		SourceRequestID:  "src-rev-http",
		AgentID:          "agent-1",
		InstructionsHash: task.LaunchInstructionsHash(revisedInstructions),
		CreatedAt:        now.Add(time.Second),
		AvailableAt:      now.Add(time.Second),
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	payload, _ := json.Marshal(runner.CompleteAttemptRequest{
		RunnerID: "runner-stale",
		Status:   task.AttemptStatusSucceeded,
		ExitCode: 0,
	})
	req, err := http.NewRequestWithContext(ctx, "POST", ts.URL+"/api/v1/runner/attempts/"+attID+"/complete", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for stale verification context, got %d", resp.StatusCode)
	}

	att, err := srv.taskSvc.GetAttempt(ctx, attID)
	if err != nil || att.Status != task.AttemptStatusInterrupted {
		t.Fatalf("expected stale attempt interrupted immediately, got %+v (%v)", att, err)
	}
	updatedTask, err := srv.taskSvc.GetTaskDetail(ctx, tk.ID)
	if err != nil || updatedTask.Status != task.TaskStatusQueued {
		t.Fatalf("expected task moved back to queued immediately, got %+v (%v)", updatedTask, err)
	}
	launch, err := srv.taskSvc.GetLaunch(ctx, revLaunch.ID)
	if err != nil || launch.State != "queued" {
		t.Fatalf("expected revision launch still queued, got %+v (%v)", launch, err)
	}
}
