package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestProjectLevelTaskQueueAndLock(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping project queue concurrency test in short mode")
	}
	s, _, call, _ := inboxFixture(t)
	prepareTaskReporter(t, s)

	ctx := context.Background()
	projectID := "proj_concurrency_serial_1"

	// Create a test project with a valid local path
	projDir := t.TempDir()
	store := project.NewMemoryStore()
	store.CreateProject(ctx, &project.Project{
		ID:        projectID,
		Name:      "Concurrency Test Project",
		LocalPath: projDir,
	})
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())

	// 1. Create two tasks on the same project
	t1Payload := `{"request_id":"` + db.GenerateUUID() + `","project_id":"` + projectID + `","title":"Task 1","instructions":"Instructions 1"}`
	res1 := call("POST", "/api/v1/tasks", t1Payload)
	if res1.Code != http.StatusCreated {
		t.Fatalf("create task 1 failed: %d %s", res1.Code, res1.Body.String())
	}
	var task1 task.Task
	_ = json.Unmarshal(res1.Body.Bytes(), &task1)

	t2Payload := `{"request_id":"` + db.GenerateUUID() + `","project_id":"` + projectID + `","title":"Task 2","instructions":"Instructions 2"}`
	res2 := call("POST", "/api/v1/tasks", t2Payload)
	if res2.Code != http.StatusCreated {
		t.Fatalf("create task 2 failed: %d %s", res2.Code, res2.Body.String())
	}
	var task2 task.Task
	_ = json.Unmarshal(res2.Body.Bytes(), &task2)

	// 2. Start Task 1
	run1 := call("POST", "/api/v1/tasks/"+task1.ID+"/run-agent", `{"request_id":"`+db.GenerateUUID()+`","agent_id":"agent_lifecycle"}`)
	if run1.Code != http.StatusOK {
		t.Fatalf("start task 1 failed: %d %s", run1.Code, run1.Body.String())
	}

	// Verify project lock is active
	if !s.isProjectActive(ctx, projectID, "") {
		t.Fatalf("expected project to be active while task 1 is running")
	}

	// 3. Attempt to run Task 2 concurrently while Task 1 is running
	run2 := call("POST", "/api/v1/tasks/"+task2.ID+"/run-agent", `{"request_id":"`+db.GenerateUUID()+`","agent_id":"agent_lifecycle"}`)
	if run2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for concurrent project task, got %d: %s", run2.Code, run2.Body.String())
	}
	if !strings.Contains(run2.Body.String(), "project_concurrency_busy") {
		t.Fatalf("expected code project_concurrency_busy, got %s", run2.Body.String())
	}

	// Verify Task 2 transitioned to 'queued' status
	detail2, err := s.taskSvc.GetTaskDetail(ctx, task2.ID)
	if err != nil {
		t.Fatalf("get task 2 detail failed: %v", err)
	}
	if detail2.Status != task.TaskStatusQueued && detail2.Status != "queued" {
		t.Fatalf("expected task 2 status to be queued, got %s", detail2.Status)
	}

	// 3b. Verify Scrum Master Live Runner State & API Endpoint
	resState := call("GET", "/api/v1/projects/"+projectID+"/runner-state", "")
	if resState.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from runner-state endpoint, got %d: %s", resState.Code, resState.Body.String())
	}
	var runnerState ProjectRunnerStateResponse
	if err := json.Unmarshal(resState.Body.Bytes(), &runnerState); err != nil {
		t.Fatalf("failed to decode runner state response: %v", err)
	}
	if !runnerState.IsLocked {
		t.Fatalf("expected is_locked to be true while task 1 is executing")
	}
	if runnerState.ActiveRunner == nil || runnerState.ActiveRunner.TaskID != task1.ID {
		t.Fatalf("expected active_runner to be task1 (%s), got: %+v", task1.ID, runnerState.ActiveRunner)
	}
	if len(runnerState.QueuedTasks) != 1 || runnerState.QueuedTasks[0].TaskID != task2.ID {
		t.Fatalf("expected 1 queued task (task2 %s), got: %+v", task2.ID, runnerState.QueuedTasks)
	}
	if runnerState.QueuedTasks[0].QueuePosition != 1 {
		t.Errorf("expected queue_position 1, got %d", runnerState.QueuedTasks[0].QueuePosition)
	}

	// Verify Scrum Master Prompt context contains live runner snapshot
	promptSnippet := s.formatProjectRunnerLiveState(ctx, projectID)
	if !strings.Contains(promptSnippet, "Concurrency Lock Status: [LOCKED]") {
		t.Fatalf("expected SM prompt snippet to contain LOCKED status, got: %s", promptSnippet)
	}
	if !strings.Contains(promptSnippet, task1.ID) {
		t.Fatalf("expected SM prompt snippet to contain active task ID %s, got: %s", task1.ID, promptSnippet)
	}
	if !strings.Contains(promptSnippet, task2.ID) {
		t.Fatalf("expected SM prompt snippet to contain queued task ID %s, got: %s", task2.ID, promptSnippet)
	}

	// 4. Wait for Task 1 to finish
	waitWorkspaceTask(t, s, task1.ID, "succeeded")

	// Wait until runner state releases task 1's lock or task 2 starts
	waitUntil(t, 2*time.Second, "task 1 session/launch settle", func() bool {
		res := call("GET", "/api/v1/projects/"+projectID+"/runner-state", "")
		var rs ProjectRunnerStateResponse
		_ = json.Unmarshal(res.Body.Bytes(), &rs)
		d2, _ := s.taskSvc.GetTaskDetail(ctx, task2.ID)
		return !rs.IsLocked || (d2 != nil && d2.LatestAttempt != nil)
	})

	// 5. Now Task 2 runs serially (auto-claimed or manual trigger)
	detail2Current, _ := s.taskSvc.GetTaskDetail(ctx, task2.ID)
	if detail2Current.LatestAttempt == nil {
		run2After := call("POST", "/api/v1/tasks/"+task2.ID+"/run-agent", `{"request_id":"`+db.GenerateUUID()+`","agent_id":"agent_lifecycle"}`)
		if run2After.Code != http.StatusOK && run2After.Code != http.StatusConflict {
			t.Fatalf("expected task 2 to start after task 1 finished, got %d: %s", run2After.Code, run2After.Body.String())
		}
	}

	// Wait for Task 2 to finish
	waitWorkspaceTask(t, s, task2.ID, "succeeded")

	// Verify history shows both tasks ran sequentially without overlapping
	h1 := s.terminalManager.GetTaskHistory(task1.ID)
	h2 := s.terminalManager.GetTaskHistory(task2.ID)
	if len(h1) == 0 || len(h2) == 0 {
		t.Fatalf("expected histories for both tasks, got h1=%d, h2=%d", len(h1), len(h2))
	}
	if h2[0].StartedAt.Before(h1[0].FinishedAt) {
		t.Errorf("expected serial execution: task 2 started at %v before task 1 finished at %v", h2[0].StartedAt, h1[0].FinishedAt)
	}

	// Verify runner state releases lock deterministically after all tasks finish
	var runnerStateAfter ProjectRunnerStateResponse
	waitUntil(t, 2*time.Second, "runner lock released and queue empty", func() bool {
		resStateAfter := call("GET", "/api/v1/projects/"+projectID+"/runner-state", "")
		runnerStateAfter = ProjectRunnerStateResponse{}
		_ = json.Unmarshal(resStateAfter.Body.Bytes(), &runnerStateAfter)
		return !runnerStateAfter.IsLocked && len(runnerStateAfter.QueuedTasks) == 0
	})
}

