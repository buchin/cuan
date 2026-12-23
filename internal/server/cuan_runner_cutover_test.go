package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/task"
)

func TestCuanRunnerDispatcherCutover_AttemptQueuedAndClaimed(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	ctx := context.Background()
	taskID := "task-cuan-runner-cutover-test"
	_ = srv.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:              taskID,
		ProjectID:       "default",
		SourceRoomID:    "11111111-1111-4111-8111-111111111111",
		SourceMessageID: "33333333-3333-4333-8333-333333333333",
		Title:           "Cutover Task for cuan-runner",
		Instructions:    "Verify dispatcher cutover to cuan-runner daemon",
	})
	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "worker-runner",
		Name:    "Worker Runner",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})

	// 1. Dispatch task launch via POST /api/v1/tasks/{id}/run-agent (default without specifying local_terminal)
	runURL := ts.URL + "/api/v1/tasks/" + taskID + "/run-agent"
	requestID := "22222222-2222-4222-8222-222222222222"
	reqPayload := `{"request_id":"` + requestID + `","agent_id":"worker-runner","revision":"Check the corrected result in the worker"}`
	req, err := http.NewRequestWithContext(ctx, "POST", runURL, bytes.NewReader([]byte(reqPayload)))
	if err != nil {
		t.Fatalf("failed to create run-agent request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("run-agent request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var errBody map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		t.Fatalf("expected 200 OK for run-agent, got %d: %v", resp.StatusCode, errBody)
	}

	var runResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&runResp); err != nil {
		t.Fatalf("failed to decode run-agent response: %v", err)
	}

	// Verify attempt is created with RunnerID: "cuan-runner" and status "queued"
	if runResp["status"] != string(task.AttemptStatusQueued) {
		t.Errorf("expected status '%s', got '%v'", task.AttemptStatusQueued, runResp["status"])
	}
	if runResp["runner_id"] != "cuan-runner" {
		t.Errorf("expected runner_id 'cuan-runner', got '%v'", runResp["runner_id"])
	}
	launch, err := srv.taskSvc.LatestLaunch(ctx, taskID)
	if err != nil || launch == nil {
		t.Fatalf("direct owner dispatch did not persist a recovery launch: %v", err)
	}
	if launch.RequestID != requestID || launch.SourceRequestID != requestID || launch.ProjectID != "default" || launch.OwnerID == "" {
		t.Fatalf("persisted launch lost its owner or scope binding: %+v", launch)
	}
	attemptID, ok := runResp["attempt_id"].(string)
	if !ok || attemptID == "" {
		t.Fatalf("expected non-empty attempt_id in response")
	}

	// Verify in database / task store
	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if bound := srv.ownerLaunchedLaunch(ctx, detail); bound == nil || bound.RoomID != detail.SourceRoomID || bound.OwnerID != launch.OwnerID {
		t.Fatalf("direct launch is not usable by owner interruption recovery: %+v", bound)
	}
	if detail.Status != task.TaskStatusQueued {
		t.Errorf("expected task status '%s', got '%s'", task.TaskStatusQueued, detail.Status)
	}
	if detail.LatestAttempt == nil {
		t.Fatalf("expected task to have a latest attempt")
	}
	if detail.LatestAttempt.RunnerID != "cuan-runner" {
		t.Errorf("expected attempt RunnerID 'cuan-runner', got '%s'", detail.LatestAttempt.RunnerID)
	}
	if detail.LatestAttempt.Status != task.AttemptStatusQueued {
		t.Errorf("expected attempt status '%s', got '%s'", task.AttemptStatusQueued, detail.LatestAttempt.Status)
	}

	// Verify the same feedback reaches the runner via the normal claim handler.
	srv.cfg.RunnerLeaseDuration = 30 * time.Second
	claimRequest := httptest.NewRequest("POST", "/api/v1/runner/claim", strings.NewReader(`{"runner_id":"cuan-runner"}`))
	claimResponse := httptest.NewRecorder()
	srv.handleRunnerClaim(claimResponse, claimRequest)
	if claimResponse.Code != http.StatusOK {
		t.Fatalf("runner claim failed: %d %s", claimResponse.Code, claimResponse.Body)
	}
	var claimResp runner.ClaimTaskResponse
	if err := json.Unmarshal(claimResponse.Body.Bytes(), &claimResp); err != nil {
		t.Fatal(err)
	}
	if claimResp.TaskAgent == nil {
		t.Fatal("runner did not receive the task capability")
	}
	guidance, err := os.ReadFile(filepath.Join(filepath.Dir(claimResp.TaskAgent.ArtifactsDir), "session.md"))
	if err != nil || !strings.Contains(string(guidance), "Check the corrected result in the worker") {
		t.Fatalf("owner revision was dropped before worker execution: %v", err)
	}
	if !claimResp.Claimed {
		t.Fatalf("expected cuan-runner to claim the queued attempt, but claim was false")
	}
	if claimResp.Attempt == nil || claimResp.Attempt.ID != attemptID {
		t.Fatalf("expected claimed attempt to match %s, got %+v", attemptID, claimResp.Attempt)
	}
	if claimResp.Attempt.Status != task.AttemptStatusRunning {
		t.Errorf("expected claimed attempt status '%s', got '%s'", task.AttemptStatusRunning, claimResp.Attempt.Status)
	}
	if claimResp.Attempt.RunnerID != "cuan-runner" {
		t.Errorf("expected claimed attempt RunnerID 'cuan-runner', got '%s'", claimResp.Attempt.RunnerID)
	}

	// Verify task transitioned to doing after claim
	detailAfterClaim, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTaskDetail after claim failed: %v", err)
	}
	if detailAfterClaim.Status != task.TaskStatusDoing {
		t.Errorf("expected task status '%s' after claim, got '%s'", task.TaskStatusDoing, detailAfterClaim.Status)
	}
}

