package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

func TestParseInboxRoomSplit(t *testing.T) {
	valid := "Saya pisahkan topik ini.\n```cuan-room-split\n{\"title\":\"Status warna task\",\"context\":\"Task queued masih tampil merah.\",\"task_id\":\"task_1\"}\n```"
	clean, action, err := parseInboxRoomSplit(valid)
	if err != nil || action == nil {
		t.Fatalf("expected valid split parse, got: %v", err)
	}
	if clean != "Saya pisahkan topik ini." {
		t.Fatalf("unexpected clean text: %s", clean)
	}
	if action.Title != "Status warna task" || action.Context != "Task queued masih tampil merah." || action.TaskID != "task_1" {
		t.Fatalf("unexpected action: %+v", action)
	}

	for _, bad := range []string{
		"```cuan-room-split\n{\"title\":\"\"}\n```",
		"```cuan-room-split\n{\"title\":\"ok\",\"unknown\":true}\n```",
		"```cuan-room-split\n{\"title\":\"" + strings.Repeat("a", 201) + "\"}\n```",
		"```cuan-room-split\n{\"title\":\"a\"}\n```\n```cuan-room-split\n{\"title\":\"b\"}\n```",
	} {
		if _, _, err := parseInboxRoomSplit(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestApplyInboxRoomSplitCreatesRoomAndForwardsWork(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        db.GenerateUUID(),
		ProjectID: "proj_split",
		Title:     "Percakapan asal",
		Topic:     "agent-topic:agent_cuan",
	}); err != nil {
		t.Fatal(err)
	}
	source, err := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_split")
	if err != nil || len(source) != 1 {
		t.Fatalf("source room missing: %v %d", err, len(source))
	}

	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:       "proj_split",
		SourceRoomID:    source[0].ID,
		SourceMessageID: db.GenerateUUID(),
		Title:           "Perbaiki warna status",
	})
	if err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{
		RoomID:    source[0].ID,
		RequestID: db.GenerateUUID(),
		MessageID: db.GenerateUUID(),
		OwnerID:   "owner_test",
		AgentID:   "agent_cuan",
		CreatedAt: time.Now(),
	}
	content := "Saya pisahkan topik ini.\n```cuan-room-split\n{\"title\":\"Status task merah\",\"context\":\"Task berstatus queued masih tampil merah.\",\"task_id\":\"" + created.ID + "\"}\n```"
	reply := s.applyInboxRoomSplit(ctx, q, content)

	rooms, err := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_split")
	if err != nil || len(rooms) != 2 {
		t.Fatalf("expected a new room in the same project, got %d (%v)", len(rooms), err)
	}
	var newRoom *db.ProjectRoom
	for i := range rooms {
		if rooms[i].ID != source[0].ID {
			newRoom = &rooms[i]
		}
	}
	if newRoom == nil {
		t.Fatal("new room not found")
	}
	if newRoom.Title != "Status task merah" || newRoom.Topic != "agent-topic:agent_cuan" || newRoom.ProjectID != "proj_split" {
		t.Fatalf("unexpected new room: %+v", newRoom)
	}
	if !strings.Contains(reply, "/inbox/"+newRoom.ID) {
		t.Fatalf("reply does not link the new room: %s", reply)
	}
	if strings.Contains(reply, "```cuan-room-split") {
		t.Fatalf("action marker leaked into reply: %s", reply)
	}

	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, newRoom.ID)
	if err != nil || len(messages) != 1 {
		t.Fatalf("expected forwarded context message, got %d (%v)", len(messages), err)
	}
	if !strings.Contains(messages[0].Content, "Task berstatus queued masih tampil merah.") ||
		!strings.Contains(messages[0].Content, "/inbox/"+source[0].ID) ||
		!strings.Contains(messages[0].Content, created.ID) {
		t.Fatalf("forwarded context is incomplete: %s", messages[0].Content)
	}

	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceRoomID != newRoom.ID {
		t.Fatalf("task was not re-bound to the new room: %s", detail.SourceRoomID)
	}

	originMessages, _ := s.projectStudioRepo.ListMessagesByRoomID(ctx, source[0].ID)
	if len(originMessages) != 0 {
		t.Fatalf("source conversation must not be polluted with forwarded content: %d", len(originMessages))
	}

	// A retry of the same request must reuse the room instead of duplicating it.
	retryReply := s.applyInboxRoomSplit(ctx, q, content)
	roomsAfterRetry, _ := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_split")
	if len(roomsAfterRetry) != 2 || !strings.Contains(retryReply, "/inbox/"+newRoom.ID) {
		t.Fatalf("retry created a duplicate room: %d %s", len(roomsAfterRetry), retryReply)
	}
}

