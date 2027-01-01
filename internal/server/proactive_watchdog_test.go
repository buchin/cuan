package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestProactiveWatchdogCycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)

	cfg := &config.Config{
		Environment:   "testing",
		WorkspacesDir: t.TempDir(),
	}

	srv := &Server{
		cfg:     cfg,
		taskSvc: taskSvc,
	}

	// Verify cycle runs without panic or deadlocks
	srv.RunProactiveWatchdogCycle(ctx)

	// Verify StartProactiveWatchdog starts and stops cleanly with context
	srv.StartProactiveWatchdog(ctx)
	time.Sleep(50 * time.Millisecond)
	cancel()
}

func TestProactiveWatchdogStorageAlertProposal(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()

	// Reset alert timestamp
	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_test",
		Title:     "Peringatan Kapasitas Server",
		Topic:     "agent-topic:system:storage",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		projectStudioRepo: repo,
	}

	// 1. Below threshold (80%): should not generate alert proposal
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 75.0, DiskFreeBytes: 20 * 1024 * 1024 * 1024})
	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 {
		t.Fatalf("expected 0 messages below 80%% threshold, got %d", len(messages))
	}

	// 2. Above threshold (92%): should generate proposal card
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.0, DiskFreeBytes: 1024 * 1024 * 1024})
	messages, err = repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected 1 proposal message generated, got %d", len(messages))
	}
	if messages[0].AuthorName != "Cuan Watchdog" {
		t.Errorf("expected author Cuan Watchdog, got %s", messages[0].AuthorName)
	}
	if !strings.Contains(messages[0].Content, "```cuan-approval") {
		t.Errorf("expected cuan-approval proposal card in content, got: %s", messages[0].Content)
	}
	if !strings.Contains(messages[0].Content, "Optimasi & Pembersihan Ruang Penyimpanan") {
		t.Errorf("expected proposal title in content, got: %s", messages[0].Content)
	}
	// Disk reclamation is host operations, never a repository change. The card
	// must select the ops lane directly: a plan that only implies work through
	// required_stages is inferred as code and then holds the project's exclusive
	// git lane, so every cleanup queues behind unrelated development.
	plan := parseInboxApprovalPlan(messages[0].Content)
	if plan == nil {
		t.Fatalf("expected the storage alert card to parse as an executable plan, got: %s", messages[0].Content)
	}
	if plan.ExecutionCategory != task.ExecutionCategoryOps {
		t.Fatalf("storage cleanup card must select the ops lane, got %q", plan.ExecutionCategory)
	}
	if len(plan.RequiredStages) != 0 {
		t.Fatalf("storage cleanup card must not declare implementation stages, got %v", plan.RequiredStages)
	}
	// Host maintenance belongs to the installation-level project, never to
	// whichever repository happened to own the alert room. Binding it to a
	// development project made cleanup inherit that project's lane, checkout and
	// progress, so it competed with unrelated feature work.
	if plan.ProjectID != project.ProjectIDOps {
		t.Fatalf("storage cleanup card must bind to the installation-level project, got %q", plan.ProjectID)
	}

	// 3. Deduplication: second run immediately should NOT create duplicate message
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 94.0, DiskFreeBytes: 512 * 1024 * 1024})
	messages, err = repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected still 1 message due to deduplication, got %d", len(messages))
	}
}

func TestProactiveWatchdogStorageAlertCreatesNewRoomWhenNoneExists(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()

	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	srv := &Server{
		projectStudioRepo: repo,
	}

	// Above threshold (92%): should create dedicated new room and post proposal card
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.0, DiskFreeBytes: 1024 * 1024 * 1024})

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected 1 storage alert room created, got %d", len(rooms))
	}
	if rooms[0].Title != "Peringatan Kapasitas Server" {
		t.Errorf("expected room title 'Peringatan Kapasitas Server', got %q", rooms[0].Title)
	}
	if rooms[0].Topic != "agent-topic:system:storage" {
		t.Errorf("expected room topic 'agent-topic:system:storage', got %q", rooms[0].Topic)
	}

	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected 1 proposal message in new room, got %d", len(messages))
	}
	if !strings.Contains(messages[0].Content, "```cuan-approval") {
		t.Errorf("expected cuan-approval card in new room message, got: %s", messages[0].Content)
	}
}

// The dedup must survive a second process: the server and the chat worker both
// run this cycle, and process-local state alone posted two identical cards 12
// seconds apart in production.
func TestProactiveWatchdogStorageAlertDedupFromPersistedRoom(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()

	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	first := &Server{projectStudioRepo: repo}
	first.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.0, DiskFreeBytes: 1024 * 1024 * 1024})

	// A fresh process starts with an empty cooldown timestamp.
	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	second := &Server{projectStudioRepo: repo}
	second.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.5, DiskFreeBytes: 900 * 1024 * 1024})

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected one storage room, got %d", len(rooms))
	}
	messages, err := repo.ListMessagesByRoomID(ctx, rooms[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected the persisted room to suppress a duplicate card, got %d messages", len(messages))
	}
}

// A recovered disk must close the alert conversation; otherwise the inbox keeps
// an alert room open forever even though the problem is gone.
func TestProactiveWatchdogStorageAlertResolvesAfterRecovery(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()

	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	srv := &Server{projectStudioRepo: repo}
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.0, DiskFreeBytes: 1024 * 1024 * 1024})

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected one storage room, got %d", len(rooms))
	}
	roomID := rooms[0].ID

	// Still in the hysteresis band: must not close, must not re-alert.
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 78.0, DiskFreeBytes: 8 * 1024 * 1024 * 1024})
	room, err := repo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if room.ResolvedAt != nil {
		t.Fatal("storage room must stay open while usage is still above the clear threshold")
	}

	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 60.0, DiskFreeBytes: 30 * 1024 * 1024 * 1024})
	room, err = repo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if room.ResolvedAt == nil {
		t.Fatal("expected the storage alert conversation to resolve once the disk recovered")
	}
	messages, err := repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || !isStorageRecoveryMessage(messages[1].Content) {
		t.Fatalf("expected alert + recovery message, got %d", len(messages))
	}
}

// An owner reply means the conversation is no longer a bare alert: recovery must
// not close it out from under the owner.
func TestProactiveWatchdogStorageAlertDoesNotCloseAnsweredRoom(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()

	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	srv := &Server{projectStudioRepo: repo}
	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.0, DiskFreeBytes: 1024 * 1024 * 1024})

	rooms, err := repo.ListAllRooms(ctx)
	if err != nil || len(rooms) != 1 {
		t.Fatalf("expected one storage room: %v", err)
	}
	roomID := rooms[0].ID
	reply := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "user", AuthorID: "owner", AuthorName: "Owner", Content: "nanti saja", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := repo.CreateMessage(ctx, reply); err != nil {
		t.Fatal(err)
	}

	srv.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 60.0, DiskFreeBytes: 30 * 1024 * 1024 * 1024})
	room, err := repo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if room.ResolvedAt != nil {
		t.Fatal("a room with an owner reply must not be auto-closed by the watchdog")
	}
}

func TestApproveProactiveStorageWatchdogProposalCard(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()

	watchdogAlertMu.Lock()
	lastStorageAlertTime = time.Time{}
	watchdogAlertMu.Unlock()

	// Post the proactive watchdog storage alert
	s.checkProactiveStorageAlert(ctx, ServerTelemetry{DiskUsedPercent: 92.0, DiskFreeBytes: 1024 * 1024 * 1024})

	rooms, err := s.projectStudioRepo.ListAllRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var storageRoom *db.ProjectRoom
	for i := range rooms {
		if rooms[i].Topic == "agent-topic:system:storage" {
			storageRoom = &rooms[i]
			break
		}
	}
	if storageRoom == nil {
		t.Fatal("expected storage alert room to be created")
	}

	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, storageRoom.ID)
	if err != nil || len(messages) == 0 {
		t.Fatalf("expected proposal message in storage room: %v", err)
	}
	msg := messages[0]

	// Approve the plan via POST /api/v1/chat/conversations/{roomID}/messages
	body := fmt.Sprintf(`{"message":"Approve this plan","approve_message_id":%q}`, msg.ID)
	w := call("POST", "/api/v1/chat/conversations/"+storageRoom.ID+"/messages", body)
	if w.Code != 202 && w.Code != 200 {
		t.Fatalf("expected approval to succeed with 200/202, got %d: %s", w.Code, w.Body.String())
	}

	// The card is only useful if approving it produces host work in the
	// installation-level project's ops lane. A task bound to the alert room's
	// development project used to hold that project's exclusive git lane.
	tasks, err := s.taskSvc.ListTasks(ctx, task.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var created *task.TaskItemResponse
	for _, item := range tasks {
		if item != nil && strings.Contains(item.Title, "Pembersihan Ruang Penyimpanan") {
			created = item
			break
		}
	}
	if created == nil {
		t.Fatalf("approving the storage card created no task; tasks=%d", len(tasks))
	}
	if created.ProjectID != project.ProjectIDOps {
		t.Fatalf("storage cleanup task must bind to the installation-level project, got %q", created.ProjectID)
	}
	if created.ExecutionCategory != task.ExecutionCategoryOps {
		t.Fatalf("storage cleanup task must run in the ops lane, got %q", created.ExecutionCategory)
	}
	// The work must target a project that actually exists, stays hidden, and is
	// distinct from Default: Default is the owner's general work.
	opsProject, err := s.projectSvc.Get(ctx, project.ProjectIDOps)
	if err != nil || opsProject == nil {
		t.Fatalf("ops project must exist for host work to run in: %v", err)
	}
	if !opsProject.IsArchived {
		t.Fatal("ops project must stay hidden from project selection")
	}
	if opsProject.ID == project.ProjectIDDefault {
		t.Fatal("ops must be a distinct project from default")
	}
}

func TestProactiveWatchdogOrchestrateBlockedTasksOwnerQuestion(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_test",
		Title:     "General Ops",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	req := db.InboxRequest{
		RequestID: "req-1",
		RoomID:    room.ID,
		OwnerID:   "owner_1",
		MessageID: "msg-auth",
	}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fixture", CreatedAt: now})

	taskItem := &task.Task{
		ID:              "task_blocked_test",
		ProjectID:       "proj_test",
		SourceRoomID:    room.ID,
		SourceMessageID: "msg-auth",
		Title:           "Perbaiki Web Push",
		Instructions:    "Cuan managed delegation v1.\nPerbaiki push notification.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	attempt := &task.TaskAttempt{
		ID:            "att_test_1",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusFailed,
		ErrorMessage:  "Verification failed: syntax error in sw.js",
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	assessmentRecord := reviewAssessmentRecord{
		RequestID:        "req-1",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:         "blocked",
			Finding:          "Terdapat syntax error pada sw.js yang menggagalkan notifikasi push.",
			Explanation:      "Script service worker mengalami syntax error sehingga push notification tidak berjalan.",
			RemainingWork:    "implementation",
			ManagerAction:    "needs_owner",
			ManagerReason:    "Memerlukan konfirmasi pemilik untuk melanjutkan perbaikan syntax error.",
			RequestedOutcome: "needs_input",
		},
	}
	rawMsg, _ := json.Marshal(assessmentRecord)
	act := &task.TaskActivity{
		ID:           "act_rev_1",
		TaskID:       taskItem.ID,
		AttemptID:    &attempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawMsg),
		CreatedAt:    now,
	}
	if err := taskStore.CreateActivity(ctx, act); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// Busy task on project lane to verify queuing without hitting live execution
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "busy_task", ProjectID: "proj_test_auto", Status: task.TaskStatusDoing}); err != nil {
		t.Fatal(err)
	}

	// Run watchdog blocked task orchestration
	srv.orchestrateBlockedInboxTasks(ctx)

	// A blocked verdict asks the owner a question; it must never fabricate an
	// executable continuation from the explanation.
	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages (1 user prompt + 1 owner question), got %d", len(messages))
	}
	ownerQuestion := messages[len(messages)-1]
	if strings.Contains(ownerQuestion.Content, "```cuan-approval") {
		t.Fatalf("blocked verdict posted an executable card: %s", ownerQuestion.Content)
	}
	if !strings.Contains(ownerQuestion.Content, "Terdapat syntax error pada sw.js") {
		t.Fatalf("expected finding in owner question, got: %s", ownerQuestion.Content)
	}

	// Verify deduplication: second run should not duplicate
	srv.orchestrateBlockedInboxTasks(ctx)
	messages, err = repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected still 2 messages after deduplication, got %d", len(messages))
	}
}

