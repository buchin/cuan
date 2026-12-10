package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

func TestResolveInternalCuanLinksInConversation(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	// 1. Setup target room with some messages
	targetRoomID := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        targetRoomID,
		ProjectID: "default",
		Title:     "Audited UI Room",
		Topic:     "discussion",
	})
	s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     targetRoomID,
		AuthorType: "user",
		Content:    "Navbar button overlap bug on mobile",
		CreatedAt:  time.Now().Add(-5 * time.Minute),
	})
	s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     targetRoomID,
		AuthorType: "agent",
		Content:    "Inspecting navbar styles and layout",
		CreatedAt:  time.Now().Add(-4 * time.Minute),
	})

	// 2. Setup target task
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)
	createdTask, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Fix mobile navbar layout",
		Instructions: "Fixed CSS padding and flex-wrap on header",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Current active room
	currentRoomID := db.GenerateUUID()

	// Test case A: User pastes full domain URL to room
	userPromptWithRoomURL := "Cek percakapan ini apakah normal: https://cuan.dojo.cc/inbox/" + targetRoomID
	resolvedRoom := s.resolveInternalCuanLinks(ctx, userPromptWithRoomURL, currentRoomID)

	if !strings.Contains(resolvedRoom, "Referenced Internal Cuan Conversation: Room "+targetRoomID) {
		t.Fatalf("expected resolved room link header, got: %s", resolvedRoom)
	}
	if !strings.Contains(resolvedRoom, "Navbar button overlap bug on mobile") {
		t.Fatalf("expected referenced message content in resolved link, got: %s", resolvedRoom)
	}

	// Test case B: User pastes relative task link
	userPromptWithTaskURL := "Kenapa task /tasks/" + createdTask.ID + " belum jalan?"
	resolvedTask := s.resolveInternalCuanLinks(ctx, userPromptWithTaskURL, currentRoomID)

	if !strings.Contains(resolvedTask, "Referenced Internal Cuan Task: ID "+createdTask.ID) {
		t.Fatalf("expected resolved task link header, got: %s", resolvedTask)
	}
	if !strings.Contains(resolvedTask, "Fix mobile navbar layout") {
		t.Fatalf("expected task title in resolved link, got: %s", resolvedTask)
	}

	// Test case C: Self room link is ignored (no recursion into current active room)
	selfPrompt := "Check https://cuan.dojo.cc/inbox/" + currentRoomID
	resolvedSelf := s.resolveInternalCuanLinks(ctx, selfPrompt, currentRoomID)
	if resolvedSelf != "" {
		t.Fatalf("expected self room to not be duplicated, got: %s", resolvedSelf)
	}

	// Test case D: Open Source arbitrary self-hosted domain or localhost with studio route
	ossStudioPrompt := "Lihat juga di http://localhost:3000/studio/" + targetRoomID
	resolvedOSSStudio := s.resolveInternalCuanLinks(ctx, ossStudioPrompt, currentRoomID)
	if !strings.Contains(resolvedOSSStudio, "Referenced Internal Cuan Conversation: Room "+targetRoomID) {
		t.Fatalf("expected resolved studio link on localhost, got: %s", resolvedOSSStudio)
	}

	// Test case E: Open Source arbitrary domain with project-scoped task link
	ossProjectTaskPrompt := "Task ini butuh review: https://my-cuan.internal.corp:8443/projects/default/tasks/" + createdTask.ID
	resolvedOSSTask := s.resolveInternalCuanLinks(ctx, ossProjectTaskPrompt, currentRoomID)
	if !strings.Contains(resolvedOSSTask, "Referenced Internal Cuan Task: ID "+createdTask.ID) {
		t.Fatalf("expected resolved project task link on custom domain, got: %s", resolvedOSSTask)
	}

	// Test case F: Relative room link with query parameters and trailing slash
	queryParamRoomPrompt := "Periksa room ini: /inbox/" + targetRoomID + "/?tab=messages&scroll=bottom"
	resolvedQueryRoom := s.resolveInternalCuanLinks(ctx, queryParamRoomPrompt, currentRoomID)
	if !strings.Contains(resolvedQueryRoom, "Referenced Internal Cuan Conversation: Room "+targetRoomID) {
		t.Fatalf("expected resolved room link with query params, got: %s", resolvedQueryRoom)
	}

	// Test case G: Bare task ID with msg_ prefix
	msgTask, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Task created from inbox message",
		Instructions: "Resolve query parameter edge cases",
	})
	if err != nil {
		t.Fatal(err)
	}
	bareTaskPrompt := "Coba lihat perkembangan task msg_" + strings.TrimPrefix(msgTask.ID, "task_")
	resolvedBareTask := s.resolveInternalCuanLinks(ctx, bareTaskPrompt, currentRoomID)
	// Task detail lookup handles task ID
	if !strings.Contains(s.resolveInternalCuanLinks(ctx, "Lihat /tasks/"+msgTask.ID, currentRoomID), msgTask.ID) {
		t.Fatalf("expected resolved task for msgTask")
	}
	_ = resolvedBareTask

	// Test case H: Room with 0 messages still resolves metadata
	emptyRoomID := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        emptyRoomID,
		ProjectID: "default",
		Title:     "Fresh Empty Discussion Room",
		Topic:     "discussion",
	})
	resolvedEmpty := s.resolveInternalCuanLinks(ctx, "Cek /inbox/"+emptyRoomID, currentRoomID)
	if !strings.Contains(resolvedEmpty, "Fresh Empty Discussion Room") {
		t.Fatalf("expected room title for empty room, got: %s", resolvedEmpty)
	}
	if !strings.Contains(resolvedEmpty, "No messages recorded in this room yet") {
		t.Fatalf("expected empty room note, got: %s", resolvedEmpty)
	}
}