func TestApplyInboxRoomSplitMovesQueuedTaskWithFailedAttempt(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj_queued",
		Title:     "Percakapan asal",
		Topic:     "agent-topic:agent_cuan",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:       "proj_queued",
		SourceRoomID:    roomID,
		SourceMessageID: db.GenerateUUID(),
		Title:           "Pekerjaan antre",
		Status:          task.TaskStatusQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "att_failed", TaskID: created.ID, Status: task.AttemptStatusFailed, ErrorMessage: "provider session timed out", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), OwnerID: "owner_test", AgentID: "agent_cuan", CreatedAt: time.Now()}
	reply := s.applyInboxRoomSplit(ctx, q, "```cuan-room-split\n{\"title\":\"Topik antre\",\"context\":\"Konteks.\",\"task_id\":\""+created.ID+"\"}\n```")
	if strings.Contains(reply, "sedang berjalan") {
		t.Fatalf("queued work must not be described as running: %s", reply)
	}
	if !strings.Contains(reply, "ikut dipindahkan") {
		t.Fatalf("expected moved-work notice, got: %s", reply)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	rooms, _ := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_queued")
	if len(rooms) != 2 {
		t.Fatalf("expected the new topic room, got %d", len(rooms))
	}
	var newRoomID string
	for i := range rooms {
		if rooms[i].ID != roomID {
			newRoomID = rooms[i].ID
		}
	}
	if detail.SourceRoomID != newRoomID {
		t.Fatalf("queued task was not moved to the new room: %s", detail.SourceRoomID)
	}
	if !strings.Contains(reply, "/inbox/"+newRoomID) {
		t.Fatalf("reply does not link the new room: %s", reply)
	}
	originMessages, _ := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if len(originMessages) != 0 {
		t.Fatalf("source conversation must not be polluted with forwarded content: %d", len(originMessages))
	}
}

func TestApplyInboxRoomSplitKeepsRunningTaskInPlace(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj_started",
		Title:     "Percakapan asal",
		Topic:     "agent-topic:agent_cuan",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:       "proj_started",
		SourceRoomID:    roomID,
		SourceMessageID: db.GenerateUUID(),
		Title:           "Pekerjaan berjalan",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "att_running", TaskID: created.ID, RunnerID: "runner_a", Status: task.AttemptStatusRunning, StartedAt: ptrTime(time.Now()), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), OwnerID: "owner_test", AgentID: "agent_cuan", CreatedAt: time.Now()}
	reply := s.applyInboxRoomSplit(ctx, q, "```cuan-room-split\n{\"title\":\"Topik baru\",\"context\":\"Konteks.\",\"task_id\":\""+created.ID+"\"}\n```")
	if !strings.Contains(reply, "sedang berjalan") || !strings.Contains(reply, "tetap terhubung") {
		t.Fatalf("expected running-work notice, got: %s", reply)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceRoomID != roomID {
		t.Fatalf("running task's authorization was moved: %s", detail.SourceRoomID)
	}
	rooms, _ := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_started")
	if len(rooms) != 2 {
		t.Fatalf("expected the new topic room to still be created, got %d", len(rooms))
	}
}