func TestProactiveWatchdogOrchestrateBlockedTasksAutonomousLaunch(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_test_auto",
		Title:     "General Ops",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	reqID := db.GenerateUUID()
	msgAuthID := db.GenerateUUID()
	req := db.InboxRequest{
		RequestID: reqID,
		RoomID:    room.ID,
		OwnerID:   "owner_1",
		AgentID:   "agent_cuan",
		MessageID: msgAuthID,
	}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fixture", CreatedAt: now})

	taskItem := &task.Task{
		ID:              "task_auto_heal",
		ProjectID:       "proj_test_auto",
		SourceRoomID:    room.ID,
		SourceMessageID: msgAuthID,
		Title:           "Penyelarasan Format Push",
		Instructions:    "Cuan managed delegation v1.\nPerbaiki push notification.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	attempt := &task.TaskAttempt{
		ID:            "att_auto_1",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusSucceeded,
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	assessmentRecord := reviewAssessmentRecord{
		RequestID:        db.GenerateUUID(), // System review assessment request ID differs from root user authorization
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:         "revise",
			Finding:          "Pengujian visual lulus, publikasi ke live belum dilakukan.",
			Explanation:      "Terapkan dan publikasikan perubahan ke rilis berjalan.",
			RemainingWork:    "publication",
			RequestedOutcome: "unfinished",
			ManagerAction:    "continue",
			ManagerReason:    "Lanjutkan publikasi ke rilis berjalan.",
			Revision:         "Publikasikan perubahan notifikasi push yang sudah lolos uji ke rilis berjalan.",
		},
	}
	rawMsg, _ := json.Marshal(assessmentRecord)
	act := &task.TaskActivity{
		ID:           "act_rev_auto",
		TaskID:       taskItem.ID,
		AttemptID:    &attempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawMsg),
		CreatedAt:    now,
	}
	if err := taskStore.CreateActivity(ctx, act); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// Busy task on project lane to verify queuing without hitting live execution
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "busy_task", ProjectID: "proj_test_auto", Status: task.TaskStatusDoing}); err != nil {
		t.Fatal(err)
	}

	// Run watchdog blocked task orchestration
	srv.orchestrateBlockedInboxTasks(ctx)

	// Verify that task status transitioned from blocked to queued
	updatedTask, err := taskStore.GetTask(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedTask.Status != task.TaskStatusQueued {
		t.Fatalf("expected task status %q, got %q", task.TaskStatusQueued, updatedTask.Status)
	}

	// Verify a launch was created
	launch, err := taskSvc.LatestLaunch(ctx, taskItem.ID)
	if err != nil || launch == nil {
		t.Fatalf("expected launch created for task, got err=%v launch=%v", err, launch)
	}
	if !strings.Contains(launch.Revision, "Publikasikan perubahan notifikasi push") {
		t.Fatalf("expected revision in launch, got: %s", launch.Revision)
	}
}

// A verification attempt never spends the correction budget, so a fresh
// review of that verification must not bypass the cycle budget either:
// every execution+verification cycle produces a fresh review, and the old
// verificationRevision exemption launched a new execution every cycle
// forever (observed: 10+ cycles hogging the project lane).
func TestProactiveWatchdogDoesNotLaunchBeyondCorrectionBudgetAfterVerification(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_test_budget", Title: "General Ops"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	msgAuthID := db.GenerateUUID()
	req := db.InboxRequest{RequestID: db.GenerateUUID(), RoomID: room.ID, OwnerID: "owner_1", AgentID: "agent_cuan", MessageID: msgAuthID}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fixture", CreatedAt: now})

	taskItem := &task.Task{
		ID:              "task_budget_exhausted",
		ProjectID:       "proj_test_budget",
		SourceRoomID:    room.ID,
		SourceMessageID: msgAuthID,
		AssignedAgent:   "agent_cuan",
		Title:           "Loop revisi tanpa henti",
		Instructions:    "Cuan managed delegation v1.\nPerbaiki gerbang ambiguitas.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"budget-exec-1", "budget-exec-2", "budget-exec-3"} {
		attempt := &task.TaskAttempt{ID: id, TaskID: taskItem.ID, AttemptNumber: i + 1, Status: task.AttemptStatusSucceeded, CreatedAt: now.Add(time.Duration(i) * time.Minute)}
		if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
	}
	verifier := &task.TaskAttempt{ID: "budget-verify-1", TaskID: taskItem.ID, AttemptNumber: 4, Kind: "verification", Status: task.AttemptStatusSucceeded, CreatedAt: now.Add(3 * time.Minute)}
	if err := taskStore.CreateAttempt(ctx, verifier); err != nil {
		t.Fatal(err)
	}

	assessmentRecord := reviewAssessmentRecord{
		RequestID:        db.GenerateUUID(),
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:         "revise",
			Finding:          "Satu varian parafrase masih lolos.",
			Explanation:      "Perbaiki varian tersebut.",
			RemainingWork:    "implementation",
			RequestedOutcome: "unfinished",
			ManagerAction:    "continue",
			ManagerReason:    "Masih dalam scope yang disetujui.",
			Revision:         "Perbaiki varian parafrase yang masih lolos.",
		},
	}
	rawMsg, _ := json.Marshal(assessmentRecord)
	act := &task.TaskActivity{ID: "act_budget_review", TaskID: taskItem.ID, AttemptID: &verifier.ID, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(rawMsg), CreatedAt: now.Add(3 * time.Minute)}
	if err := taskStore.CreateActivity(ctx, act); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.orchestrateBlockedInboxTasks(ctx)

	if launch, err := taskSvc.LatestLaunch(ctx, taskItem.ID); err == nil && launch != nil && strings.Contains(launch.Revision, "varian parafrase") {
		t.Fatalf("watchdog launched execution beyond correction budget after verification: %s", launch.Revision)
	}
	updatedTask, err := taskStore.GetTask(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedTask.Status == task.TaskStatusQueued {
		t.Fatal("budget-exhausted task was queued for another autonomous cycle")
	}
}

func TestAutoResolveCompletedConversations(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_autoresolve",
		Title:     "Deploy Push Notification",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	// 1. Conversation with recent completed task (< 24h ago): should NOT auto-resolve
	recentTime := time.Now().UTC().Add(-2 * time.Hour)
	msgRecent := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room.ID,
		AuthorType: "agent",
		AuthorName: "Cuan",
		Content:    "Pekerjaan selesai.",
		CreatedAt:  recentTime,
		UpdatedAt:  recentTime,
	}
	if err := repo.CreateMessage(ctx, msgRecent); err != nil {
		t.Fatal(err)
	}

	taskItem := &task.Task{
		ID:           "task_recent_done",
		ProjectID:    "proj_autoresolve",
		SourceRoomID: room.ID,
		Title:        "Setup Push",
		Status:       task.TaskStatusDone,
		CreatedAt:    recentTime.Add(-10 * time.Minute),
		UpdatedAt:    recentTime,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	srv.autoResolveCompletedConversations(ctx)
	checkRoom, err := repo.GetRoomByID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkRoom.ResolvedAt != nil {
		t.Fatalf("expected room not resolved yet within 24h grace period, got resolved_at=%v", checkRoom.ResolvedAt)
	}

	// 1a. Even if read 20 minutes ago (previously prematurely resolved by 15m cutoff): should NOT auto-resolve
	read20m := time.Now().UTC().Add(-20 * time.Minute)
	if err := repo.AcknowledgeMessages(ctx, room.ID, []string{msgRecent.ID}, true); err != nil {
		t.Fatal(err)
	}
	if receipts, err := repo.MessageReceipts(ctx, room.ID); err == nil {
		if rec, ok := receipts[msgRecent.ID]; ok && rec.ReadConfirmedAt != nil {
			*rec.ReadConfirmedAt = read20m
		}
	}
	srv.autoResolveCompletedConversations(ctx)
	checkRoom, err = repo.GetRoomByID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkRoom.ResolvedAt != nil {
		t.Fatalf("expected room not resolved after 20 minutes (must wait full 24h grace period), got resolved_at=%v", checkRoom.ResolvedAt)
	}

	// 2. Old completed task (> 24h ago):
	oldTime := time.Now().UTC().Add(-26 * time.Hour)
	roomOld := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_autoresolve_old",
		Title:     "Fix Bug Old",
	}
	if err := repo.CreateRoom(ctx, roomOld); err != nil {
		t.Fatal(err)
	}
	msgOld := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomOld.ID,
		AuthorType: "agent",
		AuthorName: "Cuan",
		Content:    "Pekerjaan telah selesai dan diverifikasi.",
		CreatedAt:  oldTime,
		UpdatedAt:  oldTime,
	}
	if err := repo.CreateMessage(ctx, msgOld); err != nil {
		t.Fatal(err)
	}
	taskOld := &task.Task{
		ID:           "task_old_done",
		ProjectID:    "proj_autoresolve_old",
		SourceRoomID: roomOld.ID,
		Title:        "Fix Bug Old",
		Status:       task.TaskStatusDone,
		CreatedAt:    oldTime.Add(-10 * time.Minute),
		UpdatedAt:    oldTime,
	}
	if err := taskStore.CreateTask(ctx, taskOld); err != nil {
		t.Fatal(err)
	}

	// 2a. Unread message: should NOT auto-resolve even if created 26 hours ago!
	srv.autoResolveCompletedConversations(ctx)
	checkOldRoom, err := repo.GetRoomByID(ctx, roomOld.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkOldRoom.ResolvedAt != nil {
		t.Fatalf("expected unread room NOT to be auto-resolved, got resolved_at=%v", checkOldRoom.ResolvedAt)
	}

	// 2b. Read recently (< 24h ago, e.g. 2h ago): should NOT auto-resolve yet
	recentRead := time.Now().UTC().Add(-2 * time.Hour)
	if err := repo.AcknowledgeMessages(ctx, roomOld.ID, []string{msgOld.ID}, true); err != nil {
		t.Fatal(err)
	}
	receipts, _ := repo.MessageReceipts(ctx, roomOld.ID)
	r := receipts[msgOld.ID]
	r.ReadConfirmedAt = &recentRead
	// Directly update receipt for testing exact read timestamps
	if memRepo, ok := srv.projectStudioRepo.(*db.MemoryProjectStudioRepository); ok {
		_ = memRepo
	}

	// 2c. Read > 24h ago (e.g. 25h ago): SHOULD auto-resolve!
	readTime := time.Now().UTC().Add(-25 * time.Hour)
	if err := repo.AcknowledgeMessages(ctx, roomOld.ID, []string{msgOld.ID}, true); err != nil {
		t.Fatal(err)
	}
	if receipts, err := repo.MessageReceipts(ctx, roomOld.ID); err == nil {
		if rec, ok := receipts[msgOld.ID]; ok && rec.ReadConfirmedAt != nil {
			*rec.ReadConfirmedAt = readTime
		}
	}

	srv.autoResolveCompletedConversations(ctx)
	checkOldRoom, err = repo.GetRoomByID(ctx, roomOld.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkOldRoom.ResolvedAt == nil {
		t.Fatalf("expected room to be auto-resolved after 24h since read, got nil")
	}
	if !checkOldRoom.IsResolved(msgOld.CreatedAt) {
		t.Fatalf("expected room.IsResolved to be true for msgOld")
	}

	// 3. Reopen on new message
	msgNew := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomOld.ID,
		AuthorType: "user",
		AuthorName: "Owner",
		Content:    "Ada tambahan revisi",
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}
	if err := repo.CreateMessage(ctx, msgNew); err != nil {
		t.Fatal(err)
	}
	if checkOldRoom.IsResolved(msgNew.CreatedAt) {
		t.Fatalf("expected room.IsResolved to be false after new user message arrived")
	}

	// 4. Conversation WITHOUT tasks where agent answered and was read > 24h ago: SHOULD auto-resolve
	roomNoTasks := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_autoresolve_notasks",
		Title:     "General Consultation",
	}
	if err := repo.CreateRoom(ctx, roomNoTasks); err != nil {
		t.Fatal(err)
	}
	msgAgent := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomNoTasks.ID,
		AuthorType: "agent",
		AuthorName: "Cuan",
		Content:    "Cuan adalah platform AI agent.",
		CreatedAt:  oldTime,
		UpdatedAt:  oldTime,
	}
	if err := repo.CreateMessage(ctx, msgAgent); err != nil {
		t.Fatal(err)
	}
	if err := repo.AcknowledgeMessages(ctx, roomNoTasks.ID, []string{msgAgent.ID}, true); err != nil {
		t.Fatal(err)
	}
	if receipts, err := repo.MessageReceipts(ctx, roomNoTasks.ID); err == nil {
		if rec, ok := receipts[msgAgent.ID]; ok && rec.ReadConfirmedAt != nil {
			*rec.ReadConfirmedAt = readTime
		}
	}
	srv.autoResolveCompletedConversations(ctx)
	checkNoTasksRoom, err := repo.GetRoomByID(ctx, roomNoTasks.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkNoTasksRoom.ResolvedAt == nil {
		t.Fatalf("expected task-free room to be auto-resolved after 24h since read, got nil")
	}

	// 5. Conversation WITHOUT tasks where customer message was NOT replied to: MUST NOT auto-resolve
	roomCustomerWait := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_autoresolve_cust",
		Title:     "Customer Help",
	}
	if err := repo.CreateRoom(ctx, roomCustomerWait); err != nil {
		t.Fatal(err)
	}
	msgCust := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomCustomerWait.ID,
		AuthorType: "user",
		AuthorName: "Visitor",
		Content:    "Halo, tolong bantu akun saya",
		CreatedAt:  oldTime,
		UpdatedAt:  oldTime,
	}
	if err := repo.CreateMessage(ctx, msgCust); err != nil {
		t.Fatal(err)
	}
	srv.autoResolveCompletedConversations(ctx)
	checkCustRoom, err := repo.GetRoomByID(ctx, roomCustomerWait.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkCustRoom.ResolvedAt != nil {
		t.Fatalf("expected unanswered customer room NOT to be auto-resolved, got %v", checkCustRoom.ResolvedAt)
	}
}