func TestProjectReconcileSelfHealing(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	prepareTaskReporter(t, s)

	ctx := context.Background()
	projectID := "proj_reconcile_test"

	projDir := t.TempDir()
	store := project.NewMemoryStore()
	store.CreateProject(ctx, &project.Project{
		ID:        projectID,
		Name:      "Reconcile Test Project",
		LocalPath: projDir,
	})
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())

	res := call("POST", "/api/v1/projects/"+projectID+"/reconcile", "")
	if res.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", res.Code, res.Body.String())
	}
	var body map[string]interface{}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "reconciled" || body["project_id"] != projectID {
		t.Fatalf("unexpected response: %v", body)
	}
}

func TestProjectLevelTaskQueueAutoClaimOnIdle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping project queue auto-claim test in short mode")
	}
	s, _, call, _ := inboxFixture(t)
	prepareTaskReporter(t, s)

	ctx := context.Background()
	projectID := "proj_concurrency_auto_claim_1"

	projDir := t.TempDir()
	store := project.NewMemoryStore()
	store.CreateProject(ctx, &project.Project{
		ID:        projectID,
		Name:      "Auto Claim Test Project",
		LocalPath: projDir,
	})
	s.projectSvc = project.NewService(store, nil, "", t.TempDir())

	// 1. Create two tasks on the same project
	t1Payload := `{"request_id":"` + db.GenerateUUID() + `","project_id":"` + projectID + `","title":"Task 1","instructions":"Instructions 1"}`
	res1 := call("POST", "/api/v1/tasks", t1Payload)
	if res1.Code != http.StatusCreated {
		t.Fatalf("create task 1 failed: %d %s", res1.Code, res1.Body.String())
	}
	var task1 task.Task
	_ = json.Unmarshal(res1.Body.Bytes(), &task1)

	t2Payload := `{"request_id":"` + db.GenerateUUID() + `","project_id":"` + projectID + `","title":"Task 2","instructions":"Instructions 2"}`
	res2 := call("POST", "/api/v1/tasks", t2Payload)
	if res2.Code != http.StatusCreated {
		t.Fatalf("create task 2 failed: %d %s", res2.Code, res2.Body.String())
	}
	var task2 task.Task
	_ = json.Unmarshal(res2.Body.Bytes(), &task2)

	// 2. Start Task 1
	run1 := call("POST", "/api/v1/tasks/"+task1.ID+"/run-agent", `{"request_id":"`+db.GenerateUUID()+`","agent_id":"agent_lifecycle"}`)
	if run1.Code != http.StatusOK {
		t.Fatalf("start task 1 failed: %d %s", run1.Code, run1.Body.String())
	}

	// Verify project lock is active
	if !s.isProjectActive(ctx, projectID, "") {
		t.Fatalf("expected project to be active while task 1 is running")
	}

	// Check /api/v1/terminal/active reports active for projectID
	termResActive := call("GET", "/api/v1/terminal/active?project_id="+projectID, "")
	if termResActive.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from terminal/active, got %d: %s", termResActive.Code, termResActive.Body.String())
	}
	var termActiveMap map[string]interface{}
	_ = json.Unmarshal(termResActive.Body.Bytes(), &termActiveMap)
	if termActiveMap["active"] != true {
		t.Fatalf("expected terminal active=true while task 1 runs, got: %v", termActiveMap)
	}

	// 3. Attempt to run Task 2 concurrently while Task 1 is running
	run2 := call("POST", "/api/v1/tasks/"+task2.ID+"/run-agent", `{"request_id":"`+db.GenerateUUID()+`","agent_id":"agent_lifecycle"}`)
	if run2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for concurrent project task, got %d: %s", run2.Code, run2.Body.String())
	}

	// Verify Task 2 is queued
	detail2, err := s.taskSvc.GetTaskDetail(ctx, task2.ID)
	if err != nil {
		t.Fatalf("get task 2 detail failed: %v", err)
	}
	if detail2.Status != task.TaskStatusQueued {
		t.Fatalf("expected task 2 status to be queued, got %s", detail2.Status)
	}

	// 4. Wait for Task 1 to finish
	waitWorkspaceTask(t, s, task1.ID, "succeeded")

	// Verify that once Task 1 finishes, runner lock for Task 1 is released
	if s.isProjectActive(ctx, projectID, task2.ID) {
		t.Fatalf("expected project lock for task 1 to be released after task 1 finished")
	}

	// 5. Trigger idle evaluation (or watchdog cycle)
	s.evaluateIdleRunnerQueues(ctx)

	// 6. Verify Task 2 automatically started without manual run-agent call!
	// Poll waitWorkspaceTask for Task 2 to reach succeeded
	waitWorkspaceTask(t, s, task2.ID, "succeeded")

	// Verify Task 2 completed successfully
	detail2After, err := s.taskSvc.GetTaskDetail(ctx, task2.ID)
	if err != nil {
		t.Fatalf("get task 2 detail failed: %v", err)
	}
	if detail2After.LatestAttempt == nil || detail2After.LatestAttempt.Status != task.AttemptStatusSucceeded {
		t.Fatalf("expected task 2 attempt to succeed, got: %+v", detail2After.LatestAttempt)
	}

	// 7. Verify /api/v1/terminal/active after both tasks complete returns active: false
	termResIdle := call("GET", "/api/v1/terminal/active?project_id="+projectID, "")
	if termResIdle.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from terminal/active, got %d", termResIdle.Code)
	}
	var termIdleMap map[string]interface{}
	_ = json.Unmarshal(termResIdle.Body.Bytes(), &termIdleMap)
	if termIdleMap["active"] != false {
		t.Fatalf("expected terminal active=false when runner is idle, got: %v", termIdleMap)
	}
}