func TestRunTaskAgentDirectLaunchRequeuesBlockedTask(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	ctx := context.Background()
	taskID := "task-direct-run-blocked"
	requestID := cuanDB.GenerateUUID()
	if err := srv.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:           taskID,
		ProjectID:    "default",
		Title:        "Resume explicitly requested blocked work",
		Instructions: "Resume the existing task within its saved scope.",
		Status:       task.TaskStatusBlocked,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "agent_direct_retry",
		Name:    "Direct Retry Agent",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	}); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/tasks/"+taskID+"/run-agent", strings.NewReader(`{"request_id":"`+requestID+`","agent_id":"agent_direct_retry"}`))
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
	if resp.StatusCode != http.StatusOK {
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		t.Fatalf("blocked direct run was not admitted: status=%d body=%v", resp.StatusCode, body)
	}

	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != task.TaskStatusQueued || detail.LatestAttempt == nil || detail.LatestAttempt.Status != task.AttemptStatusQueued {
		t.Fatalf("explicit run did not requeue and reserve an attempt: status=%s latest=%+v", detail.Status, detail.LatestAttempt)
	}
	launch, err := srv.taskSvc.LatestLaunch(ctx, taskID)
	if err != nil || launch == nil || launch.State != "started" {
		t.Fatalf("explicit run did not retain a started durable launch: launch=%+v err=%v", launch, err)
	}
}

