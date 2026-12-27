package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func platformBugTestServer(t *testing.T) (*Server, context.Context) {
	t.Helper()
	watchdogAlertMu.Lock()
	lastPlatformBugCheck = time.Time{}
	watchdogAlertMu.Unlock()

	ctx := context.Background()
	projStore := project.NewMemoryStore()
	taskStore := task.NewMemoryStore()
	repo := db.NewMemoryProjectStudioRepository()
	s := &Server{
		cfg: &config.Config{
			Environment:      "production",
			SourceRepository: "buchin/cuan",
		},
		projectSvc:        project.NewService(projStore, nil, "", t.TempDir()),
		taskSvc:           task.NewService(taskStore, nil),
		projectStudioRepo: repo,
	}
	now := time.Now().UTC()
	if err := projStore.CreateProject(ctx, &project.Project{
		ID:        "proj_cuan_real",
		Name:      "cuan",
		RepoOwner: "buchin",
		RepoName:  "cuan",
		RepoURL:   "https://github.com/buchin/cuan.git",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

func TestPlatformBugWatchdogDetectsReservedProjectAndOwnerBoundary(t *testing.T) {
	s, ctx := platformBugTestServer(t)
	now := time.Now().UTC()

	// Real system ops project (archived) must be ignored.
	if _, err := s.projectSvc.EnsureOps(ctx); err != nil {
		t.Fatal(err)
	}
	// Bogus unarchived blank project named "ops" must trigger a signal.
	if err := s.projectSvc.Store().CreateProject(ctx, &project.Project{
		ID:        "proj_bogus_ops",
		Name:      "ops",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// Blocked task with a prose-only mention (no structured boundary event) must NOT trigger.
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:           "task_prose_only",
		ProjectID:    "proj_bogus_ops",
		SourceRoomID: "room_origin",
		Title:        "Diskusi aturan akses",
		Status:       task.TaskStatusBlocked,
		CompleteNote: "Catatan: bound task sessions cannot act as Owner adalah aturan normal.",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	// Blocked task with a structured platform_boundary_denied activity MUST trigger (even with paraphrased ID note).
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:           "task_owner_err",
		ProjectID:    "proj_bogus_ops",
		SourceRoomID: "room_origin",
		Title:        "Inventarisasi Disk",
		Status:       task.TaskStatusBlocked,
		CompleteNote: "Akses ditolak karena batas hak sesi task.",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           taskActivityID("platform-boundary", "task_owner_err", "att_1", task.BoundaryCodeOwnerDenied+":get_project_server_metrics"),
		TaskID:       "task_owner_err",
		ActivityType: task.ActivityPlatformBoundaryDenied,
		Author:       "mcp-boundary",
		Message:      `{"code":"owner_boundary_denied","tool":"get_project_server_metrics"}`,
		CreatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	// Create an existing platform-bug room with a task inside it to prove recursion guard.
	existingRoom := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_cuan_real",
		Title:     platformBugRoomTitle,
		Topic:     platformBugRoomTopic,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, existingRoom); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:           "task_recursive",
		ProjectID:    "proj_cuan_real",
		SourceRoomID: existingRoom.ID,
		Title:        "Self RCA",
		Status:       task.TaskStatusBlocked,
		CompleteNote: "Paraphrased blocker",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{
		ID:           taskActivityID("platform-boundary", "task_recursive", "att_2", task.BoundaryCodeOwnerDenied+":get_project"),
		TaskID:       "task_recursive",
		ActivityType: task.ActivityPlatformBoundaryDenied,
		Author:       "mcp-boundary",
		Message:      `{"code":"owner_boundary_denied","tool":"get_project"}`,
		CreatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}

	s.checkPlatformBugWatchdog(ctx)

	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, existingRoom.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected 2 proposal messages (ops + structured boundary, excluding prose-only and recursive), got %d", len(messages))
	}
	var sawStructuredTool bool
	for _, msg := range messages {
		if msg.AuthorName != "Cuan Watchdog" {
			t.Fatalf("expected Cuan Watchdog author, got %q", msg.AuthorName)
		}
		if strings.Contains(msg.Content, "task_prose_only") {
			t.Fatalf("prose-only mention without structured event must never trigger a proposal: %s", msg.Content)
		}
		if strings.Contains(msg.Content, "task_recursive") {
			t.Fatalf("recursive task inside platform-bug room must never trigger a proposal: %s", msg.Content)
		}
		if strings.Contains(msg.Content, "owner-boundary-denied:task_owner_err:get_project_server_metrics") {
			sawStructuredTool = true
		}
		plan := parseInboxApprovalPlan(msg.Content)
		if plan == nil {
			t.Fatalf("expected valid cuan-approval plan, got: %s", msg.Content)
		}
		if plan.ProjectID != "proj_cuan_real" {
			t.Fatalf("plan must target Cuan source project, got %q", plan.ProjectID)
		}
		if plan.ExecutionCategory != task.ExecutionCategoryReadOnly {
			t.Fatalf("plan must be readonly RCA, got %q", plan.ExecutionCategory)
		}
		if len(plan.RequiredStages) != 0 {
			t.Fatalf("readonly RCA plan must have empty required_stages, got %v", plan.RequiredStages)
		}
		if plan.AllowPush == nil || *plan.AllowPush || plan.AllowDeploy == nil || *plan.AllowDeploy || plan.ReadOnlyRepository == nil || !*plan.ReadOnlyRepository {
			t.Fatalf("readonly RCA plan must enforce allow_push=false allow_deploy=false read_only_repository=true: %+v", plan)
		}
	}
	if !sawStructuredTool {
		t.Fatal("expected structured owner-boundary proposal citing get_project_server_metrics")
	}

	// Reset in-memory throttle and verify durable dedup blocks duplicates.
	watchdogAlertMu.Lock()
	lastPlatformBugCheck = time.Time{}
	watchdogAlertMu.Unlock()
	s.checkPlatformBugWatchdog(ctx)

	messagesAfter, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, existingRoom.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messagesAfter) != 2 {
		t.Fatalf("expected durable dedup to prevent duplicates, got %d messages", len(messagesAfter))
	}
}

func TestPlatformBugWatchdogSkipsWhenNoCuanSourceProject(t *testing.T) {
	watchdogAlertMu.Lock()
	lastPlatformBugCheck = time.Time{}
	watchdogAlertMu.Unlock()

	ctx := context.Background()
	projStore := project.NewMemoryStore()
	repo := db.NewMemoryProjectStudioRepository()
	s := &Server{
		cfg:               &config.Config{SourceRepository: "buchin/cuan"},
		projectSvc:        project.NewService(projStore, nil, "", t.TempDir()),
		taskSvc:           task.NewService(task.NewMemoryStore(), nil),
		projectStudioRepo: repo,
	}
	_ = projStore.CreateProject(ctx, &project.Project{ID: "proj_bogus_ops", Name: "ops"})

	s.checkPlatformBugWatchdog(ctx)

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 0 {
		t.Fatalf("expected no platform-bug room when Cuan source project is missing, got %d", len(rooms))
	}
}

func TestTaskAgentBoundaryEventEndpointRecordsStructuredActivity(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	created := workspaceTask(t, call)
	ctx := context.Background()
	attempt, err := s.taskSvc.CreateAttempt(ctx, created.ID, "owner", task.CreateAttemptRequest{RunnerID: "local_terminal", AgentName: "agent_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.taskSvc.UpdateAttemptStatus(ctx, attempt.ID, "runner", task.UpdateAttemptRequest{Status: task.AttemptStatusRunning}); err != nil {
		t.Fatal(err)
	}
	_, _, token, cleanup, err := s.issueTaskAgent(ctx, created.ID, attempt.ID, "agent_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	post := func(body string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/task-agent/"+created.ID+"/events/boundary", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, req)
		return w.Code
	}

	if code := post(`{"code":"unknown_code","tool":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid boundary code must return 400, got %d", code)
	}
	if code := post(`{"code":"owner_boundary_denied","tool":"get_project_server_metrics"}`); code != http.StatusNoContent {
		t.Fatalf("valid boundary event must return 204, got %d", code)
	}
	// Duplicate emission for same (task, attempt, code, tool) must be idempotent.
	if code := post(`{"code":"owner_boundary_denied","tool":"get_project_server_metrics"}`); code != http.StatusNoContent {
		t.Fatalf("duplicate boundary event must return 204, got %d", code)
	}

	acts, err := s.taskSvc.Store().ListActivities(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, a := range acts {
		if a.ActivityType != task.ActivityPlatformBoundaryDenied {
			continue
		}
		ev, ok := task.ParsePlatformBoundaryEvent(a.Message)
		if !ok || ev.Code != task.BoundaryCodeOwnerDenied || ev.Tool != "get_project_server_metrics" {
			t.Fatalf("unexpected boundary event payload: %q", a.Message)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 deduplicated boundary activity, got %d", count)
	}
}
