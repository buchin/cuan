package server

import (
	"context"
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
	// Blocked task with Owner boundary error must trigger a signal.
	if err := s.taskSvc.Store().CreateTask(ctx, &task.Task{
		ID:           "task_owner_err",
		ProjectID:    "proj_bogus_ops",
		SourceRoomID: "room_origin",
		Title:        "Inventarisasi Disk",
		Status:       task.TaskStatusBlocked,
		CompleteNote: "get_project ditolak: bound task sessions cannot act as Owner",
		CreatedAt:    now,
		UpdatedAt:    now,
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
		CompleteNote: "bound task sessions cannot act as Owner",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}

	s.checkPlatformBugWatchdog(ctx)

	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, existingRoom.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected 2 proposal messages (ops + boundary, excluding recursive), got %d", len(messages))
	}
	for _, msg := range messages {
		if msg.AuthorName != "Cuan Watchdog" {
			t.Fatalf("expected Cuan Watchdog author, got %q", msg.AuthorName)
		}
		if strings.Contains(msg.Content, "task_recursive") {
			t.Fatalf("recursive task inside platform-bug room must never trigger a proposal: %s", msg.Content)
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