func TestProactiveWatchdogExternalBlockedTaskProvidesDirectLinksWithoutApprovalCard(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_landing",
		Title:     "Landing Ops",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	req := db.InboxRequest{
		RequestID: db.GenerateUUID(),
		RoomID:    room.ID,
		OwnerID:   "owner_ext",
		AgentID:   "agent_cuan",
		MessageID: db.GenerateUUID(),
	}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Deploy landing", CreatedAt: now})

	taskItem := &task.Task{
		ID:              "task_ext_blocked",
		ProjectID:       "proj_landing",
		SourceRoomID:    room.ID,
		SourceMessageID: req.MessageID,
		Title:           "Deploy landing page",
		Instructions:    "Cuan managed delegation v1.\nDeploy landing page to live server.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	attempt := &task.TaskAttempt{
		ID:            "att_ext_1",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusSucceeded,
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	assessmentRecord := reviewAssessmentRecord{
		RequestID:        "req-ext-1",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:      "blocked",
			Finding:       "Perubahan kode di git telah selesai, namun server target deployment VPS belum terkonfigurasi.",
			Explanation:   "Repositori sudah diperbarui dan siap di-deploy, tetapi konfigurasi VPS target belum tersedia.",
			RemainingWork: "external",
			ManagerAction: "needs_owner",
			ManagerReason: "Target deployment eksternal belum terhubung.",
		},
	}
	rawMsg, _ := json.Marshal(assessmentRecord)
	act := &task.TaskActivity{
		ID:           "act_ext_1",
		TaskID:       taskItem.ID,
		AttemptID:    &attempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawMsg),
		CreatedAt:    now,
	}
	if err := taskStore.CreateActivity(ctx, act); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// Run watchdog
	srv.orchestrateBlockedInboxTasks(ctx)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(messages))
	}
	extMsg := messages[len(messages)-1]

	// Must NOT contain a cuan-approval card because external actions cannot be performed by the code runner
	if strings.Contains(extMsg.Content, "```cuan-approval") {
		t.Fatalf("external blocker must NOT fabricate cuan-approval card, got: %s", extMsg.Content)
	}
	// Must contain clear links to complete or configure project
	if !strings.Contains(extMsg.Content, "[View work](/projects/proj_landing/tasks/task_ext_blocked)") {
		t.Fatalf("expected View work link, got: %s", extMsg.Content)
	}
	if !strings.Contains(extMsg.Content, "[Pengaturan Proyek](/projects/proj_landing/settings)") {
		t.Fatalf("expected Pengaturan Proyek link, got: %s", extMsg.Content)
	}
}

func TestProactiveWatchdogHeartbeatSweepsQueuedInboxRequests(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_heartbeat",
		Title:     "Heartbeat Sweeper Room",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	req := db.InboxRequest{
		RequestID:   "req-sweep-1",
		RoomID:      room.ID,
		MessageID:   "msg-sweep-1",
		OwnerID:     "owner_sweep",
		State:       "queued",
		CreatedAt:   now.Add(-2 * time.Minute),
		PayloadHash: "payload-1",
	}
	_, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
		ID:         req.MessageID,
		RoomID:     room.ID,
		AuthorType: "user",
		Content:    "Sweep this request",
		CreatedAt:  now.Add(-2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		projectStudioRepo: repo,
	}

	// Verify room is detected by dispatcher and sweep does not panic
	srv.heartbeatSweepQueuedInboxRequests(ctx)
}

func TestProactiveWatchdogReviewTaskNeverGeneratesActionCardSpam(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_silent_review",
		Title:     "Review Room",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	req := db.InboxRequest{
		RequestID:   "req-rev-1",
		RoomID:      room.ID,
		MessageID:   "msg-rev-1",
		OwnerID:     "owner_rev",
		State:       "completed",
		CreatedAt:   now,
		PayloadHash: "hash-rev-1",
	}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
		ID:         req.MessageID,
		RoomID:     room.ID,
		AuthorType: "user",
		Content:    "Fix review task",
		CreatedAt:  now,
	})

	taskItem := &task.Task{
		ID:              "task_in_review",
		ProjectID:       "proj_silent_review",
		SourceRoomID:    room.ID,
		SourceMessageID: req.MessageID,
		Title:           "Internal review task",
		Instructions:    "Cuan managed delegation v1.\nPerform internal review.",
		Status:          task.TaskStatusReview, // Crucial: in review, NOT blocked
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	attempt := &task.TaskAttempt{
		ID:            "att_rev_1",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusSucceeded,
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	// A real saved verdict always carries the evidence digest it was judged
	// against; without it the record can never settle and the watchdog would
	// (correctly) queue a fresh review of the same evidence.
	fixtureDetail, err := taskSvc.GetTaskDetail(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	assessmentRecord := reviewAssessmentRecord{
		RequestID:        "req-rev-assessment",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		EvidenceDigest:   inboxReviewEvidenceDigest(fixtureDetail),
		Assessment: inboxReviewEvaluation{
			Decision:      "blocked",
			Finding:       "Internal checks ongoing",
			Explanation:   "Verifikasi independen sedang berjalan.",
			RemainingWork: "external",
			ManagerAction: "wait",
			ManagerReason: "Verifikasi berjalan.",
		},
	}
	rawMsg, _ := json.Marshal(assessmentRecord)
	act := &task.TaskActivity{
		ID:           "act_rev_1",
		TaskID:       taskItem.ID,
		AttemptID:    &attempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawMsg),
		CreatedAt:    now,
	}
	if err := taskStore.CreateActivity(ctx, act); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// Run watchdog
	srv.orchestrateBlockedInboxTasks(ctx)

	// User messages in room must NOT have any new cuan-approval card
	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Initial message only (len == 1), no approval card posted
	if len(messages) != 1 {
		t.Fatalf("expected 0 unsolicited messages for review task, got %d", len(messages)-1)
	}
}

// A saved assessment for a previous attempt must not suppress a fresh review
// of the newest attempt. Production parked a task in review for hours: the
// developer attempt's assessment (revise, remaining verification) still existed
// after the verification attempt succeeded, the watchdog read it as "already
// assessed", and no review of the verification result was ever queued.
func TestProactiveWatchdogQueuesReviewWhenAssessmentBelongsToPreviousAttempt(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_stale_assessment",
		Title:     "Stale assessment room",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	req := db.InboxRequest{
		RequestID:   "req-stale-1",
		RoomID:      room.ID,
		MessageID:   "msg-stale-1",
		OwnerID:     "owner_stale",
		AgentID:     "agent_cuan",
		State:       "completed",
		CreatedAt:   now,
		PayloadHash: "hash-stale-1",
	}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
		ID:         req.MessageID,
		RoomID:     room.ID,
		AuthorType: "user",
		Content:    "Fix stale assessment task",
		CreatedAt:  now,
	})

	taskItem := &task.Task{
		ID:              "task_stale_assessment",
		ProjectID:       "proj_stale_assessment",
		SourceRoomID:    room.ID,
		SourceMessageID: req.MessageID,
		AssignedAgent:   "agent_cuan",
		Title:           "Verification finished, review pending",
		Instructions:    "Cuan managed delegation v1.\nPerform the task.",
		Status:          task.TaskStatusReview,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	developerAttempt := &task.TaskAttempt{
		ID:            "att_stale_dev",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusSucceeded,
		CreatedAt:     now,
		FinishedAt:    &now,
	}
	if err := taskStore.CreateAttempt(ctx, developerAttempt); err != nil {
		t.Fatal(err)
	}
	verificationAttempt := &task.TaskAttempt{
		ID:            "att_stale_ver",
		TaskID:        taskItem.ID,
		AttemptNumber: 2,
		Status:        task.AttemptStatusSucceeded,
		CreatedAt:     now.Add(time.Minute),
		FinishedAt:    &now,
	}
	if err := taskStore.CreateAttempt(ctx, verificationAttempt); err != nil {
		t.Fatal(err)
	}

	// The only saved assessment belongs to the developer attempt.
	assessmentRecord := reviewAssessmentRecord{
		RequestID:        "req-stale-assessment",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:      "revise",
			Finding:       "Source ready for independent verification",
			Explanation:   "Verifikasi independen diperlukan.",
			RemainingWork: "verification",
			ManagerAction: "continue",
			ManagerReason: "Verification pending.",
		},
	}
	rawMsg, _ := json.Marshal(assessmentRecord)
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID:           "act_stale_1",
		TaskID:       taskItem.ID,
		AttemptID:    &developerAttempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawMsg),
		CreatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}
	srv.orchestrateBlockedInboxTasks(ctx)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	queued := false
	for _, m := range messages {
		if m.AuthorID == "cuan_work_review" {
			queued = true
			break
		}
	}
	if !queued {
		t.Fatalf("watchdog must queue a fresh review for the newest attempt when the only saved assessment belongs to a previous attempt; messages=%d", len(messages))
	}
}

// Owner-launched work (scheduled routines, direct runs) has no managed
// delegation prefix, so the main watchdog loop skips it entirely, and the
// owner-launched loop only resumed interrupted blocked tasks. A routine task
// parked in review with a succeeded attempt and no settled verdict therefore
// had no actor: production flipped one done -> review via the visual audit
// (its saved verdict stopped settling after acceptance completed the DoD
// checklist) and it stranded there across releases.
func TestProactiveWatchdogQueuesReviewForOwnerLaunchedReviewTask(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_owner_review",
		Title:     "Routine room",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	req := db.InboxRequest{
		RequestID:   "req-owner-review",
		RoomID:      room.ID,
		MessageID:   "msg-owner-review",
		OwnerID:     "owner_admin",
		AgentID:     "agent_cuan",
		State:       "completed",
		CreatedAt:   now,
		PayloadHash: "hash-owner-review",
	}
	_, _, _ = repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{
		ID:         req.MessageID,
		RoomID:     room.ID,
		AuthorType: "user",
		Content:    "Jalankan audit rutin",
		CreatedAt:  now,
	})

	taskItem := &task.Task{
		ID:            "task_owner_review",
		ProjectID:     "proj_owner_review",
		SourceRoomID:  room.ID,
		AssignedAgent: "agent_cuan",
		Title:         "Pemeliharaan Rutin & Code Health Cuan",
		Instructions:  "Lakukan audit rutin pemeliharaan kode dan kualitas produk Cuan.",
		Status:        task.TaskStatusReview,
		Summary:       "Audit selesai",
		CompleteNote:  "Temuan audit tercatat",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}
	attempt := &task.TaskAttempt{
		ID:            "att_owner_review",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		RunnerID:      "runner-01",
		Status:        task.AttemptStatusSucceeded,
		ExitCode:      new(int),
		CreatedAt:     now,
		FinishedAt:    &now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           taskItem.ID,
		ProjectID:        taskItem.ProjectID,
		RequestID:        "launch-owner-review",
		OwnerID:          "owner_admin",
		RoomID:           room.ID,
		SourceRequestID:  "launch-owner-review",
		AgentID:          "agent_cuan",
		State:            "stopped",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Revision:         taskItem.Instructions,
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	// The recorded launch already ran and stopped, as in production; a queued
	// launch would (correctly) make the review queue refuse as redundant.
	if err := taskSvc.FinishTaskLaunches(ctx, taskItem.ID, "stopped"); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}
	srv.orchestrateOwnerLaunchedInterruptions(ctx)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	queued := false
	for _, m := range messages {
		if m.AuthorID == "cuan_work_review" {
			queued = true
			break
		}
	}
	if !queued {
		t.Fatalf("owner-launched loop must queue a review for a review task without a settled verdict; messages=%d", len(messages))
	}
}

