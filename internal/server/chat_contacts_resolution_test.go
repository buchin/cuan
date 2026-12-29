package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

// A conversation the owner marked done must come back to the Discussion tab as
// soon as the customer or owner writes again. Staying in Done hides a message
// that still needs a reply.
func TestContactsReopenResolvedRoomOnNewReply(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()
	repo := srv.projectStudioRepo

	roomID := db.GenerateUUID()
	now := time.Now().UTC().Add(-time.Hour)
	if err := repo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Resolved conversation", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	answer := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorName: "Cuan", Content: "Pekerjaan selesai.", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateMessage(ctx, answer); err != nil {
		t.Fatal(err)
	}
	resolvedAt := now.Add(time.Minute)
	if err := repo.SetRoomResolved(ctx, roomID, &resolvedAt); err != nil {
		t.Fatal(err)
	}

	readContacts := func() (ChatContact, bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/chat/contacts?view=list", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("contacts request failed: %d %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		for _, contact := range resp.Contacts {
			if contact.ConversationID == roomID || contact.ID == roomID {
				return contact, true
			}
		}
		return ChatContact{}, false
	}

	if contact, ok := readContacts(); !ok || !contact.Resolved {
		t.Fatalf("expected the room to be done after resolving, got %+v (found=%v)", contact, ok)
	}

	// The customer replies after the conversation was resolved.
	reply := &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "user", AuthorName: "Customer", Content: "Masih ada pertanyaan lanjutan.", CreatedAt: resolvedAt.Add(time.Minute), UpdatedAt: resolvedAt.Add(time.Minute)}
	if err := repo.CreateMessage(ctx, reply); err != nil {
		t.Fatal(err)
	}

	contact, ok := readContacts()
	if !ok {
		t.Fatal("conversation disappeared from contacts")
	}
	if contact.Resolved {
		t.Fatal("a new customer reply must reopen the conversation instead of staying in Done")
	}
}

// The contacts observer skips internal review notices when it reports
// observed_at, but the resolver compares against every message. A room whose
// newest messages are internal must still be resolvable, while a visible newer
// message must still block.
func TestAdvanceObservedPastInternalNotices(t *testing.T) {
	roomID := db.GenerateUUID()
	observed := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	messages := []db.ProjectMessage{
		{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorID: "agent_cuan", Content: "Pekerjaan selesai.", CreatedAt: observed},
		{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "Review the result for [X]", CreatedAt: observed.Add(time.Minute)},
		{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "agent", AuthorID: "agent_cuan", Content: "CUAN_MESSAGE_V1\n{\"text\":\"Files from this work session\"}", CreatedAt: observed.Add(2 * time.Minute)},
	}
	got, err := advanceObservedPastInternalNotices(messages, roomID, observed)
	if err != nil {
		t.Fatalf("internal notices must not block resolution: %v", err)
	}
	if !got.Equal(observed.Add(2 * time.Minute)) {
		t.Fatalf("observed time must advance past internal notices, got %v", got)
	}

	visible := append(append([]db.ProjectMessage{}, messages...), db.ProjectMessage{ID: db.GenerateUUID(), RoomID: roomID, AuthorType: "user", AuthorID: "customer", Content: "Masih ada masalah", CreatedAt: observed.Add(3 * time.Minute)})
	if _, err := advanceObservedPastInternalNotices(visible, roomID, observed); err == nil {
		t.Fatal("a visible newer message must still block resolution")
	}
}