func TestProjectTerminalActiveEndpointAndReset(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	prepareTaskReporter(t, s)

	projectID := "proj_term_reset_test"

	// 1. Initial idle check
	res := call("GET", "/api/v1/terminal/active?project_id="+projectID, "")
	if res.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", res.Code, res.Body.String())
	}
	var body map[string]interface{}
	_ = json.Unmarshal(res.Body.Bytes(), &body)
	if body["active"] != false {
		t.Fatalf("expected active=false for idle project, got: %v", body)
	}

	// 2. Global active terminal status
	resAll := call("GET", "/api/v1/terminal/active", "")
	if resAll.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", resAll.Code, resAll.Body.String())
	}
	var bodyAll map[string]interface{}
	_ = json.Unmarshal(resAll.Body.Bytes(), &bodyAll)
	if bodyAll["active"] != false || bodyAll["count"] != float64(0) {
		t.Fatalf("expected active=false and count=0, got: %v", bodyAll)
	}

	// 3. Reset project terminal session via DELETE
	resDel := call("DELETE", "/api/v1/terminal/active?project_id="+projectID, "")
	if resDel.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from DELETE, got %d: %s", resDel.Code, resDel.Body.String())
	}
	var bodyDel map[string]interface{}
	_ = json.Unmarshal(resDel.Body.Bytes(), &bodyDel)
	if bodyDel["status"] != "reset" || bodyDel["project_id"] != projectID {
		t.Fatalf("expected status=reset, got: %v", bodyDel)
	}
}