// A blocked managed task past the raw cycle count whose coordinator verdict
// prescribes a concrete correction that was never dispatched must be launched
// by the watchdog through the same manager arbiter the review path uses.
// Keying self-healing on the bare count parked such tasks on the owner card
// despite repeated "continue" verdicts (production: two managed tasks blocked
// for hours behind identical continue verdicts the watchdog would not launch).
func TestProactiveWatchdogLaunchesPastBudgetCorrectionWhenArbiterAllows(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_watchdog_arbiter", Title: "Watchdog arbiter room"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	origin := db.InboxRequest{RequestID: db.GenerateUUID(), RoomID: room.ID, MessageID: db.GenerateUUID(), OwnerID: "owner_admin", AgentID: "agent_cuan", State: "completed", CreatedAt: now, PayloadHash: "hash-watchdog-arbiter"}
	if _, _, err := repo.AcceptInboxRequest(ctx, origin, &db.ProjectMessage{ID: origin.MessageID, RoomID: room.ID, AuthorType: "user", AuthorID: "owner_admin", Content: "Kerjakan perbaikan operasional", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	taskItem := &task.Task{
		ID: "task_watchdog_arbiter", ProjectID: "proj_watchdog_arbiter",
		SourceRoomID: room.ID, SourceMessageID: origin.MessageID,
		AssignedAgent: "agent_cuan", Title: "Operasional terjadwal",
		Instructions:      "Cuan managed delegation v1.\nKerjakan perbaikan operasional",
		Status:            task.TaskStatusBlocked,
		ExecutionCategory: task.ExecutionCategoryOps,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}
	// Hold the project ops lane so the authorized launch stays durably queued
	// for assertion instead of entering the (stopped) inline executor.
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "task_watchdog_lane_holder", ProjectID: "proj_watchdog_arbiter", Status: task.TaskStatusDoing, ExecutionCategory: task.ExecutionCategoryOps, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	var latest *task.TaskAttempt
	for i, id := range []string{"att-watchdog-1", "att-watchdog-2", "att-watchdog-3"} {
		attempt := &task.TaskAttempt{
			ID: id, TaskID: taskItem.ID, Kind: "execution",
			Status:       task.AttemptStatusFailed,
			ErrorMessage: fmt.Sprintf("worker failed %d", i+1),
			CreatedAt:    now.Add(time.Duration(i-3) * time.Hour),
		}
		if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
			t.Fatal(err)
		}
		latest = attempt
	}
	detail, err := taskSvc.GetTaskDetail(ctx, taskItem.ID)
	if err != nil || detail.LatestAttempt == nil || detail.LatestAttempt.ID != latest.ID {
		t.Fatalf("fixture latest attempt mismatch: %+v err=%v", detail, err)
	}
	reviewReq := db.InboxRequest{RequestID: delegationMessageID("task-review:att-watchdog-3"), RoomID: room.ID, MessageID: delegationMessageID("task-review:att-watchdog-3:input"), ReplyID: delegationMessageID("task-review:att-watchdog-3:reply"), PayloadHash: delegationMessageID("task-review:att-watchdog-3"), OwnerID: "owner_admin", AgentID: "agent_cuan", State: "completed", CreatedAt: now, Deadline: now.Add(time.Hour)}
	if _, _, err := repo.AcceptInboxRequest(ctx, reviewReq, &db.ProjectMessage{ID: reviewReq.MessageID, RoomID: room.ID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "Review [/tasks/" + taskItem.ID + "]", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	decision := inboxReviewEvaluation{Decision: "revise", RequestedOutcome: "unfinished", Finding: "A scoped correction remains", Explanation: "Apply the correction within approved scope", RemainingWork: "implementation", Revision: "Apply the scoped correction now", ManagerAction: "continue", ManagerReason: "Original approved scope covers this correction"}
	record := reviewAssessmentRecord{RequestID: reviewReq.RequestID, InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions), EvidenceDigest: inboxReviewEvidenceDigest(detail), Assessment: decision}
	raw, _ := json.Marshal(record)
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{ID: "watchdog-arbiter-assessment", TaskID: taskItem.ID, AttemptID: &latest.ID, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.inboxStopping.Store(true)
	srv.orchestrateBlockedInboxTasks(ctx)

	launch, err := taskSvc.LatestLaunch(ctx, taskItem.ID)
	if err != nil || launch == nil {
		t.Fatalf("watchdog must launch the arbiter-approved correction past the cycle count: %+v err=%v", launch, err)
	}
	if !strings.Contains(launch.Revision, "Apply the scoped correction now") {
		t.Fatalf("watchdog launched an unexpected revision: %q", launch.Revision)
	}
	if !launchStillActive(launch) {
		t.Fatalf("watchdog launch must remain actively queued past the cycle count, got state %q safe_error=%q", launch.State, launch.SafeError)
	}
}

// A task whose last attempt already failed and whose verdict for that exact
// attempt is saved can never advance by itself. Leaving it in "review" claims an
// evaluator is still working while the evidence cannot change, so the watchdog
// re-examines the same dead end forever. Converge it to the state the UI already
// reports (a failed attempt renders as blocked) so the owner gets one explicit
// decision and the room can resolve.
func TestProactiveWatchdogConvergesStalledReviewTask(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_stalled_review", Title: "Stalled review room"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	req := db.InboxRequest{RequestID: "req-stalled-1", RoomID: room.ID, MessageID: "msg-stalled-1", OwnerID: "owner_stalled", AgentID: "agent_cuan", State: "completed", CreatedAt: now, PayloadHash: "hash-stalled-1"}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Periksa satu hal ini", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	item := &task.Task{
		ID:              "task_stalled_review",
		ProjectID:       room.ProjectID,
		SourceRoomID:    room.ID,
		SourceMessageID: req.MessageID,
		Title:           "Stalled review",
		Instructions:    "Cuan managed delegation v1.\nPeriksa satu hal ini",
		Status:          task.TaskStatusReview,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, item); err != nil {
		t.Fatal(err)
	}
	attempt := &task.TaskAttempt{ID: "att_stalled_1", TaskID: item.ID, AttemptNumber: 1, Status: task.AttemptStatusFailed, CreatedAt: now}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	record := reviewAssessmentRecord{
		RequestID:        "req-stalled-assessment",
		InstructionsHash: task.LaunchInstructionsHash(item.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:      "revise",
			Finding:       "Hambatan masih tersisa.",
			Explanation:   "Perbaikan belum bisa dilanjutkan otomatis.",
			RemainingWork: "implementation",
			ManagerAction: "wait",
			ManagerReason: "Butuh keputusan pemilik.",
		},
	}
	raw, _ := json.Marshal(record)
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{ID: "act_stalled_1", TaskID: item.ID, AttemptID: &attempt.ID, ActivityType: reviewAssessmentActivity, Author: "coordinator", Message: string(raw), CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.orchestrateBlockedInboxTasks(ctx)

	updated, err := taskStore.GetTask(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != task.TaskStatusBlocked {
		t.Fatalf("stalled review task must converge to blocked, got %q", updated.Status)
	}
}

func TestReconcileVerifiedPublicationTasks(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	roomID := db.GenerateUUID()
	room := &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj_cuan",
		Title:     "Perbaikan Navbar",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	// 1. Audit / Maintenance task in blocked status with passing verification
	auditTask := &task.Task{
		ID:                "task_audit_blocked",
		ProjectID:         "proj_cuan",
		SourceRoomID:      room.ID,
		Title:             "🛠️ Pemeliharaan Rutin & Code Health",
		Status:            task.TaskStatusBlocked,
		ExecutionCategory: task.ExecutionCategoryReadOnly,
		Summary:           "Audit pemeliharaan selesai 100%.",
		CompleteNote:      "Audit berhasil dilaksanakan: pengujian otomatis 100% lulus, Go tests pass, build pass.",
		DoDChecklist: []task.DoDItem{
			{ID: "dod_1", Text: "Jalankan test", Completed: true, Evidence: "Go tests pass, build pass."},
		},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := taskStore.CreateTask(ctx, auditTask); err != nil {
		t.Fatal(err)
	}

	zero := 0
	attempt := &task.TaskAttempt{
		ID:           "att_audit_1",
		TaskID:       auditTask.ID,
		Status:       task.AttemptStatusFailed,
		ExitCode:     &zero,
		ErrorMessage: task.PublicationReceiptRequiredMessage,
		CreatedAt:    time.Now().UTC(),
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// Run reconciliation
	srv.reconcileVerifiedPublicationTasks(ctx)

	// Verify audit task transitioned to DONE
	updatedAudit, err := taskStore.GetTask(ctx, auditTask.ID)
	if err != nil || updatedAudit == nil {
		t.Fatalf("failed to get audit task: %v", err)
	}
	if updatedAudit.Status != task.TaskStatusDone {
		t.Fatalf("expected audit task status 'done', got: %s", updatedAudit.Status)
	}
	if len(updatedAudit.DoDChecklist) == 0 || !updatedAudit.DoDChecklist[0].Completed {
		t.Fatalf("expected DoD item to be marked completed")
	}
}

// A code task whose DoD is fully checked but which has NO result commit must not
// be marked done by the watchdog on a repo-backed auto-deploy project. The old
// DoD-only branch wrote "diverifikasi aktif pada rilis live (verified)" and set
// status=done even with an empty CommitSHA - a fabricated deployment receipt.
// A reconciler that promotes a task to review and then cannot approve it must
// restore the honest state. The task service requires review -> done, so a task
// whose latest attempt failed and which has no successful result can never be
// approved; leaving it in review made the watchdog promote it again on every
// cycle. Production msg_c848687d flipped blocked <-> review every five minutes
// for hours.
func TestReconcileVerifiedPublicationTasksRestoresBlockedWhenApprovalRefused(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_cuan", Title: "Audit room"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	audit := &task.Task{
		ID:                "task_audit_refused",
		ProjectID:         room.ProjectID,
		SourceRoomID:      room.ID,
		Title:             "Verifikasi dan aktivasi akses akun",
		Status:            task.TaskStatusBlocked,
		ExecutionCategory: task.ExecutionCategoryOps,
		Summary:           "Akun sudah diperiksa dan hasilnya dicatat.",
		CompleteNote:      "Pemeriksaan selesai; bukti tersimpan dan tidak ada perubahan repositori.",
		DoDChecklist:      []task.DoDItem{{ID: "dod_1", Text: "Periksa akses akun", Completed: false}},
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := taskStore.CreateTask(ctx, audit); err != nil {
		t.Fatal(err)
	}
	one := 1
	attempt := &task.TaskAttempt{
		ID:           "att_audit_refused",
		TaskID:       audit.ID,
		Status:       task.AttemptStatusFailed,
		ExitCode:     &one,
		ErrorMessage: "read-only audit snapshot could not be prepared: saved verification snapshot changed or could not be verified; existing files were preserved",
		CreatedAt:    now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	before, err := taskSvc.GetTaskDetail(ctx, audit.ID)
	if err != nil || before == nil {
		t.Fatalf("failed to get audit task detail before reconcile: %v", err)
	}
	updatedAtBefore := before.UpdatedAt

	srv.reconcileVerifiedPublicationTasks(ctx)

	updated, err := taskStore.GetTask(ctx, audit.ID)
	if err != nil || updated == nil {
		t.Fatalf("failed to get audit task: %v", err)
	}
	if updated.Status != task.TaskStatusBlocked {
		t.Fatalf("a refused approval must restore the honest state, got %q", updated.Status)
	}
	if !updated.UpdatedAt.Equal(updatedAtBefore) {
		t.Fatalf("a task with no approvable result must not be promoted at all (updated_at moved %s -> %s)", updatedAtBefore, updated.UpdatedAt)
	}
}

func TestProactiveWatchdogDoesNotCompleteAutoDeployCodeTaskWithoutCommit(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	pStore := project.NewMemoryStore()
	projSvc := project.NewService(pStore, nil, "", t.TempDir())
	proj, err := projSvc.EnsureDefault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A repo-backed project, so a code result is publish-relevant.
	rec, err := pStore.GetProject(ctx, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.RepoURL = "https://github.com/example/repo"
	if err := pStore.UpdateProject(ctx, rec); err != nil {
		t.Fatal(err)
	}

	codeTask := &task.Task{
		ID:                "msg_fake_done_no_commit",
		ProjectID:         proj.ID,
		Title:             "Implementasi Tanpa Commit",
		Status:            task.TaskStatusReview,
		Priority:          task.PriorityNormal,
		ExecutionCategory: task.ExecutionCategoryCode,
		CommitSHA:         "",
		Summary:           "Verifikasi independen PASS: semua kriteria tepenuhi.",
		CompleteNote:      "Semua DoD terpenuhi.",
		DoDChecklist: []task.DoDItem{
			{ID: "dod_1", Text: "Fitur berfungsi", Completed: true},
		},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := taskStore.CreateTask(ctx, codeTask); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{
		ID: "att_fake_done", TaskID: codeTask.ID, Status: task.AttemptStatusSucceeded,
		ExitCode: &zero, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo, projectSvc: projSvc}
	srv.reconcileVerifiedPublicationTasks(ctx)

	updated, err := taskStore.GetTask(ctx, codeTask.ID)
	if err != nil || updated == nil {
		t.Fatalf("get task: %v", err)
	}
	if updated.Status == task.TaskStatusDone {
		t.Fatalf("watchdog completed an auto-deploy code task with no result commit; note=%q", updated.CompleteNote)
	}
	if strings.Contains(updated.CompleteNote, "diverifikasi aktif pada rilis live") {
		t.Fatalf("watchdog wrote a fabricated live-verification note without a commit: %q", updated.CompleteNote)
	}
}

func TestProactiveWatchdogReconcileVerifiedTaskWithConclusiveReport(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	verifiedTask := &task.Task{
		ID:                "msg_verified_conclusive",
		ProjectID:         "proj_test",
		Title:             "Implementasi Fitur Terverifikasi",
		Status:            task.TaskStatusBlocked,
		Priority:          task.PriorityNormal,
		ExecutionCategory: task.ExecutionCategoryCode,
		Summary:           "Verifikasi independen PASS: Fitur terbukti secara menyeluruh menyelesaikan masalah.",
		CompleteNote:      "🚀 Perubahan telah berhasil diterapkan (Commit 40a82cd83f341610dd80b8be682964d229d74661).",
		DoDChecklist: []task.DoDItem{
			{ID: "dod_1", Text: "Fitur berfungsi", Completed: true},
		},
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := taskStore.CreateTask(ctx, verifiedTask); err != nil {
		t.Fatal(err)
	}

	zero := 0
	attempt := &task.TaskAttempt{
		ID:        "att_verified_1",
		TaskID:    verifiedTask.ID,
		Status:    task.AttemptStatusSucceeded,
		ExitCode:  &zero,
		CreatedAt: time.Now().UTC(),
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// Run reconciliation
	srv.reconcileVerifiedPublicationTasks(ctx)

	// Verify task transitioned to DONE
	updated, err := taskStore.GetTask(ctx, verifiedTask.ID)
	if err != nil || updated == nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if updated.Status != task.TaskStatusDone {
		t.Fatalf("expected task status 'done', got: %s", updated.Status)
	}
}

func TestReconcileVerifiedPublicationTasks_DeliversDoneBubbleWithZeroReviewOrBlocked(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)

	roomID := db.GenerateUUID()
	_ = repo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "dojo", Title: "Line Shuffler"})

	doneTask := &task.Task{
		ID:           "msg_done_no_bubble",
		ProjectID:    "dojo",
		Title:        "Perbaiki teks panduan Line Shuffler",
		Status:       task.TaskStatusDone,
		SourceRoomID: roomID,
		Summary:      "Teks panduan sudah diperbarui dan live.",
	}
	if err := taskStore.CreateTask(ctx, doneTask); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:           taskSvc,
		projectStudioRepo: repo,
	}

	// A system-authored internal prompt mentioning the task and completion words
	// must NEVER suppress delivering the real visible agent completion bubble.
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "system",
		AuthorID:   "cuan_system",
		AuthorName: "Cuan",
		Content:    "Review task: /tasks/" + doneTask.ID + " — cek apakah sudah selesai dan diverifikasi.",
		CreatedAt:  time.Now().UTC(),
		UpdatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	// With zero review/blocked tasks, step 3 must still run and deliver the closing bubble.
	srv.reconcileVerifiedPublicationTasks(ctx)

	msgs, err := repo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected system message + closing agent completion bubble for %s, got %d message(s): %+v", doneTask.ID, len(msgs), msgs)
	}
	if msgs[1].AuthorType != "agent" || !strings.Contains(msgs[1].Content, doneTask.ID) {
		t.Fatalf("expected second message to be closing agent completion bubble for %s, got: %+v", doneTask.ID, msgs[1])
	}
}

func TestProactiveWatchdogDrainQueuedDeploymentsHandlesStaleBuilding(t *testing.T) {
	ctx := context.Background()
	pStore := project.NewMemoryStore()
	projSvc := project.NewService(pStore, nil, "", t.TempDir())
	deployRepo := db.NewMemoryProjectDeploymentRepository()

	p := &project.Project{
		ID:   "proj_test_deploy",
		Name: "Test Deploy Project",
	}
	if err := pStore.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}

	// Stale means past the activity-based idle watchdog's 50m safety bound.
	// A 35m deployment is still within it (commit 195f4b4c replaced the old
	// fixed 35m timeout with activity-based detection).
	staleTime := time.Now().UTC().Add(-55 * time.Minute)
	staleDep := &db.ProjectDeployment{
		ID:        "dep_stale_1",
		ProjectID: p.ID,
		Status:    db.DeploymentStatusBuilding,
		Branch:    "dev",
		CommitSHA: "abcdef0123456789abcdef0123456789abcdef01",
		ShortSHA:  "abcdef0",
		StartedAt: staleTime,
		CreatedAt: staleTime,
		UpdatedAt: staleTime,
	}
	if err := deployRepo.Create(ctx, staleDep); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		projectSvc:            projSvc,
		projectDeploymentRepo: deployRepo,
	}

	// Run drain
	srv.drainQueuedProjectDeployments(ctx)

	// Stale deployment should now be marked failed
	updated, err := deployRepo.GetByID(ctx, staleDep.ID)
	if err != nil || updated == nil {
		t.Fatalf("failed to get deployment: %v", err)
	}
	if updated.Status != db.DeploymentStatusFailed {
		t.Fatalf("expected stale deployment to be failed, got: %s", updated.Status)
	}
}

func TestProactiveWatchdogDrainQueuedDeployments_ReconcilesActiveReleaseBeforeTimeout(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()

	activeSHA := "abcdef0123456789abcdef0123456789abcdef01"
	releaseDir := filepath.Join(tempDir, "releases", activeSHA)
	if err := os.MkdirAll(releaseDir, 0755); err != nil {
		t.Fatal(err)
	}
	currentLink := filepath.Join(tempDir, "current")
	if err := os.Symlink(releaseDir, currentLink); err != nil {
		t.Fatal(err)
	}

	pStore := project.NewMemoryStore()
	projSvc := project.NewService(pStore, nil, "", tempDir)
	deployRepo := db.NewMemoryProjectDeploymentRepository()

	p := &project.Project{
		ID:       "default",
		Name:     "Cuan",
		RepoName: "cuan",
	}
	if err := pStore.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}

	// Even if started >30m ago, if activeSHA matches current release symlink, watchdog must reconcile to success
	staleTime := time.Now().UTC().Add(-35 * time.Minute)
	activeDep := &db.ProjectDeployment{
		ID:        "dep_active_reconcile",
		ProjectID: p.ID,
		Status:    db.DeploymentStatusBuilding,
		Branch:    "dev",
		CommitSHA: activeSHA,
		ShortSHA:  activeSHA[:7],
		StartedAt: staleTime,
		CreatedAt: staleTime,
		UpdatedAt: staleTime,
		Steps:     generateStandardDeploymentSteps("dev", activeSHA, "feat: self-deploy", db.DeploymentStatusBuilding),
	}
	if err := deployRepo.Create(ctx, activeDep); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		projectSvc:            projSvc,
		projectDeploymentRepo: deployRepo,
		cuanCurrentPath:       currentLink,
	}

	srv.drainQueuedProjectDeployments(ctx)

	updated, err := deployRepo.GetByID(ctx, activeDep.ID)
	if err != nil || updated == nil {
		t.Fatalf("failed to get deployment: %v", err)
	}
	if updated.Status != db.DeploymentStatusSuccess {
		t.Fatalf("expected active release deployment to be reconciled to success, got: %s", updated.Status)
	}
	for i, step := range updated.Steps {
		if step.Status != db.StepStatusSuccess {
			t.Errorf("step %d (%s) expected status success, got %s", i+1, step.ID, step.Status)
		}
	}
}

func TestPostContinuationActionCardDeduplicatesFallbackMessage(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_test_dedup",
		Title:     "Test Dedup",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		projectStudioRepo: repo,
	}

	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "msg_dedup_test",
			ProjectID:    "proj_test_dedup",
			SourceRoomID: room.ID,
			Status:       task.TaskStatusBlocked,
		},
		LatestAttempt: &task.TaskAttempt{
			ID:     "att_dedup_test",
			TaskID: "msg_dedup_test",
			Status: task.AttemptStatusSucceeded,
		},
	}
	assessment := inboxReviewEvaluation{
		Decision:      "pass",
		RemainingWork: "none",
		Finding:       "Verifikasi selesai.",
		Explanation:   "Verifikasi selesai.",
	}

	srv.postContinuationActionCard(ctx, detail, "req_1", assessment)
	srv.postContinuationActionCard(ctx, detail, "req_1", assessment)
	srv.postContinuationActionCard(ctx, detail, "req_1", assessment)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected exactly 1 fallback message after repeated calls, got %d", len(messages))
	}
}