func TestContactsReopenCompletedTaskRoomOnFeedback(t *testing.T) {
	srv, token := setupTestChatServer(t)
	ctx := context.Background()
	repo := srv.projectStudioRepo
	taskStore := srv.taskSvc.Store()

	roomID := db.GenerateUUID()
	now := time.Now().UTC().Add(-time.Hour)
	if err := repo.CreateRoom(ctx, &db.ProjectRoom{
		ID:        roomID,
		ProjectID: "default",
		Topic:     "agent-topic:agent_cuan:" + roomID,
		Title:     "Redesign Hover Navbar",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	userInitial := &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Perbaiki hover navbar",
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := repo.CreateMessage(ctx, userInitial); err != nil {
		t.Fatal(err)
	}

	taskDoneAt := now.Add(5 * time.Minute)
	if err := taskStore.CreateTask(ctx, &task.Task{
		ID:           "task-done-1",
		ProjectID:    "default",
		SourceRoomID: roomID,
		Title:        "Redesign Hover Navbar",
		Status:       task.TaskStatusDone,
		CreatedAt:    now.Add(time.Minute),
		UpdatedAt:    taskDoneAt,
	}); err != nil {
		t.Fatal(err)
	}
	// Agent posts closing summary after task finishes; room must stay in Done.
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "@cuan",
		Content:    "Pekerjaan telah selesai dan diverifikasi.",
		CreatedAt:  taskDoneAt.Add(time.Second),
		UpdatedAt:  taskDoneAt.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	readTabContacts := func(tab string) (ChatContact, bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/chat/contacts?view=list&tab="+tab, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("contacts request failed: %d %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		for _, c := range resp.Contacts {
			if c.ConversationID == roomID {
				return c, true
			}
		}
		return ChatContact{}, false
	}

	if c, ok := readTabContacts("done"); !ok || c.HasFollowupActivity {
		t.Fatalf("expected completed task room without feedback to stay in done, got found=%v contact=%+v", ok, c)
	}

	// Even after the room is resolved (auto-resolved or closed by owner),
	// new user feedback must reopen it and move it back to discussion.
	resolvedAt := taskDoneAt.Add(time.Minute)
	if err := repo.SetRoomResolved(ctx, roomID, &resolvedAt); err != nil {
		t.Fatal(err)
	}
	if c, ok := readTabContacts("done"); !ok || !c.Resolved {
		t.Fatalf("expected resolved completed task room to stay in done before feedback, got found=%v contact=%+v", ok, c)
	}

	// Owner sends follow-up feedback after the task completed.
	feedbackAt := taskDoneAt.Add(2 * time.Minute)
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "user",
		AuthorID:   "operator_user",
		AuthorName: "Owner",
		Content:    "Ikonnya masih kurang kontras saat hover",
		CreatedAt:  feedbackAt,
		UpdatedAt:  feedbackAt,
	}); err != nil {
		t.Fatal(err)
	}

	if _, ok := readTabContacts("done"); ok {
		t.Fatal("room with new user feedback after task completion must leave Done")
	}
	if c, ok := readTabContacts("discussion"); !ok || !c.HasFollowupActivity {
		t.Fatalf("expected reopened room in discussion with has_followup_activity=true, got found=%v contact=%+v", ok, c)
	}
	// Legacy tab=working and tab=active aliases must resolve to Aktif (discussion).
	if c, ok := readTabContacts("working"); !ok || c.ConversationID != roomID || c.WorkflowStatus != "discussion" {
		t.Fatalf("expected legacy tab=working to include active room with workflow_status=discussion, got found=%v contact=%+v", ok, c)
	}
	if c, ok := readTabContacts("active"); !ok || c.ConversationID != roomID || c.WorkflowStatus != "discussion" {
		t.Fatalf("expected tab=active to include active room with workflow_status=discussion, got found=%v contact=%+v", ok, c)
	}

	// Coordinator replies with an unapproved cuan-approval proposal.
	proposalAt := feedbackAt.Add(30 * time.Second)
	if err := repo.CreateMessage(ctx, &db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     roomID,
		AuthorType: "agent",
		AuthorID:   "agent_cuan",
		AuthorName: "@cuan",
		Content:    "Saya usulkan penebalan ikon.\n```cuan-approval\n{\"title\":\"Tebalkan ikon hover\",\"description\":\"Pertebal stroke ikon navbar saat hover.\",\"project_id\":\"default\"}\n```",
		CreatedAt:  proposalAt,
		UpdatedAt:  proposalAt,
	}); err != nil {
		t.Fatal(err)
	}

	if _, ok := readTabContacts("done"); ok {
		t.Fatal("room with unapproved follow-up proposal must stay out of Done")
	}
	if c, ok := readTabContacts("discussion"); !ok || !c.HasFollowupActivity {
		t.Fatalf("expected room with pending proposal in discussion, got found=%v contact=%+v", ok, c)
	}

	// Completing a new follow-up task returns the room to Done.
	followupDoneAt := proposalAt.Add(5 * time.Minute)
	if err := taskStore.CreateTask(ctx, &task.Task{
		ID:           "task-done-2",
		ProjectID:    "default",
		SourceRoomID: roomID,
		Title:        "Tebalkan ikon hover",
		Status:       task.TaskStatusDone,
		CreatedAt:    proposalAt.Add(time.Minute),
		UpdatedAt:    followupDoneAt,
	}); err != nil {
		t.Fatal(err)
	}
	srv.invalidateTaskCounts()

	if c, ok := readTabContacts("done"); !ok || c.HasFollowupActivity {
		t.Fatalf("expected room to return to done after follow-up task completed, got found=%v contact=%+v", ok, c)
	}
}