func TestProjectTerminal_DoesNotBlockOrReportAsActiveRunner(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()

	// Create a dedicated Terminal · cuan task in 'doing' status
	termResp := call("POST", "/api/v1/tasks", `{"request_id":"`+db.GenerateUUID()+`","title":"Terminal · cuan","instructions":"Interactive terminal session"}`)
	if termResp.Code != http.StatusCreated {
		t.Fatalf("create terminal task failed: %d %s", termResp.Code, termResp.Body.String())
	}
	var termTask task.Task
	if err := json.Unmarshal(termResp.Body.Bytes(), &termTask); err != nil {
		t.Fatalf("unmarshal terminal task failed: %v", err)
	}
	projectID := termTask.ProjectID
	doing := task.TaskStatusDoing
	if _, err := s.taskSvc.UpdateTask(ctx, termTask.ID, "runner", task.UpdateTaskRequest{Status: &doing}); err != nil {
		t.Fatalf("update terminal task status failed: %v", err)
	}

	// Open a persistent interactive project terminal session
	workDir := t.TempDir()
	projSess, err := s.terminalManager.GetOrCreateProjectSession(ctx, projectID, workDir, "/bin/sh", 80, 24)
	if err != nil {
		t.Fatalf("GetOrCreateProjectSession failed: %v", err)
	}
	defer func() { _ = s.terminalManager.CloseProjectSession(projectID) }()

	// 1. Project lane must NOT be locked by either the open project terminal or the doing Terminal · cuan task
	if s.isProjectLaneActive(ctx, projectID, task.ExecutionCategoryCode, "") {
		t.Fatalf("expected project code lane to be idle when only interactive terminal is active")
	}

	// 2. /api/v1/terminal/active must report active=false
	activeRes := call("GET", "/api/v1/terminal/active?project_id="+projectID, "")
	if activeRes.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from terminal/active, got %d: %s", activeRes.Code, activeRes.Body.String())
	}
	var activeBody map[string]interface{}
	_ = json.Unmarshal(activeRes.Body.Bytes(), &activeBody)
	if activeBody["active"] != false {
		t.Fatalf("expected terminal/active to report active=false, got %v", activeBody)
	}

	// 3. /api/v1/projects/{id}/runner-state and formatProjectRunnerLiveState must report idle and NOT list Terminal · cuan
	runnerRes := call("GET", "/api/v1/projects/"+projectID+"/runner-state", "")
	if runnerRes.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from runner-state, got %d: %s", runnerRes.Code, runnerRes.Body.String())
	}
	if strings.Contains(runnerRes.Body.String(), "Terminal · cuan") {
		t.Fatalf("runner-state unexpectedly reported Terminal · cuan as active runner: %s", runnerRes.Body.String())
	}
	liveState := s.formatProjectRunnerLiveState(ctx, projectID)
	if !strings.Contains(liveState, "[IDLE / AVAILABLE]") || strings.Contains(liveState, "Terminal · cuan") {
		t.Fatalf("expected liveState to be IDLE without Terminal · cuan, got: %s", liveState)
	}

	// 4. evaluateIdleRunnerQueues must NOT terminate the open interactive project terminal session
	s.evaluateIdleRunnerQueues(ctx)
	if projSess.IsClosed() {
		t.Fatal("evaluateIdleRunnerQueues unexpectedly closed the interactive project terminal session")
	}
	if _, ok := s.terminalManager.GetProjectSession(projectID); !ok {
		t.Fatal("expected persistent project terminal session to remain registered after evaluateIdleRunnerQueues")
	}
}