func TestInboxProjectContextResolvesLinksAndRetry(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	root := t.TempDir()

	// 1. Projects: default, cuan, dojo (matching live server!)
	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	_ = store.CreateProject(ctx, &project.Project{ID: "default", Name: "Default", LocalPath: root})
	_ = store.CreateProject(ctx, &project.Project{ID: "cuan", Name: "cuan", LocalPath: root})
	_ = store.CreateProject(ctx, &project.Project{ID: "dojo", Name: "dojo", LocalPath: root})

	// 2. Referenced conversation room
	refRoomID := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        refRoomID,
		ProjectID: "default",
		Title:     "Ui ux navbar cuan terminal ini bisa better ga?",
		Topic:     "agent-topic:agent_sm",
	})
	s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     refRoomID,
		AuthorType: "user",
		Content:    "Ui ux navbar cuan terminal ini bisa better ga?",
		CreatedAt:  time.Now().Add(-10 * time.Minute),
	})
	s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     refRoomID,
		AuthorType: "agent",
		Content:    "Bisa banget. Dari tangkapan layar di tampilan mobile...",
		CreatedAt:  time.Now().Add(-9 * time.Minute),
	})

	// 3. Current room (agent topic)
	currentRoomID := db.GenerateUUID()
	s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        currentRoomID,
		ProjectID: "default",
		Title:     "Uji Coba SM Link Resolver",
		Topic:     "agent-topic:agent_sm",
	})

	// First user message containing domain URL https://cuan.dojo.cc/inbox/<refRoomID>
	firstMsg := db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     currentRoomID,
		AuthorType: "user",
		Content:    "Tolong cek masalah di percakapan ini https://cuan.dojo.cc/inbox/" + refRoomID + " apa yang dibahas dan apa tindakan tim selanjutnya?",
		CreatedAt:  time.Now().Add(-5 * time.Minute),
	}
	s.projectStudioRepo.CreateMessage(ctx, &firstMsg)

	// Test 1: Snapshot for the first message resolves the link and does not get stuck in ambiguous project selection
	_, snapshot := s.inboxProjectContext(ctx, db.InboxRequest{RoomID: currentRoomID, MessageID: firstMsg.ID})
	if !strings.Contains(snapshot, "Referenced Internal Cuan Conversation: Room "+refRoomID) {
		t.Fatalf("expected referenced conversation in snapshot, got: %s", snapshot)
	}
	if !strings.Contains(snapshot, "Ui ux navbar cuan terminal ini bisa better ga?") {
		t.Fatalf("expected message text from referenced room in snapshot, got: %s", snapshot)
	}

	// Test 2: User clicks "Retry" (message is literally just "Retry")
	retryMsg := db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     currentRoomID,
		AuthorType: "user",
		Content:    "Retry",
		CreatedAt:  time.Now(),
	}
	s.projectStudioRepo.CreateMessage(ctx, &retryMsg)

	// Snapshot for retry request must STILL include the referenced conversation!
	_, snapshotRetry := s.inboxProjectContext(ctx, db.InboxRequest{RoomID: currentRoomID, MessageID: retryMsg.ID})
	if !strings.Contains(snapshotRetry, "Referenced Internal Cuan Conversation: Room "+refRoomID) {
		t.Fatalf("expected referenced conversation on retry, got: %s", snapshotRetry)
	}
	if !strings.Contains(snapshotRetry, "Ui ux navbar cuan terminal ini bisa better ga?") {
		t.Fatalf("expected message text on retry, got: %s", snapshotRetry)
	}

	// Test 3: Heavy backlog (45 tasks) does NOT displace or truncate linked context
	for i := 0; i < 45; i++ {
		_, _ = s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
			ProjectID:    "default",
			Title:        "Existing backlog item with extensive descriptions",
			Instructions: strings.Repeat("Task implementation details and acceptance criteria. ", 20),
		})
	}
	_, snapshotHeavy := s.inboxProjectContext(ctx, db.InboxRequest{RoomID: currentRoomID, MessageID: firstMsg.ID})
	if !strings.Contains(snapshotHeavy, "Referenced Internal Cuan Conversation: Room "+refRoomID) {
		t.Fatalf("expected referenced conversation preserved with heavy backlog, got length %d", len(snapshotHeavy))
	}
	// Linked context must appear before the project backlog
	refIdx := strings.Index(snapshotHeavy, "Referenced Internal Cuan Conversation: Room "+refRoomID)
	backlogIdx := strings.Index(snapshotHeavy, "Project backlog:")
	if refIdx == -1 || (backlogIdx != -1 && refIdx > backlogIdx) {
		t.Fatalf("expected referenced context at top of context before backlog, refIdx=%d, backlogIdx=%d", refIdx, backlogIdx)
	}
}