func TestTaskLaunchQueue_CutoverToCuanRunner(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()

	now := time.Now().UTC()
	msgID := cuanDB.GenerateUUID()
	reqID := cuanDB.GenerateUUID()
	roomID := "room_launch_01"

	instructions := "Verify task_launch_queue cuts over to cuan-runner"
	taskID := "task-launch-cuan-runner"
	projID := "proj_cutover"
	if srv.projectSvc != nil && srv.projectSvc.Store() != nil {
		_ = srv.projectSvc.Store().CreateProject(ctx, &project.Project{
			ID:   projID,
			Name: "Cutover Project",
		})
	}
	if srv.projectRepo != nil {
		_ = srv.projectRepo.CreateProject(ctx, &cuanDB.Project{
			ID:   projID,
			Name: "Cutover Project",
		})
	}
	_ = srv.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:              taskID,
		Title:           "Launch Queue Task",
		Instructions:    instructions,
		ProjectID:       projID,
		SourceRoomID:    roomID,
		SourceMessageID: msgID,
	})
	_ = srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{
		ID:      "agent_launch",
		Name:    "Agent Launch",
		Harness: "agy",
		Enabled: true,
		Status:  cuanDB.AgentStatusActive,
	})

	savedLaunch, err := srv.taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           taskID,
		ProjectID:        projID,
		RequestID:        reqID,
		OwnerID:          "owner",
		RoomID:           roomID,
		SourceRequestID:  reqID,
		AgentID:          "agent_launch",
		InstructionsHash: task.LaunchInstructionsHash(instructions),
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("SaveLaunch failed: %v", err)
	}

	claimedLaunch, err := srv.taskSvc.ClaimLaunch(ctx, now, "lease_01", savedLaunch.ID)
	if err != nil {
		t.Fatalf("ClaimLaunch failed: %v", err)
	}
	if claimedLaunch == nil {
		t.Fatalf("expected launch to be claimed")
	}

	// Setup inbox request for authorization
	if repo, ok := srv.projectStudioRepo.(cuanDB.InboxRequestRepository); ok {
		_, _, _ = repo.AcceptInboxRequest(ctx, cuanDB.InboxRequest{
			RequestID: reqID,
			MessageID: msgID,
			OwnerID:   "owner",
			RoomID:    roomID,
			State:     "queued",
			Deadline:  now.Add(time.Hour),
		}, &cuanDB.ProjectMessage{
			ID:         msgID,
			RoomID:     roomID,
			AuthorType: "user",
			Content:    "Run execution",
			CreatedAt:  now,
		})
	}

	// Execute queued task launch
	result := srv.executeQueuedTaskLaunch(ctx, *claimedLaunch, false)
	t.Logf("executeQueuedTaskLaunch result: %s", result)
	if strings.Contains(strings.ToLower(result), "could not start") || strings.Contains(result, "Execution could not be confirmed") {
		t.Fatalf("saved launch was reported as failed after the queued start: %s", result)
	}
	finishedLaunch, err := srv.taskSvc.GetLaunch(ctx, savedLaunch.ID)
	if err != nil || finishedLaunch.State != "started" {
		t.Fatalf("queued dispatcher did not finish its own launch claim: launch=%+v err=%v", finishedLaunch, err)
	}

	// Verify attempt created with cuan-runner and status queued
	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTaskDetail failed: %v", err)
	}
	if detail.LatestAttempt == nil {
		t.Fatalf("expected latest attempt to exist")
	}
	if detail.LatestAttempt.RunnerID != "cuan-runner" {
		t.Errorf("expected RunnerID 'cuan-runner', got '%s'", detail.LatestAttempt.RunnerID)
	}
	if detail.LatestAttempt.Status != task.AttemptStatusQueued {
		t.Errorf("expected attempt status '%s', got '%s'", task.AttemptStatusQueued, detail.LatestAttempt.Status)
	}
}

func TestTaskLaunchQueueTreatsReusedInFlightLaunchAsAccepted(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()
	baseStore := srv.taskSvc.Store()
	launchStore, ok := baseStore.(task.LaunchStore)
	if !ok {
		t.Fatal("task store does not support durable launches")
	}
	now := time.Now().UTC()
	taskID := "task-launch-already-in-flight"
	requestID := cuanDB.GenerateUUID()
	instructions := "Complete the saved task without starting duplicate work."
	if err := srv.taskSvc.Store().CreateTask(ctx, &task.Task{ID: taskID, Title: "Already running launch", Instructions: instructions, ProjectID: "default", Status: task.TaskStatusQueued}); err != nil {
		t.Fatal(err)
	}
	if err := srv.agentRepo.CreateAgent(ctx, &cuanDB.Agent{ID: "agent_launch", Name: "Agent Launch", Harness: "agy", Enabled: true, Status: cuanDB.AgentStatusActive}); err != nil {
		t.Fatal(err)
	}
	saved, err := srv.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: taskID, ProjectID: "default", RequestID: requestID, OwnerID: "owner", RoomID: "room_launch_in_flight", SourceRequestID: requestID, AgentID: "agent_launch", InstructionsHash: task.LaunchInstructionsHash(instructions), CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := srv.taskSvc.ClaimLaunch(ctx, now, "launch-in-flight-lease", saved.ID)
	if err != nil || claimed == nil {
		t.Fatalf("could not claim launch: launch=%+v err=%v", claimed, err)
	}
	// The internal 202 response itself confirms that this exact claimed launch
	// is active. A second read is unnecessary and can turn a transient database
	// read failure into an unconfirmed-launch error bubble.
	faultStore := &failRepeatedLaunchReadStore{Store: baseStore, LaunchStore: launchStore}
	srv.taskSvc = task.NewService(faultStore, nil)
	// Model another same-task handler holding the process-start lock. The route
	// returns 202 with this exact durable launch; that is pending work, not a
	// launch failure and not permission to create a second attempt.
	srv.taskLaunches.Store(taskID, true)
	result := srv.executeQueuedTaskLaunch(ctx, *claimed, false)
	if strings.Contains(strings.ToLower(result), "could not start") || strings.Contains(result, "Execution could not be confirmed") {
		t.Fatalf("reused in-flight launch was reported as failed: %s", result)
	}
	if !strings.Contains(result, "already being processed") && !strings.Contains(result, "already being handled by a saved launch") {
		t.Fatalf("expected a pending launch response, got: %s", result)
	}
	current, err := launchStore.GetLaunch(ctx, saved.ID)
	if err != nil || current.State != "claimed" {
		t.Fatalf("in-flight launch was left in an invalid state: launch=%+v err=%v", current, err)
	}
	if faultStore.getLaunchCalls != 1 {
		t.Fatalf("same-claim acceptance should not require a second launch read, got %d reads", faultStore.getLaunchCalls)
	}
	detail, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil || detail.LatestAttempt != nil {
		t.Fatalf("reused in-flight launch created another attempt: detail=%+v err=%v", detail, err)
	}
}

