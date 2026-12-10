package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/db"
)

func TestContactListCompactEnvelopePreservesContentSearchAndCounts(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Compact list fixture", Topic: "agent-topic:agent_lifecycle", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat("Useful update with Unicode: selesai ✓. ", 2000) + "UniqueTailNeedle"
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "agent", AuthorID: "agent_lifecycle", AuthorName: "@lifecycle", Content: content, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	legacy := call("GET", "/api/v1/chat/contacts", "")
	compact := call("GET", "/api/v1/chat/contacts?view=list", "")
	if legacy.Code != 200 || compact.Code != 200 {
		t.Fatalf("list failed: legacy%d compact%d", legacy.Code, compact.Code)
	}
	var oldBody, newBody map[string]json.RawMessage
	if err := json.Unmarshal(legacy.Body.Bytes(), &oldBody); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(compact.Body.Bytes(), &newBody); err != nil {
		t.Fatal(err)
	}
	if _, ok := newBody["conversations"]; ok {
		t.Fatal("compact view retained duplicate array")
	}
	if !bytes.Equal(oldBody["contacts"], newBody["contacts"]) || !bytes.Equal(oldBody["total"], newBody["total"]) || !bytes.Equal(oldBody["contacts"], oldBody["conversations"]) {
		t.Fatal("envelope changed data/counts or legacy alias")
	}
	if compact.Body.Len()*10 > legacy.Body.Len()*6 {
		t.Fatalf("duplicate payload not removed: %d versus %d", compact.Body.Len(), legacy.Body.Len())
	}
	search := call("GET", "/api/v1/chat/contacts?view=list&q="+url.QueryEscape("UniqueTailNeedle"), "")
	if search.Code != 200 {
		t.Fatal(search.Code)
	}
	var response struct {
		Contacts []ChatContact `json:"contacts"`
	}
	if err := json.Unmarshal(search.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	// Search runs over the full stored content, while the list preview stays a
	// compact 180-rune attachment preview (payload optimization). The match
	// itself is proven by the snippet/message id, not by an untruncated preview.
	if len(response.Contacts) != 1 || response.Contacts[0].LastMessage != attachmentPreview(content) || response.Contacts[0].UnreadCount != 1 || !strings.Contains(response.Contacts[0].SearchSnippet, "UniqueTailNeedle") || response.Contacts[0].SearchMessageID == "" {
		t.Fatal("full content search/unread semantics lost")
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room)
	if err != nil || len(messages) != 1 || messages[0].Content != content {
		t.Fatal("stored message changed", err)
	}
}

func TestInboxCoordinationInputsDoNotBecomePreviewsOrUnreadMessages(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	room := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: room, ProjectID: "default", Title: "Visible conversation", Topic: "agent-topic:agent_lifecycle", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	real := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "agent", AuthorID: "agent_lifecycle", Content: "Saya sedang memeriksa hasilnya.", CreatedAt: now, UpdatedAt: now}
	internal := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "system", AuthorID: "cuan_work_review", Content: "INTERNAL_REVIEW_NEEDLE: review detailed task instructions", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)}
	for _, m := range []*db.ProjectMessage{&real, &internal} {
		if err := s.projectStudioRepo.CreateMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	get := func() ChatContact {
		t.Helper()
		w := call("GET", "/api/v1/chat/contacts?view=list", "")
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		var response struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		for _, c := range response.Contacts {
			if c.ConversationID == room {
				return c
			}
		}
		t.Fatal("conversation missing")
		return ChatContact{}
	}
	first := get()
	if first.LastMessage != real.Content || first.UnreadCount != 1 || !first.LastMessageAt.Equal(real.CreatedAt) {
		t.Fatalf("internal job leaked into preview/count/time: %+v", first)
	}
	search := call("GET", "/api/v1/chat/contacts?view=list&q=INTERNAL_REVIEW_NEEDLE", "")
	var results struct {
		Contacts []ChatContact `json:"contacts"`
	}
	if err := json.Unmarshal(search.Body.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	if len(results.Contacts) != 0 {
		t.Fatal("internal instructions leaked through search")
	}
	issue := db.ProjectMessage{ID: db.GenerateUUID(), RoomID: room, AuthorType: "system", AuthorID: "cuan_assistant", Content: "Koneksi GitHub belum tersedia.", CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second)}
	if err := s.projectStudioRepo.CreateMessage(ctx, &issue); err != nil {
		t.Fatal(err)
	}
	after := get()
	if after.LastMessage != issue.Content || after.UnreadCount != 2 {
		t.Fatal("actual issue notification was hidden", after)
	}
	stored, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, room)
	if err != nil || len(stored) != 3 || stored[1].Content != internal.Content {
		t.Fatal("history was rewritten", err)
	}
	quoted := real
	quoted.AuthorType = "user"
	quoted.AuthorID = "cuan_work_review"
	if internalInboxReviewInput(quoted) {
		t.Fatal("user text mistaken for coordinator input")
	}
}