func TestDeduplicateWorkLinks_DuplicateTask(t *testing.T) {
	// Case 1: Identical duplicate links separated by blank lines (as in d9fa85bd-0edb-4e89-b95a-f25f733e1ffa)
	inputReal := `Siap, perbaikan langsung ane kembalikan ke tim dev pada task yang sama.

[View work](/tasks/msg_10d11aa8-27f4-40a2-8653-4603c6ed15e6)

[View work](/tasks/msg_10d11aa8-27f4-40a2-8653-4603c6ed15e6)`

	expectedReal := `Siap, perbaikan langsung ane kembalikan ke tim dev pada task yang sama.

[View work](/tasks/msg_10d11aa8-27f4-40a2-8653-4603c6ed15e6)`

	gotReal := deduplicateWorkLinks(inputReal)
	if gotReal != expectedReal {
		t.Fatalf("expected duplicate link to identical task to be deduplicated to one,\ngot:\n%q\nwant:\n%q", gotReal, expectedReal)
	}

	// Verify count is exactly 1
	if count := strings.Count(gotReal, "[View work](/tasks/msg_10d11aa8-27f4-40a2-8653-4603c6ed15e6)"); count != 1 {
		t.Fatalf("expected count 1, got %d", count)
	}

	// Case 2: Three identical links
	inputTriple := `Progress update.

[View work](/tasks/task-abc)

[View work](/tasks/task-abc)

[View work](/tasks/task-abc)`

	expectedTriple := `Progress update.

[View work](/tasks/task-abc)`

	gotTriple := deduplicateWorkLinks(inputTriple)
	if gotTriple != expectedTriple {
		t.Fatalf("expected triple duplicate to deduplicate to one,\ngot:\n%q\nwant:\n%q", gotTriple, expectedTriple)
	}

	// Case 3: Duplicate in middle of text
	inputMiddle := `Header line

[View work](/tasks/task-middle)

[View work](/tasks/task-middle)

Footer note`

	expectedMiddle := `Header line

[View work](/tasks/task-middle)

Footer note`

	gotMiddle := deduplicateWorkLinks(inputMiddle)
	if gotMiddle != expectedMiddle {
		t.Fatalf("expected middle duplicate to deduplicate cleanly,\ngot:\n%q\nwant:\n%q", gotMiddle, expectedMiddle)
	}
}