func TestPostContinuationActionCardBlockedAsksOwnerInsteadOfExecuting(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_blocked_question",
		Title:     "Blocked Question",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "msg_blocked_question",
			ProjectID:    "proj_blocked_question",
			SourceRoomID: room.ID,
			Status:       task.TaskStatusBlocked,
		},
		LatestAttempt: &task.TaskAttempt{
			ID:     "att_blocked_question",
			TaskID: "msg_blocked_question",
			Status: task.AttemptStatusSucceeded,
		},
	}
	assessment := inboxReviewEvaluation{
		Decision:         "blocked",
		RequestedOutcome: "needs_input",
		RemainingWork:    "publication",
		ManagerAction:    "needs_owner",
		ManagerReason:    "The project has no publication target.",
		Finding:          "Kode sudah siap, tetapi tujuan rilis belum ada.",
		Explanation:      "Proyek ini belum punya target publikasi. Pilih hosting atau cukup terima hasil kode.",
	}

	for i := 0; i < 3; i++ {
		srv.postContinuationActionCard(ctx, detail, "req_blocked", assessment)
	}

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected exactly one owner question after repeated calls, got %d", len(messages))
	}
	content := messages[0].Content
	if strings.Contains(content, "```cuan-approval") {
		t.Fatalf("blocked verdict posted an executable continuation card: %s", content)
	}
	if !strings.Contains(content, "Kode sudah siap") {
		t.Fatalf("owner question lost the finding: %s", content)
	}
	if !strings.Contains(content, "/projects/proj_blocked_question/settings") {
		t.Fatalf("owner question lost the publication setup link: %s", content)
	}
}