func TestResolvedConversationZeroesUnreadCount(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	room := db.GenerateUUID()
	resolvedAt := now.Add(time.Minute)
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID:         room,
		ProjectID:  "default",
		Title:      "Resolved room with unread messages",
		Topic:      "agent-topic:agent_lifecycle",
		ResolvedAt: &resolvedAt,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatal(err)
	}
	msg := db.ProjectMessage{
		ID:         db.GenerateUUID(),
		RoomID:     room,
		AuthorType: "user",
		AuthorID:   "user_1",
		Content:    "Hello before resolve",
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.projectStudioRepo.CreateMessage(ctx, &msg); err != nil {
		t.Fatal(err)
	}

	w := call("GET", "/api/v1/chat/contacts?view=list", "")
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var response struct {
		Contacts []ChatContact `json:"contacts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	var found *ChatContact
	for i := range response.Contacts {
		if response.Contacts[i].ConversationID == room {
			found = &response.Contacts[i]
			break
		}
	}
	if found == nil {
		t.Fatal("conversation not found in contacts")
	}
	if !found.Resolved {
		t.Fatalf("expected contact to be resolved, got %+v", found)
	}
	if found.UnreadCount != 0 {
		t.Fatalf("expected unread count to be 0 for resolved conversation, got %d", found.UnreadCount)
	}
}

// The coordinator must find a done room by its subject/content without the PO
// supplying a room ID or link, including when the matching message is older
// than the five-message preview window.
func TestContactListSearchFindsOlderMessageWithDoneStatusAndRelatedTask(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	room := db.GenerateUUID()
	resolvedAt := now.Add(30 * time.Second)
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID: room, ProjectID: "default", Title: "Tebar MCP distribution follow-up",
		Topic: "agent-topic:agent_lifecycle", ResolvedAt: &resolvedAt, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	needleMessageID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: needleMessageID, RoomID: room, AuthorType: "user", AuthorID: "owner_1",
		Content: "Selesaikan integrasi Tebar MCP dan laporkan hasilnya.", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID: db.GenerateUUID(), RoomID: room, AuthorType: "agent", AuthorID: "agent_lifecycle",
			Content: "Pembaruan lanjutan tanpa kata kunci pencarian.", CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	taskID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateTask(ctx, &db.ProjectTask{
		ID: taskID, ProjectID: "default", RoomID: &room, Title: "Integrasikan Tebar MCP",
		Status: "done", Priority: "normal", CreatedAt: now, UpdatedAt: now.Add(20 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	get := func(path string) []ChatContact {
		t.Helper()
		w := call("GET", path, "")
		if w.Code != 200 {
			t.Fatalf("GET %s failed: %d %s", path, w.Code, w.Body.String())
		}
		var response struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Contacts
	}

	doneHits := get("/api/v1/chat/contacts?view=list&q=Tebar+MCP&status=done")
	if len(doneHits) != 1 {
		t.Fatalf("expected the done Tebar room exactly once, got %+v", doneHits)
	}
	hit := doneHits[0]
	if hit.ConversationID != room || hit.WorkflowStatus != "done" || !strings.Contains(hit.SearchSnippet, "Tebar MCP") || hit.SearchMessageID != needleMessageID {
		t.Fatalf("done search hit lost room/status/snippet/message: %+v", hit)
	}
	if len(hit.RelatedTasks) != 1 || hit.RelatedTasks[0].ID != taskID || hit.RelatedTasks[0].Title != "Integrasikan Tebar MCP" || hit.RelatedTasks[0].Status != "done" || hit.RelatedTasks[0].SourceRoomID != room {
		t.Fatalf("done search hit missing related task: %+v", hit.RelatedTasks)
	}

	if hits := get("/api/v1/chat/contacts?view=list&q=Tebar+MCP&status=working"); len(hits) != 0 {
		t.Fatalf("done room leaked into working filter: %+v", hits)
	}
	if hits := get("/api/v1/chat/contacts?view=list&q=Tebar+MCP&status=all"); len(hits) != 1 {
		t.Fatalf("status=all should include the done room: %+v", hits)
	}
	if hits := get("/api/v1/chat/contacts?view=list&q=needle-yang-tidak-ada&status=done"); len(hits) != 0 {
		t.Fatalf("no-match search must honestly return zero hits: %+v", hits)
	}
}

// A content-only match in an older done room must not disappear just because
// more than 1000 newer messages in other rooms contain the same common term.
// The per-room candidate bound keeps the older room discoverable.
func TestContactListContentSearchFindsOlderRoomBeyondGlobalNewestCap(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const term = "gelombangdistribusi"
	targetRoom := db.GenerateUUID()
	resolvedAt := now.Add(30 * time.Second)
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID: targetRoom, ProjectID: "default", Title: "Percakapan lama yang selesai",
		Topic: "agent-topic:agent_lifecycle", ResolvedAt: &resolvedAt, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	needleMessageID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: needleMessageID, RoomID: targetRoom, AuthorType: "user", AuthorID: "owner_1",
		Content: "Selesaikan jalur " + term + " untuk rilis ini.", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID: db.GenerateUUID(), RoomID: targetRoom, AuthorType: "agent", AuthorID: "agent_lifecycle",
			Content: "Pembaruan lanjutan tanpa kata kunci.", CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	taskID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateTask(ctx, &db.ProjectTask{
		ID: taskID, ProjectID: "default", RoomID: &targetRoom, Title: "Selesaikan jalur lama",
		Status: "done", Priority: "normal", CreatedAt: now, UpdatedAt: now.Add(20 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	fillerRoom := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID: fillerRoom, ProjectID: "default", Title: "Ruang bising terbaru",
		Topic: "agent-topic:agent_lifecycle", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1100; i++ {
		at := now.Add(time.Duration(i+60) * time.Second)
		if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
			ID: db.GenerateUUID(), RoomID: fillerRoom, AuthorType: "agent", AuthorID: "agent_lifecycle",
			Content: "Pesan terbaru tentang " + term + ".", CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}

	get := func(path string) []ChatContact {
		t.Helper()
		w := call("GET", path, "")
		if w.Code != 200 {
			t.Fatalf("GET %s failed: %d %s", path, w.Code, w.Body.String())
		}
		var response struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Contacts
	}
	findTarget := func(contacts []ChatContact) *ChatContact {
		for i := range contacts {
			if contacts[i].ConversationID == targetRoom {
				return &contacts[i]
			}
		}
		return nil
	}

	doneHits := get("/api/v1/chat/contacts?view=list&q=" + term + "&status=done")
	hit := findTarget(doneHits)
	if hit == nil {
		t.Fatalf("older done room lost behind newer filler matches: %+v", doneHits)
	}
	if hit.WorkflowStatus != "done" || hit.SearchMessageID != needleMessageID || !strings.Contains(hit.SearchSnippet, term) {
		t.Fatalf("older room hit lost status/snippet/message: %+v", hit)
	}
	if len(hit.RelatedTasks) != 1 || hit.RelatedTasks[0].ID != taskID || hit.RelatedTasks[0].Status != "done" || hit.RelatedTasks[0].SourceRoomID != targetRoom {
		t.Fatalf("older room hit missing related task: %+v", hit.RelatedTasks)
	}
	if allHit := findTarget(get("/api/v1/chat/contacts?view=list&q=" + term + "&status=all")); allHit == nil {
		t.Fatal("older room missing from status=all search")
	}
}

// Internal review inputs and transient system notices are hidden from the
// inbox, so they must not consume the per-room search candidates either:
// six newer hidden matches of each kind in the same room must not crowd out
// the room's older visible match.
func TestContactListContentSearchFindsVisibleMatchBehindNewerHiddenMatches(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const term = "sampulikambinginternal"
	const internalOnlyTerm = "hanyadiinternalreviewxyz"
	room := db.GenerateUUID()
	resolvedAt := now.Add(90 * time.Second)
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{
		ID: room, ProjectID: "default", Title: "Percakapan selesai dengan jejak internal",
		Topic: "agent-topic:agent_lifecycle", ResolvedAt: &resolvedAt, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	needleMessageID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: needleMessageID, RoomID: room, AuthorType: "user", AuthorID: "owner_1",
		Content: "Tolong selesaikan jalur " + term + " sampai tuntas.", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	second := now
	add := func(msg db.ProjectMessage) {
		t.Helper()
		second = second.Add(time.Second)
		msg.CreatedAt = second
		msg.UpdatedAt = second
		if err := s.projectStudioRepo.CreateMessage(ctx, &msg); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		add(db.ProjectMessage{
			ID: db.GenerateUUID(), RoomID: room, AuthorType: "system", AuthorID: "cuan_work_review",
			Content: "Internal review input about " + term + " and " + internalOnlyTerm + ".",
		})
	}
	for i := 0; i < 6; i++ {
		add(db.ProjectMessage{
			ID: db.GenerateUUID(), RoomID: room, AuthorType: "system", AuthorID: "system_status",
			Content: "Sistem baru saja diperbarui. Catatan tentang " + term + ".",
		})
	}
	taskID := db.GenerateUUID()
	if err := s.projectStudioRepo.CreateTask(ctx, &db.ProjectTask{
		ID: taskID, ProjectID: "default", RoomID: &room, Title: "Selesaikan jalur lama",
		Status: "done", Priority: "normal", CreatedAt: now, UpdatedAt: now.Add(20 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	get := func(path string) []ChatContact {
		t.Helper()
		w := call("GET", path, "")
		if w.Code != 200 {
			t.Fatalf("GET %s failed: %d %s", path, w.Code, w.Body.String())
		}
		var response struct {
			Contacts []ChatContact `json:"contacts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Contacts
	}
	findRoom := func(contacts []ChatContact) *ChatContact {
		for i := range contacts {
			if contacts[i].ConversationID == room {
				return &contacts[i]
			}
		}
		return nil
	}

	hit := findRoom(get("/api/v1/chat/contacts?view=list&q=" + term + "&status=done"))
	if hit == nil {
		t.Fatal("visible older match lost behind newer hidden matches in the same room")
	}
	if hit.WorkflowStatus != "done" || hit.SearchMessageID != needleMessageID || !strings.Contains(hit.SearchSnippet, term) {
		t.Fatalf("hit lost status/snippet/message: %+v", hit)
	}
	if len(hit.RelatedTasks) != 1 || hit.RelatedTasks[0].ID != taskID || hit.RelatedTasks[0].Status != "done" || hit.RelatedTasks[0].SourceRoomID != room {
		t.Fatalf("hit missing related task: %+v", hit.RelatedTasks)
	}
	if allHit := findRoom(get("/api/v1/chat/contacts?view=list&q=" + term + "&status=all")); allHit == nil || allHit.SearchMessageID != needleMessageID {
		t.Fatal("visible match missing from status=all search")
	}
	if hits := get("/api/v1/chat/contacts?view=list&q=" + internalOnlyTerm + "&status=all"); len(hits) != 0 {
		t.Fatalf("internal-only term must honestly return zero hits: %+v", hits)
	}
	if hits := get("/api/v1/chat/contacts?view=list&q=needle-yang-tidak-ada-sama-sekali&status=done"); len(hits) != 0 {
		t.Fatalf("no-match search must honestly return zero hits: %+v", hits)
	}
}