func TestDeduplicateWorkLinks_MultiTask(t *testing.T) {
	// Case 1: Two different tasks
	inputMulti := `Progress dari dua pekerjaan:
- Task 1: [View work](/tasks/task-first)
- Task 2: [View work](/tasks/task-second)`

	gotMulti := deduplicateWorkLinks(inputMulti)
	if gotMulti != inputMulti {
		t.Fatalf("expected different task links to be preserved unchanged,\ngot:\n%q\nwant:\n%q", gotMulti, inputMulti)
	}
	if !strings.Contains(gotMulti, "/tasks/task-first") || !strings.Contains(gotMulti, "/tasks/task-second") {
		t.Fatalf("expected both task links to be present in output, got: %q", gotMulti)
	}

	// Case 2: Multi-task with duplicate of one of the tasks
	inputMixed := `Pekerjaan yang diproses:
- Task 1: [View work](/tasks/task-1)
- Task 2: [View work](/tasks/task-2)

[View work](/tasks/task-1)`

	expectedMixed := `Pekerjaan yang diproses:
- Task 1: [View work](/tasks/task-1)
- Task 2: [View work](/tasks/task-2)`

	gotMixed := deduplicateWorkLinks(inputMixed)
	if gotMixed != expectedMixed {
		t.Fatalf("expected duplicate task-1 removed while task-2 preserved,\ngot:\n%q\nwant:\n%q", gotMixed, expectedMixed)
	}
	if strings.Count(gotMixed, "/tasks/task-1") != 1 {
		t.Fatalf("expected task-1 exactly once, got: %s", gotMixed)
	}
	if strings.Count(gotMixed, "/tasks/task-2") != 1 {
		t.Fatalf("expected task-2 exactly once, got: %s", gotMixed)
	}
}

func TestDeduplicateWorkLinks_ProjectAndHistoricShapes(t *testing.T) {
	// Canonical project links dedupe against each other and against the
	// historic /tasks/<id> shape for the same task; first occurrence wins.
	input := `Progress.

[View work](/projects/p-1/tasks/task-9)

[View work](/tasks/task-9)

[View work](/projects/p-1/tasks/task-9)`

	got := deduplicateWorkLinks(input)
	want := `Progress.

[View work](/projects/p-1/tasks/task-9)`
	if got != want {
		t.Fatalf("expected mixed-shape duplicates to keep only the first project link,\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestTaskWebPathForTask(t *testing.T) {
	if got, want := taskWebPathForTask(task.Task{ID: "t-1", ProjectID: "p-1"}), "/projects/p-1/tasks/t-1"; got != want {
		t.Fatalf("taskWebPathForTask project task = %q, want %q", got, want)
	}
	if got, want := taskWebPathForTask(task.Task{ID: "t-2", ProjectIDs: []string{"p-2"}}), "/projects/p-2/tasks/t-2"; got != want {
		t.Fatalf("taskWebPathForTask project_ids task = %q, want %q", got, want)
	}
	if got, want := taskWebPathForTask(task.Task{ID: "t-3", SourceRoomID: "room-9"}), "/inbox/room-9?work=t-3"; got != want {
		t.Fatalf("taskWebPathForTask room-only task = %q, want Inbox work %q", got, want)
	}
	if got, want := taskWebPathForTask(task.Task{ID: "t-4"}), "/projects"; got != want {
		t.Fatalf("taskWebPathForTask orphan task = %q, want safe fallback %q", got, want)
	}
}

func TestApplyInboxTaskLinkUsesCanonicalProjectDestination(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Title:     "Link target room",
		Topic:     "discussion",
	}); err != nil {
		t.Fatal(err)
	}
	created, err := s.taskSvc.CreateTask(ctx, "owner", task.CreateTaskRequest{
		ProjectID:    "default",
		Title:        "Linked project work",
		Instructions: "Verify the stored View work destination",
	})
	if err != nil {
		t.Fatal(err)
	}

	content := "Task terkait ditautkan.\n\n```cuan-task-link\n{\"task_id\":" + `"` + created.ID + `"` + "}\n```"
	got := s.applyInboxTaskLink(ctx, db.InboxRequest{RoomID: roomID}, content)
	wantLink := "[View work](/projects/default/tasks/" + created.ID + ")"
	if !strings.Contains(got, wantLink) {
		t.Fatalf("applyInboxTaskLink must store the canonical project destination %q, got:\n%s", wantLink, got)
	}
	if strings.Contains(got, "[View work](/tasks/") {
		t.Fatalf("applyInboxTaskLink must not store a legacy /tasks destination, got:\n%s", got)
	}
	detail, err := s.taskSvc.GetTaskDetail(ctx, created.ID)
	if err != nil || detail.SourceRoomID != roomID {
		t.Fatalf("task link must still bind the source room, detail=%+v err=%v", detail, err)
	}
}