func TestApplyInboxRoomSplitKeepsVerifiedTaskInPlace(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj_verified",
		Title:     "Percakapan asal",
		Topic:     "agent-topic:agent_cuan",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:       "proj_verified",
		SourceRoomID:    roomID,
		SourceMessageID: db.GenerateUUID(),
		Title:           "Pekerjaan selesai",
	})
	if err != nil {
		t.Fatal(err)
	}
	exitZero := 0
	finished := time.Now()
	if err := s.taskSvc.Store().CreateAttempt(ctx, &task.TaskAttempt{ID: "att_done", TaskID: created.ID, RunnerID: "runner_a", Status: task.AttemptStatusSucceeded, ExitCode: &exitZero, FinishedAt: &finished, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	review := task.TaskStatusReview
	if _, err := s.taskSvc.UpdateTask(ctx, created.ID, "owner", task.UpdateTaskRequest{Status: &review, CompleteNote: ptrString("verified result")}); err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{RoomID: roomID, RequestID: db.GenerateUUID(), MessageID: db.GenerateUUID(), OwnerID: "owner_test", AgentID: "agent_cuan", CreatedAt: time.Now()}
	reply := s.applyInboxRoomSplit(ctx, q, "```cuan-room-split\n{\"title\":\"Topik baru\",\"context\":\"Konteks.\",\"task_id\":\""+created.ID+"\"}\n```")
	if !strings.Contains(reply, "sudah selesai dan terverifikasi") {
		t.Fatalf("expected verified-work notice, got: %s", reply)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceRoomID != roomID {
		t.Fatalf("verified task's authorization was moved: %s", detail.SourceRoomID)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func ptrString(s string) *string { return &s }

func TestUpdateTaskPersistsSourceMessageID(t *testing.T) {
	ctx := context.Background()
	svc := task.NewService(task.NewMemoryStore(), nil)
	created, err := svc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:       "proj_move",
		SourceRoomID:    "room_one",
		SourceMessageID: "message_one",
		Title:           "Pindah konteks",
	})
	if err != nil {
		t.Fatal(err)
	}
	room, message := "room_two", "message_two"
	if _, err := svc.UpdateTask(ctx, created.ID, "coordinator", task.UpdateTaskRequest{SourceRoomID: &room, SourceMessageID: &message}); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.GetTaskDetail(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceRoomID != room || detail.SourceMessageID != message {
		t.Fatalf("source binding not persisted together: room=%s message=%s", detail.SourceRoomID, detail.SourceMessageID)
	}
}

func TestApplyInboxRoomSplitRejectsTaskFromAnotherProject(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "proj_a",
		Title:     "Project A",
		Topic:     "agent-topic:agent_cuan",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "proj_b",
		Title:     "Project B work",
	})
	if err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{RoomID: roomID, RequestID: db.GenerateUUID(), OwnerID: "owner_test"}
	content := "```cuan-room-split\n{\"title\":\"Pindah\",\"task_id\":\"" + created.ID + "\"}\n```"
	reply := s.applyInboxRoomSplit(ctx, q, content)

	if !strings.Contains(reply, "proyek lain") {
		t.Fatalf("expected project isolation rejection, got: %s", reply)
	}
	rooms, _ := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_a")
	if len(rooms) != 1 {
		t.Fatalf("project isolation breach: created %d rooms", len(rooms))
	}
}

func TestApplyInboxRoomSplitUsesWorkProjectForUnpinnedRoom(t *testing.T) {
	ctx := context.Background()
	s, _ := setupTestChatServer(t)
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Unpinned chat",
		Topic:     "agent-topic:agent_cuan",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID: "proj_work",
		Title:     "Work project task",
	})
	if err != nil {
		t.Fatal(err)
	}

	q := db.InboxRequest{RoomID: roomID, RequestID: db.GenerateUUID(), OwnerID: "owner_test"}
	content := "```cuan-room-split\n{\"title\":\"Topik kerja\",\"context\":\"Konteks kerja.\",\"task_id\":\"" + created.ID + "\"}\n```"
	reply := s.applyInboxRoomSplit(ctx, q, content)
	if !strings.Contains(reply, "Topik dipisahkan") {
		t.Fatalf("unexpected reply: %s", reply)
	}
	rooms, err := s.projectStudioRepo.ListRoomsByProjectID(ctx, "proj_work")
	if err != nil || len(rooms) != 1 || rooms[0].Title != "Topik kerja" {
		t.Fatalf("new room did not follow the work project: %d %+v %v", len(rooms), rooms, err)
	}
}

func TestCoordinatorResponseAcceptsRoomSplit(t *testing.T) {
	raw := `{"reply":"Topik saya pisahkan.","topic_title":"","action":{"kind":"room_split","payload":{"title":"Status task merah","context":"Task queued masih tampil merah."}}}`
	out, err := decodeInboxCoordinatorResponse(raw)
	if err != nil {
		t.Fatalf("room_split response rejected: %v", err)
	}
	if !strings.Contains(out, "```cuan-room-split") || !strings.Contains(out, "Status task merah") {
		t.Fatalf("room_split marker missing: %s", out)
	}

	bad := `{"reply":"Topik saya pisahkan.","topic_title":"","action":{"kind":"room_split","payload":{"title":""}}}`
	if _, err := decodeInboxCoordinatorResponse(bad); err == nil {
		t.Fatal("expected empty room_split title to be rejected")
	}
}