func TestDuplicateStartDuringPrelaunchLockIsAcknowledged(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()
	ownerID, err := srv.authSvc.OwnerID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	taskID := "task-prelaunch-lock-duplicate"
	requestID := cuanDB.GenerateUUID()
	srv.taskLaunches.Store(taskID, taskLaunchFlight{OwnerID: ownerID, RequestID: requestID})

	request := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+taskID+"/run-agent", strings.NewReader(`{"request_id":"`+requestID+`","agent_id":"agent_cuan"}`))
	response := httptest.NewRecorder()
	srv.runTaskAgent(response, request, taskID, runTaskAgentPayload{RequestID: requestID, AgentID: "agent_cuan"}, ownerID)
	if response.Code != http.StatusAccepted {
		t.Fatalf("same-owner duplicate start returned %d: %s", response.Code, response.Body.String())
	}
	var accepted struct {
		Status    string `json:"status"`
		TaskID    string `json:"task_id"`
		RequestID string `json:"request_id"`
		LaunchID  string `json:"launch_id"`
		Reused    bool   `json:"reused"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Status != "starting" || accepted.TaskID != taskID || accepted.RequestID != requestID || accepted.LaunchID != task.LaunchID(taskID, requestID) || !accepted.Reused {
		t.Fatalf("duplicate start was not acknowledged as the same in-flight request: %+v", accepted)
	}
	otherRequest := httptest.NewRecorder()
	otherRequestID := cuanDB.GenerateUUID()
	srv.runTaskAgent(otherRequest, request, taskID, runTaskAgentPayload{RequestID: otherRequestID, AgentID: "agent_cuan"}, ownerID)
	if otherRequest.Code != http.StatusConflict {
		t.Fatalf("a distinct request was treated as the same in-flight start: %d %s", otherRequest.Code, otherRequest.Body.String())
	}
}

func TestDuplicateStartFindsActiveAttemptWhenLatestLaunchStopped(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()
	ownerID, err := srv.authSvc.OwnerID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	room := srv.resolveConversationContext(ctx, "agent_cuan", "")
	taskID := "task-active-attempt-behind-stopped-launch"
	instructions := "Complete the approved task once."
	if err := srv.taskSvc.Store().CreateTask(ctx, &task.Task{ID: taskID, ProjectID: "default", SourceRoomID: room.RoomID, Title: "Existing active work", Instructions: instructions, Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	requestID := cuanDB.GenerateUUID()
	launch, err := srv.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: taskID, ProjectID: "default", RequestID: requestID, OwnerID: ownerID, RoomID: room.RoomID, SourceRequestID: requestID, AgentID: "agent_cuan", InstructionsHash: task.LaunchInstructionsHash(instructions), CreatedAt: now, AvailableAt: now, ExpiresAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := srv.taskSvc.ClaimLaunch(ctx, now, "stopped-launch-lease", launch.ID)
	if err != nil || claimed == nil {
		t.Fatalf("could not claim fixture launch: launch=%+v err=%v", claimed, err)
	}
	attempt, err := srv.taskSvc.CreateAttempt(ctx, taskID, ownerID, task.CreateAttemptRequest{RunnerID: "cuan-runner", AgentName: "agent_cuan", RequestID: requestID})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.taskSvc.FinishLaunch(ctx, launch.ID, claimed.LeaseToken, "stopped", now, task.ConcurrentTaskLaunchError); err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	if !srv.respondExistingTaskLaunch(response, ctx, taskID, ownerID) {
		t.Fatalf("active owner-bound attempt was hidden by the stopped latest launch: %s", response.Body.String())
	}
	if response.Code != http.StatusAccepted {
		t.Fatalf("existing active attempt returned %d: %s", response.Code, response.Body.String())
	}
	var accepted struct {
		Status    string `json:"status"`
		TaskID    string `json:"task_id"`
		LaunchID  string `json:"launch_id"`
		RequestID string `json:"request_id"`
		AttemptID string `json:"attempt_id"`
		Reused    bool   `json:"reused"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Status != "queued" || accepted.TaskID != taskID || accepted.LaunchID != launch.ID || accepted.RequestID != requestID || accepted.AttemptID != attempt.ID || !accepted.Reused {
		t.Fatalf("active attempt acknowledgement lost its durable identity: %+v", accepted)
	}
}