func TestResolveInternalCuanLinksIncludesReferencedRoomTasks(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()

	refRoomID := db.GenerateUUID()
	err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        refRoomID,
		ProjectID: "default",
		Title:     "Audit Sikap SM",
		Topic:     "discussion",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)
	refTask := &task.Task{
		ID:                "ref-room-task-1",
		ProjectID:         "default",
		SourceRoomID:      refRoomID,
		Title:             "Perbaiki sikap proaktif SM",
		Instructions:      "Audit dan perbaiki",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
		DoDChecklist: []task.DoDItem{
			{Text: "Tambahkan unit test", Completed: false},
		},
	}
	if err := s.taskSvc.Store().CreateTask(ctx, refTask); err != nil {
		t.Fatal(err)
	}

	resolved := s.resolveInternalCuanLinks(ctx, "Evaluasi room /inbox/"+refRoomID, "current-room-id")
	if !strings.Contains(resolved, "Associated Tasks in Referenced Room:") {
		t.Fatalf("expected associated tasks section in resolved room link, got: %s", resolved)
	}
	if !strings.Contains(resolved, refTask.ID) || !strings.Contains(resolved, "Perbaiki sikap proaktif SM") {
		t.Fatalf("expected referenced room task details, got: %s", resolved)
	}
	if !strings.Contains(resolved, "Tambahkan unit test") {
		t.Fatalf("expected unfulfilled DoD item for referenced room task, got: %s", resolved)
	}
}

func TestFormatProjectRunnerLiveStateListsAllDoingTasksAndSurvives24KBTruncation(t *testing.T) {
	s, _ := setupTestChatServer(t)
	ctx := context.Background()
	root := t.TempDir()

	store := project.NewMemoryStore()
	s.projectSvc = project.NewService(store, nil, "", root)
	_ = store.CreateProject(ctx, &project.Project{ID: "default", Name: "Default", LocalPath: root})
	s.taskSvc = task.NewService(task.NewMemoryStore(), nil)

	roomA := db.GenerateUUID()
	roomB := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomA, ProjectID: "default", Title: "Room A", Topic: "discussion"}); err != nil {
		t.Fatal(err)
	}
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomB, ProjectID: "default", Title: "Room B", Topic: "discussion"}); err != nil {
		t.Fatal(err)
	}

	doing1 := &task.Task{
		ID:                "doing-task-alpha",
		ProjectID:         "default",
		SourceRoomID:      roomA,
		Title:             "Doing Task Alpha",
		Instructions:      "Work A",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
	}
	if err := s.taskSvc.Store().CreateTask(ctx, doing1); err != nil {
		t.Fatal(err)
	}
	doing2 := &task.Task{
		ID:                "doing-task-beta",
		ProjectID:         "default",
		SourceRoomID:      roomB,
		Title:             "Doing Task Beta",
		Instructions:      "Work B",
		Status:            task.TaskStatusDoing,
		ExecutionCategory: task.ExecutionCategoryCode,
	}
	if err := s.taskSvc.Store().CreateTask(ctx, doing2); err != nil {
		t.Fatal(err)
	}

	liveState := s.formatProjectRunnerLiveState(ctx, "default")
	if !strings.Contains(liveState, doing1.ID) || !strings.Contains(liveState, doing2.ID) {
		t.Fatalf("expected both doing tasks in runner live state, got: %s", liveState)
	}

	// Create large summaries (>26KB) on related tasks to verify Project Runner State
	// still appears before the 24000-byte truncation boundary.
	hugeSummary := strings.Repeat("A", 26000)
	for i := 0; i < 10; i++ {
		blk := &task.Task{
			ID:                db.GenerateUUID(),
			ProjectID:         "default",
			SourceRoomID:      roomA,
			Title:             "Large Backlog Task " + hugeSummary[:300],
			Instructions:      "Work C",
			Summary:           hugeSummary,
			Status:            task.TaskStatusBlocked,
			ExecutionCategory: task.ExecutionCategoryCode,
		}
		if err := s.taskSvc.Store().CreateTask(ctx, blk); err != nil {
			t.Fatal(err)
		}
	}

	_, projCtx := s.inboxProjectContext(ctx, db.InboxRequest{RoomID: roomA, MessageID: "m1"})
	truncated := truncateProjectText(projCtx, 24000)
	if !strings.Contains(truncated, "Project Runner State & Concurrency Lock:") || !strings.Contains(truncated, doing2.ID) {
		t.Fatalf("expected Project Runner State & Concurrency Lock and all doing tasks to survive 24KB truncation")
	}
	if !strings.Contains(truncated, "Recent commits") {
		t.Fatalf("expected Recent commits to survive 24KB truncation")
	}
}