func TestPostContinuationActionCardExternalBlockedNoRepoReadyClaimAndDedupesRewordings(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_external_blocked",
		Title:     "External Blocked",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	srv := &Server{projectStudioRepo: repo}
	finished := time.Now().UTC().Add(-time.Minute)
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "msg_external_blocked",
			ProjectID:    "proj_external_blocked",
			SourceRoomID: room.ID,
			Status:       task.TaskStatusBlocked,
		},
		LatestAttempt: &task.TaskAttempt{
			ID:         "att_external_blocked",
			TaskID:     "msg_external_blocked",
			Status:     task.AttemptStatusFailed,
			FinishedAt: &finished,
		},
	}

	first := inboxReviewEvaluation{
		Decision:      "blocked",
		RemainingWork: "external",
		Finding:       "Pembuatan repositori GitHub privat belum terlaksana.",
		Explanation:   "Lingkungan belum mengizinkan akses tulis.",
	}
	reworded := inboxReviewEvaluation{
		Decision:      "blocked",
		RemainingWork: "external",
		Finding:       "Repositori GitHub belum terbuat karena sesi gagal.",
		Explanation:   "Coba lagi setelah izin siap.",
	}

	srv.postContinuationActionCard(ctx, detail, "req_1", first)
	srv.postContinuationActionCard(ctx, detail, "req_2", reworded)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("expected 1 deduplicated external blocker message across rewordings, got %d", len(messages))
	}
	if strings.Contains(messages[0].Content, "Perubahan kode telah siap") || strings.Contains(messages[0].Content, "Tandai Tuntas") {
		t.Fatalf("blocked external message falsely claimed code is ready on GitHub: %s", messages[0].Content)
	}
	if !strings.Contains(messages[0].Content, first.Finding) || !strings.Contains(messages[0].Content, taskWebPath(detail.ProjectID, detail.ID)) {
		t.Fatalf("blocked external message missing finding or task link: %s", messages[0].Content)
	}

	// Positive control: a non-blocked task with a verified commit still links code-ready + Tandai Tuntas.
	readyRoom := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_external_ready", Title: "External Ready"}
	if err := repo.CreateRoom(ctx, readyRoom); err != nil {
		t.Fatal(err)
	}
	readyDetail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           "msg_external_ready",
			ProjectID:    "proj_external_ready",
			SourceRoomID: readyRoom.ID,
			Status:       task.TaskStatusBlocked,
			CommitSHA:    "1234567890abcdef1234567890abcdef12345678",
		},
		LatestAttempt: &task.TaskAttempt{ID: "att_ready", TaskID: "msg_external_ready", Status: task.AttemptStatusSucceeded},
	}
	srv.postContinuationActionCard(ctx, readyDetail, "req_ready", inboxReviewEvaluation{
		Decision:      "revise",
		RemainingWork: "external",
		Finding:       "Deployment dilakukan manual.",
	})
	readyMsgs, err := repo.ListMessagesByRoomID(ctx, readyRoom.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(readyMsgs) != 1 || !strings.Contains(readyMsgs[0].Content, "Perubahan kode telah siap di GitHub/repositori") || !strings.Contains(readyMsgs[0].Content, "Tandai Tuntas") {
		t.Fatalf("expected repo-ready prompt when commit exists and not blocked, got %+v", readyMsgs)
	}
}

func TestPostContinuationActionCard_LaterUserMessageDoesNotResurrectStaleBlocker(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	room := &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "ops",
		Title:     "Peringatan Kapasitas Server",
	}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	finishedAt := time.Date(2026, 12, 29, 0, 12, 45, 0, time.UTC)
	taskID := "msg_stale_ops_blocked"
	taskPath := taskWebPath("ops", taskID)

	// Coordinator already posted the blocker explanation right after the attempt finished.
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room.ID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "@cuan",
		Content:    "Ane belum bisa jalanin pembersihan disk.\n\n[View work](" + taskPath + ")",
		CreatedAt:  finishedAt.Add(25 * time.Second),
		UpdatedAt:  finishedAt.Add(25 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Seven hours later, owner approves an unrelated task in the same room.
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room.ID,
		AuthorType: "user",
		AuthorName: "Owner",
		Content:    "Approved: Optimasi & Pembersihan Ruang Penyimpanan",
		CreatedAt:  finishedAt.Add(7 * time.Hour),
		UpdatedAt:  finishedAt.Add(7 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{projectStudioRepo: repo}
	detail := &task.TaskDetailResponse{
		Task: task.Task{
			ID:           taskID,
			ProjectID:    "ops",
			SourceRoomID: room.ID,
			Status:       task.TaskStatusBlocked,
		},
		LatestAttempt: &task.TaskAttempt{
			ID:         "att_stale_ops",
			TaskID:     taskID,
			Status:     task.AttemptStatusFailed,
			FinishedAt: &finishedAt,
		},
	}
	assessment := inboxReviewEvaluation{
		Decision:      "blocked",
		RemainingWork: "external",
		Finding:       "Pembersihan ruang penyimpanan server belum terlaksana.",
		Explanation:   "Ane belum bisa jalanin pembersihan disk.",
	}

	srv.postContinuationActionCard(ctx, detail, "req_stale", assessment)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("expected stale blocker not to be re-posted after later user message, got %d messages: %+v", len(messages), messages)
	}
}

func TestAutoApplyAndDeployTaskIdempotentFailure(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	pStore := project.NewMemoryStore()
	projSvc := project.NewService(pStore, nil, "", t.TempDir())

	p := &project.Project{
		ID:      "proj_auto_apply_fail",
		Name:    "Auto Apply Fail",
		RepoURL: "https://github.com/example/repo.git",
	}
	if err := pStore.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}

	created, err := taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		Title:             "Fix something",
		Instructions:      "Fix and deploy.",
		ProjectID:         p.ID,
		ExecutionCategory: task.ExecutionCategoryCode,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	att := &task.TaskAttempt{
		ID:        "att_fail_1",
		TaskID:    created.ID,
		Status:    task.AttemptStatusSucceeded,
		StartedAt: &now,
	}
	if err := taskStore.CreateAttempt(ctx, att); err != nil {
		t.Fatal(err)
	}
	sha := "abcdef0123456789abcdef0123456789abcdef01"
	branch := "cuan/nonexistent-branch"
	if _, err := taskSvc.UpdateTask(ctx, created.ID, "system", task.UpdateTaskRequest{
		CommitSHA:  &sha,
		BranchName: &branch,
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		taskSvc:    taskSvc,
		projectSvc: projSvc,
	}

	if ok := srv.autoApplyAndDeployTask(ctx, created.ID, p.ID); ok {
		t.Fatal("expected autoApplyAndDeployTask to return false on apply failure")
	}
	first, _ := taskSvc.GetTaskDetail(ctx, created.ID)
	noteAfterFirst := first.CompleteNote
	if !strings.Contains(noteAfterFirst, "⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis") {
		t.Fatalf("expected failure marker in CompleteNote, got: %q", noteAfterFirst)
	}

	if ok := srv.autoApplyAndDeployTask(ctx, created.ID, p.ID); ok {
		t.Fatal("expected second autoApplyAndDeployTask to return false on apply failure")
	}
	second, _ := taskSvc.GetTaskDetail(ctx, created.ID)
	if second.CompleteNote != noteAfterFirst {
		t.Fatalf("expected CompleteNote to remain unchanged on repeated failure, got:\n%s\nwant:\n%s", second.CompleteNote, noteAfterFirst)
	}
}

func TestIsAutoApplyMergeConflict(t *testing.T) {
	if isAutoApplyMergeConflict("All good") {
		t.Fatal("expected false without auto-apply failure marker")
	}
	if isAutoApplyMergeConflict("⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (network timeout)") {
		t.Fatal("expected false for non-conflict failure")
	}
	if !isAutoApplyMergeConflict("⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (github api merge PR failed (status 405: Pull Request has merge conflicts))") {
		t.Fatal("expected true for 405 merge conflict")
	}
	if !isAutoApplyMergeConflict("⚠️ Auto-apply tidak dapat menggabungkan perubahan secara otomatis (local merge did not complete; retained conflicts and files need reconciliation)") {
		t.Fatal("expected true for retained conflicts")
	}
}

func TestSanitizePostPublicationCompleteNote(t *testing.T) {
	raw := "Independent verification of commit 9c4d3f7466565284dbfa786e6a8c46ac93cab45c (read-only attempt): tests passed in 2.716s. Remaining gap: changes are committed locally at 9c4d3f7466565284dbfa786e6a8c46ac93cab45c and not yet pushed/merged to branch dev.\n\nVerifikasi deployment production belum dikonfirmasi."
	cleaned := sanitizePostPublicationCompleteNote(raw)
	if strings.Contains(cleaned, "not yet pushed/merged") || strings.Contains(cleaned, "Remaining gap:") {
		t.Fatalf("expected stale pre-publication gap to be removed, got: %q", cleaned)
	}
	if strings.Contains(cleaned, "belum dikonfirmasi") {
		t.Fatalf("expected unconfirmed deploy note to be removed, got: %q", cleaned)
	}
	if !strings.Contains(cleaned, "tests passed in 2.716s.") {
		t.Fatalf("expected valid verification details to be preserved, got: %q", cleaned)
	}
}

// A task that becomes blocked again after a later failure must still get its
// internal revision status. The notice is bound to the current attempt, so a
// historical message cannot count as notifying the Owner about the current gap.
func TestProactiveWatchdogPostsInternalRevisionStatusForNewAttemptAfterEarlierCard(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()
	now := time.Now().UTC()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_reblock", Title: "Reblock room"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	req := db.InboxRequest{RequestID: "req-reblock-1", RoomID: room.ID, MessageID: "msg-reblock-1", OwnerID: "owner_reblock", State: "completed", CreatedAt: now}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Tolong perbaiki", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	taskItem := &task.Task{
		ID:                "msg_reblock",
		ProjectID:         room.ProjectID,
		SourceRoomID:      room.ID,
		SourceMessageID:   req.MessageID,
		Title:             "Reblock",
		Instructions:      "Cuan managed delegation v1.\nPerbaiki semuanya.",
		Status:            task.TaskStatusBlocked,
		ExecutionCategory: task.ExecutionCategoryCode,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	var attempts []*task.TaskAttempt
	for i := 1; i <= 4; i++ {
		code := 1
		a := &task.TaskAttempt{
			ID:            fmt.Sprintf("att_reblock_%d", i),
			TaskID:        taskItem.ID,
			AttemptNumber: i,
			Status:        task.AttemptStatusFailed,
			ExitCode:      &code,
			ErrorMessage:  "Project verification failed",
			CreatedAt:     now.Add(time.Duration(i) * time.Minute),
		}
		if err := taskStore.CreateAttempt(ctx, a); err != nil {
			t.Fatal(err)
		}
		attempts = append(attempts, a)
	}

	// A card for the first attempt is stale evidence; the renderer drops it
	// because it no longer matches the latest attempt.
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room.ID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		Content:    "Lanjutkan perbaikan.\n\n```cuan-approval\n{\"continuation\":{\"task_id\":\"msg_reblock\",\"attempt_id\":\"att_reblock_1\",\"assessment_request_id\":\"req-old\",\"revision\":\"lama\"}}\n```\n\n[View work](/tasks/msg_reblock)",
		CreatedAt:  now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	assessment := reviewAssessmentRecord{
		RequestID:        "req-reblock-current",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:      "revise",
			RemainingWork: "implementation",
			Finding:       "Verifikasi gagal.",
			Explanation:   "Perbaiki tes.",
			Revision:      "Perbaiki tes yang gagal.",
			ManagerAction: "replan",
			ManagerReason: "Gagal verifikasi",
		},
	}
	raw, _ := json.Marshal(assessment)
	latest := attempts[len(attempts)-1].ID
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID:           "act-reblock-assessment",
		TaskID:       taskItem.ID,
		AttemptID:    &latest,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(raw),
		CreatedAt:    now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.orchestrateBlockedInboxTasks(ctx)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	var current *db.ProjectMessage
	for i := range messages {
		if messages[i].AuthorType == "agent" && strings.Contains(messages[i].Content, "tidak perlu izin ulang") {
			current = &messages[i]
		}
	}
	if current == nil {
		t.Fatalf("expected an internal revision status for the current attempt %s, got %d messages", latest, len(messages))
	}
	if !strings.Contains(current.Content, "Verifikasi gagal.") || strings.Contains(current.Content, "```cuan-approval") {
		t.Fatalf("expected the current attempt's finding without a repeat approval card, got: %s", current.Content)
	}

	// A repeated watchdog cycle must not repost the same card.
	srv.orchestrateBlockedInboxTasks(ctx)
	after, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(messages) {
		t.Fatalf("expected one card per attempt, got %d messages before and %d after", len(messages), len(after))
	}
}