func TestQueuedLaunchWaitsForOwnerBoundAttemptFromAnotherLaunch(t *testing.T) {
	srv, _ := setupTestChatServer(t)
	ctx := context.Background()
	ownerID, err := srv.authSvc.OwnerID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	room := srv.resolveConversationContext(ctx, "agent_cuan", "")
	taskID := "task-second-launch-waits-for-active-attempt"
	instructions := "Complete the approved task once."
	if err := srv.taskSvc.Store().CreateTask(ctx, &task.Task{ID: taskID, ProjectID: "default", SourceRoomID: room.RoomID, Title: "Existing active work", Instructions: instructions, Status: task.TaskStatusQueued, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	createLaunch := func(requestID string, createdAt time.Time) *task.TaskLaunch {
		t.Helper()
		launch, err := srv.taskSvc.SaveLaunch(ctx, task.TaskLaunch{TaskID: taskID, ProjectID: "default", RequestID: requestID, OwnerID: ownerID, RoomID: room.RoomID, SourceRequestID: requestID, AgentID: "agent_cuan", InstructionsHash: task.LaunchInstructionsHash(instructions), CreatedAt: createdAt, AvailableAt: createdAt, ExpiresAt: createdAt.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return launch
	}
	activeRequestID := cuanDB.GenerateUUID()
	queuedRequestID := cuanDB.GenerateUUID()
	queuedLaunch := createLaunch(queuedRequestID, now.Add(time.Second))
	claimed, err := srv.taskSvc.ClaimLaunch(ctx, now.Add(2*time.Second), "second-launch-lease", queuedLaunch.ID)
	if err != nil || claimed == nil {
		t.Fatalf("could not claim the second launch: launch=%+v err=%v", claimed, err)
	}
	activeAttempt := &task.TaskAttempt{ID: task.AttemptRequestID(taskID, activeRequestID), TaskID: taskID, RunnerID: "cuan-runner", AgentName: "agent_cuan", Status: task.AttemptStatusQueued, CreatedAt: now.Add(3 * time.Second)}
	if err := srv.taskSvc.Store().CreateAttempt(ctx, activeAttempt); err != nil {
		t.Fatal(err)
	}
	activeLaunch := createLaunch(activeRequestID, now)
	srv.taskLaunches.Store(taskID, taskLaunchFlight{OwnerID: ownerID})

	out := srv.executeQueuedTaskLaunch(ctx, *claimed, false)
	latest, err := srv.taskSvc.GetTaskDetail(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := srv.taskSvc.GetLaunch(ctx, queuedLaunch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.Attempts) != 1 || latest.LatestAttempt.ID != activeAttempt.ID {
		t.Fatalf("duplicate launch created another attempt: attempts=%d latest=%+v", len(latest.Attempts), latest.LatestAttempt)
	}
	if queued.State != "queued" || queued.SafeError != task.ActiveAttemptLaunchError {
		t.Fatalf("second launch did not wait behind active owner work: %+v", queued)
	}
	if strings.Contains(strings.ToLower(out), "could not start") || strings.Contains(out, task.ConcurrentTaskLaunchError) {
		t.Fatalf("active task execution was presented as a launch failure: %s", out)
	}
	if activeLaunch.ID == queued.ID {
		t.Fatal("fixture launches unexpectedly share an identity")
	}
}

type failRepeatedLaunchReadStore struct {
	task.Store
	task.LaunchStore
	getLaunchCalls int
}

func (s *failRepeatedLaunchReadStore) GetLaunch(ctx context.Context, id string) (*task.TaskLaunch, error) {
	s.getLaunchCalls++
	if s.getLaunchCalls > 1 {
		return nil, errors.New("transient launch read failure")
	}
	return s.LaunchStore.GetLaunch(ctx, id)
}