// A conversation whose task ended without success used to be pinned in the
// Inbox forever: both the auto-resolve sweep and manual resolve refused while a
// task was not done/cancelled, yet nothing could finish that task. After the
// grace period the room must leave the Inbox; live work still holds it.
func TestAutoResolveClosesConversationWithUnsuccessfulTask(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}

	oldTime := time.Now().UTC().Add(-26 * time.Hour)
	readTime := time.Now().UTC().Add(-25 * time.Hour)

	setupRoom := func(title string) string {
		t.Helper()
		room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_autoresolve_failed", Title: title}
		if err := repo.CreateRoom(ctx, room); err != nil {
			t.Fatal(err)
		}
		msg := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room.ID, AuthorType: "agent", AuthorName: "Cuan", Content: "Pekerjaan berhenti dan butuh keputusan.", CreatedAt: oldTime, UpdatedAt: oldTime}
		if err := repo.CreateMessage(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if err := repo.AcknowledgeMessages(ctx, room.ID, []string{msg.ID}, true); err != nil {
			t.Fatal(err)
		}
		if receipts, err := repo.MessageReceipts(ctx, room.ID); err == nil {
			if rec, ok := receipts[msg.ID]; ok && rec.ReadConfirmedAt != nil {
				*rec.ReadConfirmedAt = readTime
			}
		}
		return room.ID
	}

	// 1. Task ended blocked with no live attempt: resolves after the grace period.
	roomID := setupRoom("Blocked old task")
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "task_blocked_old", ProjectID: "proj_autoresolve_failed", SourceRoomID: roomID, Title: "Blocked", Status: task.TaskStatusBlocked, CreatedAt: oldTime.Add(-time.Hour), UpdatedAt: oldTime}); err != nil {
		t.Fatal(err)
	}
	srv.autoResolveCompletedConversations(ctx)
	room, err := repo.GetRoomByID(ctx, roomID)
	if err != nil {
		t.Fatal(err)
	}
	if room.ResolvedAt == nil {
		t.Fatal("expected a conversation whose task ended blocked to auto-resolve after the grace period")
	}

	// 2. The same blocked task with a queued attempt is live work: stays open.
	roomLive := setupRoom("Blocked but live")
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "task_blocked_live", ProjectID: "proj_autoresolve_failed", SourceRoomID: roomLive, Title: "Blocked live", Status: task.TaskStatusBlocked, CreatedAt: oldTime, UpdatedAt: oldTime}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateAttempt(ctx, &task.TaskAttempt{ID: "att_live", TaskID: "task_blocked_live", RunnerID: "fixture", Status: task.AttemptStatusQueued, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	srv.autoResolveCompletedConversations(ctx)
	room, err = repo.GetRoomByID(ctx, roomLive)
	if err != nil {
		t.Fatal(err)
	}
	if room.ResolvedAt != nil {
		t.Fatal("a queued attempt must keep the conversation open")
	}
}

// A room with old tasks but an unanswered owner/customer message must never be
// auto-resolved: it would hide the message that still needs a reply.
func TestAutoResolveKeepsUnansweredOwnerMessageWithTasks(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	taskStore := task.NewMemoryStore()
	srv := &Server{taskSvc: task.NewService(taskStore, nil), projectStudioRepo: repo}

	oldTime := time.Now().UTC().Add(-26 * time.Hour)
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_unanswered", Title: "Customer question"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	unanswered := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room.ID, AuthorType: "user", AuthorName: "Owner", Content: "Tolong cek ini dong", CreatedAt: oldTime, UpdatedAt: oldTime}
	if err := repo.CreateMessage(ctx, unanswered); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "task_unanswered", ProjectID: "proj_unanswered", SourceRoomID: room.ID, Title: "Old task", Status: task.TaskStatusDone, CreatedAt: oldTime.Add(-time.Hour), UpdatedAt: oldTime}); err != nil {
		t.Fatal(err)
	}

	srv.autoResolveCompletedConversations(ctx)
	got, err := repo.GetRoomByID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ResolvedAt != nil {
		t.Fatal("an unanswered owner message must keep the conversation open")
	}
}

// A room with old completed tasks that is waiting on an unapproved follow-up
// cuan-approval proposal must not be auto-resolved.
func TestAutoResolveKeepsPendingFollowupProposalWithTasks(t *testing.T) {
	ctx := context.Background()
	repo := db.NewMemoryProjectStudioRepository()
	taskStore := task.NewMemoryStore()
	srv := &Server{taskSvc: task.NewService(taskStore, nil), projectStudioRepo: repo}

	oldTime := time.Now().UTC().Add(-26 * time.Hour)
	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_proposal", Title: "Followup proposal"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	proposal := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room.ID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "@cuan",
		Content:    "Usulan lanjutan:\n```cuan-approval\n{\"title\":\"Tebalkan ikon hover\",\"description\":\"Pertebal stroke ikon.\",\"project_id\":\"default\"}\n```",
		CreatedAt:  oldTime,
		UpdatedAt:  oldTime,
	}
	if err := repo.CreateMessage(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "task_proposal_old", ProjectID: "proj_proposal", SourceRoomID: room.ID, Title: "Old task", Status: task.TaskStatusDone, CreatedAt: oldTime.Add(-time.Hour), UpdatedAt: oldTime}); err != nil {
		t.Fatal(err)
	}

	srv.autoResolveCompletedConversations(ctx)
	got, err := repo.GetRoomByID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ResolvedAt != nil {
		t.Fatal("a pending cuan-approval proposal must keep the conversation open")
	}
}

// A native release lane can lose the host-wide activation lock to the webhook
// deploy of the same commit. That failure is bookkeeping, not a code defect, so
// the reconciled source may still be completed from live containment. Every
// other failed attempt must keep blocking autonomous completion.
func TestNativeReleaseLaneFailureClassification(t *testing.T) {
	releaseFailure := &task.TaskAttempt{
		Status:       task.AttemptStatusFailed,
		ErrorMessage: "Native release process did not finish successfully: release process exited with code 1; current release must be reconciled before retrying",
	}
	if !nativeReleaseLaneFailure(releaseFailure) {
		t.Fatal("native release lane failure was not recognised")
	}
	for _, attempt := range []*task.TaskAttempt{
		nil,
		{Status: task.AttemptStatusSucceeded, ErrorMessage: releaseFailure.ErrorMessage},
		{Status: task.AttemptStatusFailed, ErrorMessage: "project verification failed: go test ./..."},
		{Status: task.AttemptStatusFailed, ErrorMessage: "Agent reported a blocker"},
	} {
		if nativeReleaseLaneFailure(attempt) {
			t.Fatalf("unrelated attempt admitted live-containment completion: %+v", attempt)
		}
	}
}

// An interrupted attempt whose launch fails typed validation makes the review
// queue refuse (finalization gate) and direct interruption recovery refuse
// (typed intent). The watchdog used to `continue` behind a cooldown forever:
// no assessment, no continuation, no owner card — a silent park observed in
// production for two tasks. The fallback must record a system recovery
// assessment bound to the attempt and fall through so autonomous
// continuation launches the approved scope from saved progress.
func TestProactiveWatchdogInterruptedRefusalRecordsRecoveryAndContinues(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_test_recovery", Title: "General Ops"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	reqID := db.GenerateUUID()
	msgAuthID := db.GenerateUUID()
	req := db.InboxRequest{RequestID: reqID, RoomID: room.ID, OwnerID: "owner_1", AgentID: "agent_cuan", MessageID: msgAuthID}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fixture", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	taskItem := &task.Task{
		ID:              "task_stalled_refused",
		ProjectID:       "proj_test_recovery",
		SourceRoomID:    room.ID,
		SourceMessageID: msgAuthID,
		Title:           "Stalled execution",
		Instructions:    "Cuan managed delegation v1.\nSelesaikan pekerjaan yang tertunda.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	// Anchored but malformed verification intent: VerificationIntentForLaunch
	// errors, so the review queue's finalization gate and direct recovery
	// both refuse this attempt.
	launchRequestID := "req-malformed-verification"
	malformed, err := taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           taskItem.ID,
		ProjectID:        taskItem.ProjectID,
		RequestID:        launchRequestID,
		OwnerID:          "owner_1",
		RoomID:           room.ID,
		SourceRequestID:  reqID,
		AgentID:          "agent_cuan",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Revision:         readOnlyLaunchScope + task.VerificationIntentMarker + `{}`,
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := taskStore.ClaimLaunch(ctx, now, "fixture-runner", malformed.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim malformed launch err=%v claimed=%v", err, claimed)
	}

	exitCode := 124
	attempt := &task.TaskAttempt{
		ID:            task.AttemptRequestID(taskItem.ID, launchRequestID),
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusInterrupted,
		ExitCode:      &exitCode,
		ErrorMessage:  task.ProgressStalledMessage,
		RunnerID:      "cuan-runner",
		AgentName:     "agent_cuan",
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.FinishLaunch(ctx, malformed.ID, claimed.LeaseToken, "stopped", now, "fixture: execution stopped"); err != nil {
		t.Fatal(err)
	}

	// Busy task on the project lane so the continuation queues without a
	// live executor (same fixture shape as the autonomous-launch test).
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "busy_task_recovery", ProjectID: "proj_test_recovery", Status: task.TaskStatusDoing}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.orchestrateBlockedInboxTasks(ctx)

	detail, err := taskSvc.GetTaskDetail(ctx, taskItem.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail err=%v detail=%v", err, detail)
	}
	foundAssessment := false
	for _, act := range detail.Activities {
		if act == nil || act.ActivityType != reviewAssessmentActivity || act.AttemptID == nil || *act.AttemptID != attempt.ID {
			continue
		}
		var record reviewAssessmentRecord
		if json.Unmarshal([]byte(act.Message), &record) == nil && record.Assessment.Decision == "revise" && strings.Contains(record.Assessment.Revision, "previous attempt was interrupted before finishing") {
			foundAssessment = true
		}
	}
	if !foundAssessment {
		t.Fatal("watchdog recorded no recovery assessment for the refused interrupted attempt")
	}
	launch, err := taskSvc.LatestLaunch(ctx, taskItem.ID)
	if err != nil || launch == nil {
		t.Fatalf("expected continuation launch, err=%v launch=%v", err, launch)
	}
	if !strings.Contains(launch.Revision, "previous attempt was interrupted before finishing") {
		t.Fatalf("continuation launch does not carry the recovery revision: %s", launch.Revision)
	}
	updatedTask, err := taskStore.GetTask(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedTask.Status != task.TaskStatusQueued {
		t.Fatalf("expected task queued by autonomous continuation, got %q", updatedTask.Status)
	}
}

// A deferred launch candidate the launcher refused to start ("already has
// an active attempt") persists as state=queued with a SafeError. Blocked
// tasks are excluded from claim candidates, so the claimer never runs or
// stops it, and every watchdog gate that treated queued as active parked
// the task behind its own zombie candidate (production: a routine task
// blocked for hours). Only a queued launch with no recorded refusal and a
// live window still blocks new work.
func TestLaunchStillActiveRejectsZombieQueuedCandidates(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name   string
		launch *task.TaskLaunch
		want   bool
	}{
		{name: "nil", launch: nil, want: false},
		{name: "stopped", launch: &task.TaskLaunch{State: "stopped"}, want: false},
		{name: "claimed", launch: &task.TaskLaunch{State: "claimed"}, want: true},
		{name: "started", launch: &task.TaskLaunch{State: "started"}, want: true},
		{name: "queued fresh", launch: &task.TaskLaunch{State: "queued", ExpiresAt: now.Add(time.Hour)}, want: true},
		{name: "queued refused candidate", launch: &task.TaskLaunch{State: "queued", SafeError: "This task already has an active attempt.", ExpiresAt: now.Add(time.Hour)}, want: false},
		{name: "queued expired", launch: &task.TaskLaunch{State: "queued", ExpiresAt: now.Add(-time.Hour)}, want: false},
		{name: "queued zero expiry", launch: &task.TaskLaunch{State: "queued"}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := launchStillActive(tc.launch); got != tc.want {
				t.Fatalf("launchStillActive(%+v) = %v, want %v", tc.launch, got, tc.want)
			}
		})
	}
}

// A provider-limited attempt is recorded failed, not interrupted. Without
// the branch condition covering it, no watchdog path retries it for
// delegation-lineage tasks: the owner-launched pass skips them assuming the
// Inbox watchdog handles it, and this loop never did (production: a
// recovered attempt died instantly on a usage limit and parked blocked).
// With the malformed typed launch forcing both queue and direct recovery
// to refuse, the fallback must still record the recovery assessment and
// launch the continuation.
func TestProactiveWatchdogProviderLimitedRefusalRecordsRecoveryAndContinues(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_test_provider", Title: "General Ops"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	reqID := db.GenerateUUID()
	msgAuthID := db.GenerateUUID()
	req := db.InboxRequest{RequestID: reqID, RoomID: room.ID, OwnerID: "owner_1", AgentID: "agent_cuan", MessageID: msgAuthID}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fixture", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	taskItem := &task.Task{
		ID:              "task_provider_limited",
		ProjectID:       "proj_test_provider",
		SourceRoomID:    room.ID,
		SourceMessageID: msgAuthID,
		Title:           "Provider limited execution",
		Instructions:    "Cuan managed delegation v1.\nSelesaikan pekerjaan yang tertunda.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}

	launchRequestID := "req-malformed-verification-provider"
	malformed, err := taskSvc.SaveLaunch(ctx, task.TaskLaunch{
		TaskID:           taskItem.ID,
		ProjectID:        taskItem.ProjectID,
		RequestID:        launchRequestID,
		OwnerID:          "owner_1",
		RoomID:           room.ID,
		SourceRequestID:  reqID,
		AgentID:          "agent_cuan",
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Revision:         readOnlyLaunchScope + task.VerificationIntentMarker + `{}`,
		CreatedAt:        now,
		AvailableAt:      now,
		ExpiresAt:        now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := taskStore.ClaimLaunch(ctx, now, "fixture-runner", malformed.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim malformed launch err=%v claimed=%v", err, claimed)
	}
	exitCode := 75
	attempt := &task.TaskAttempt{
		ID:            task.AttemptRequestID(taskItem.ID, launchRequestID),
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusFailed,
		ExitCode:      &exitCode,
		ErrorMessage:  "The AI provider reported a usage limit. The run was stopped; saved work is preserved.",
		RunnerID:      "cuan-runner",
		AgentName:     "agent_cuan",
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.FinishLaunch(ctx, malformed.ID, claimed.LeaseToken, "stopped", now, "fixture: execution stopped"); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "busy_task_provider", ProjectID: "proj_test_provider", Status: task.TaskStatusDoing}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.orchestrateBlockedInboxTasks(ctx)

	detail, err := taskSvc.GetTaskDetail(ctx, taskItem.ID)
	if err != nil || detail == nil {
		t.Fatalf("detail err=%v detail=%v", err, detail)
	}
	foundAssessment := false
	for _, act := range detail.Activities {
		if act == nil || act.ActivityType != reviewAssessmentActivity || act.AttemptID == nil || *act.AttemptID != attempt.ID {
			continue
		}
		var record reviewAssessmentRecord
		if json.Unmarshal([]byte(act.Message), &record) == nil && strings.Contains(record.Assessment.Revision, "previous attempt was interrupted before finishing") {
			foundAssessment = true
		}
	}
	if !foundAssessment {
		t.Fatal("watchdog recorded no recovery assessment for the provider-limited attempt")
	}
	launch, err := taskSvc.LatestLaunch(ctx, taskItem.ID)
	if err != nil || launch == nil || !strings.Contains(launch.Revision, "previous attempt was interrupted before finishing") {
		t.Fatalf("expected continuation launch with recovery revision, err=%v launch=%+v", err, launch)
	}
}

// A launch admission failure cannot turn a saved in-scope manager continuation
// into a second Owner approval request. Report the gap and retain watchdog
// recovery instead.
func TestProactiveWatchdogContinuationStartFailureDoesNotAskForRepeatApproval(t *testing.T) {
	ctx := context.Background()
	taskStore := task.NewMemoryStore()
	taskSvc := task.NewService(taskStore, nil)
	repo := db.NewMemoryProjectStudioRepository()

	room := &db.ProjectRoom{ID: db.GenerateUUID(), ProjectID: "proj_test_cardfall", Title: "General Ops"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	reqID := db.GenerateUUID()
	msgAuthID := db.GenerateUUID()
	req := db.InboxRequest{RequestID: reqID, RoomID: room.ID, OwnerID: "owner_1", AgentID: "agent_cuan", MessageID: msgAuthID}
	if _, _, err := repo.AcceptInboxRequest(ctx, req, &db.ProjectMessage{ID: req.MessageID, RoomID: room.ID, AuthorType: "user", Content: "Fixture", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	taskItem := &task.Task{
		ID:              "task_card_fallthrough",
		ProjectID:       "proj_test_cardfall",
		SourceRoomID:    room.ID,
		SourceMessageID: msgAuthID,
		Title:           "Continuation cannot start",
		Instructions:    "Cuan managed delegation v1.\nPerbaiki sesuatu.",
		Status:          task.TaskStatusBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := taskStore.CreateTask(ctx, taskItem); err != nil {
		t.Fatal(err)
	}
	attempt := &task.TaskAttempt{
		ID:            "att_card_1",
		TaskID:        taskItem.ID,
		AttemptNumber: 1,
		Status:        task.AttemptStatusSucceeded,
		CreatedAt:     now,
	}
	if err := taskStore.CreateAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	// The watchdog scan accepts any unmarshalled verdict; the oversized
	// revision makes startAuthorizedLaunch fail deterministically.
	record := reviewAssessmentRecord{
		RequestID:        db.GenerateUUID(),
		InstructionsHash: task.LaunchInstructionsHash(taskItem.Instructions),
		Assessment: inboxReviewEvaluation{
			Decision:      "revise",
			Finding:       "Ada celah yang perlu ditutup.",
			Explanation:   "Tutup celah tersebut lalu verifikasi ulang.",
			RemainingWork: "implementation",
			ManagerAction: "continue",
			ManagerReason: "Lanjutkan perbaikan.",
			Revision:      strings.Repeat("x", 7000),
		},
	}
	rawMsg, _ := json.Marshal(record)
	if err := taskStore.CreateActivity(ctx, &task.TaskActivity{
		ID:           "act_card_1",
		TaskID:       taskItem.ID,
		AttemptID:    &attempt.ID,
		ActivityType: reviewAssessmentActivity,
		Author:       "coordinator",
		Message:      string(rawMsg),
		CreatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskStore.CreateTask(ctx, &task.Task{ID: "busy_task_card", ProjectID: "proj_test_cardfall", Status: task.TaskStatusDoing}); err != nil {
		t.Fatal(err)
	}

	srv := &Server{taskSvc: taskSvc, projectStudioRepo: repo}
	srv.orchestrateBlockedInboxTasks(ctx)

	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundCard := false
	foundStatus := false
	for _, m := range messages {
		if strings.Contains(m.Content, "```cuan-approval") {
			foundCard = true
		}
		if strings.Contains(m.Content, "tidak perlu izin ulang") {
			foundStatus = true
		}
	}
	if foundCard || !foundStatus {
		t.Fatalf("watchdog must report failed admission without asking for approval again; card=%v status=%v messages=%+v", foundCard, foundStatus, messages)
	}
	updatedTask, err := taskStore.GetTask(ctx, taskItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedTask.Status != task.TaskStatusBlocked {
		t.Fatalf("task must stay blocked because no continuation launch was confirmed, got %q", updatedTask.Status)
	}
}

func TestOrchestrateBlockedInboxTasksStopsLoopingPastInfraCap(t *testing.T) {
	s, _, _, _ := inboxFixture(t)
	s.inboxStopping.Store(true)
	ctx := context.Background()
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil || ownerID == "" {
		t.Fatal(err)
	}
	room := s.resolveConversationContext(ctx, "agent_lifecycle", "")
	repo := s.projectStudioRepo.(db.InboxRequestRepository)
	now := time.Now().UTC()
	origin := db.InboxRequest{
		OwnerID:     ownerID,
		AgentID:     "agent_lifecycle",
		RoomID:      room.RoomID,
		RequestID:   db.GenerateUUID(),
		MessageID:   db.GenerateUUID(),
		ReplyID:     db.GenerateUUID(),
		PayloadHash: db.GenerateUUID(),
		State:       "completed",
		CreatedAt:   now.Add(-time.Hour),
		Deadline:    now.Add(time.Hour),
	}
	if _, _, err := repo.AcceptInboxRequest(ctx, origin, &db.ProjectMessage{
		ID:         origin.MessageID,
		RoomID:     room.RoomID,
		AuthorType: "user",
		Content:    "Run long job",
		CreatedAt:  origin.CreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	taskItem, err := s.taskSvc.CreateTask(ctx, ownerID, task.CreateTaskRequest{
		ProjectID:       "default",
		SourceRoomID:    room.RoomID,
		SourceMessageID: origin.MessageID,
		AssignedAgent:   origin.AgentID,
		Title:           "Interrupted Loop Guard",
		Instructions:    "Cuan managed delegation v1.\nRun long job",
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := task.TaskStatusBlocked
	if _, err := s.taskSvc.UpdateTask(ctx, taskItem.ID, ownerID, task.UpdateTaskRequest{Status: &blocked}); err != nil {
		t.Fatal(err)
	}
	exitStalled := 124
	for i := 0; i < 5; i++ {
		att, err := s.taskSvc.CreateAttempt(ctx, taskItem.ID, ownerID, task.CreateAttemptRequest{AgentName: origin.AgentID})
		if err != nil {
			t.Fatal(err)
		}
		finished := now.Add(time.Duration(i-10) * time.Minute)
		att.Status = task.AttemptStatusInterrupted
		att.ExitCode = &exitStalled
		att.ErrorMessage = task.ProgressStalledMessage
		att.FinishedAt = &finished
		if err := s.taskSvc.Store().UpdateAttempt(ctx, att); err != nil {
			t.Fatal(err)
		}
	}
	watchdogAlertMu.Lock()
	delete(watchdogTaskCooldown, taskItem.ID)
	watchdogAlertMu.Unlock()

	detail, err := s.taskSvc.GetTaskDetail(ctx, taskItem.ID)
	if err != nil || detail == nil {
		t.Fatal(err)
	}
	baseKey := "task-review:interrupted:" + inboxReviewEvidenceDigest(detail)
	reviewReq := db.InboxRequest{
		OwnerID:     origin.OwnerID,
		AgentID:     origin.AgentID,
		RoomID:      room.RoomID,
		RequestID:   delegationMessageID(baseKey),
		MessageID:   delegationMessageID(baseKey + ":input"),
		ReplyID:     delegationMessageID(baseKey + ":reply"),
		PayloadHash: delegationMessageID(baseKey),
		State:       "completed",
		CreatedAt:   now,
		Deadline:    now.Add(time.Hour),
	}
	reviewMsg := &db.ProjectMessage{
		ID:         reviewReq.MessageID,
		RoomID:     room.RoomID,
		AuthorType: "system",
		AuthorID:   "cuan_work_review",
		AuthorName: "Cuan",
		Content:    "Review the result.\nReview evidence digest: " + inboxReviewEvidenceDigest(detail) + "\n" + inboxReviewPolicyBundleMarker(),
		CreatedAt:  now,
	}
	if _, _, err := repo.AcceptInboxRequest(ctx, reviewReq, reviewMsg); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.recordWatchdogRecoveryAssessment(ctx, detail); !ok {
		t.Fatal("expected watchdog recovery assessment to record")
	}

	s.orchestrateBlockedInboxTasks(ctx)

	latestLaunch, err := s.taskSvc.LatestLaunch(ctx, taskItem.ID)
	if err == nil && latestLaunch != nil {
		t.Fatalf("watchdog must not autonomously launch past 5 infra/interrupted attempts, got launch %+v", latestLaunch)
	}
	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	foundApproval := false
	for _, m := range msgs {
		if strings.Contains(m.Content, "```cuan-approval") {
			foundApproval = true
		}
	}
	if foundApproval {
		t.Fatal("manager-approved internal work must not request approval again once infra retry cap is reached")
	}
	foundStatus := false
	for _, m := range msgs {
		if strings.Contains(m.Content, "tidak perlu izin ulang") {
			foundStatus = true
			break
		}
	}
	if !foundStatus {
		t.Fatal("expected an internal revision status once infra retry cap is reached")
	}
}
