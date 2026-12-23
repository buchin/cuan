package db

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestMemoryProjectStudioMessagePageVisibilityAndCursor(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryProjectStudioRepository()
	roomID := GenerateUUID()
	if err := repo.CreateRoom(ctx, &ProjectRoom{ID: roomID, ProjectID: "default", Title: "Paging"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	fileSourceID := GenerateUUID()
	fileID := GenerateUUID()
	messages := []ProjectMessage{
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "user", Content: "visible one", CreatedAt: now.Add(time.Second)},
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "system", AuthorID: "cuan_work_review", Content: "hidden review", CreatedAt: now.Add(2 * time.Second)},
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "user", Content: "visible two", CreatedAt: now.Add(3 * time.Second)},
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "system", Content: "Sistem baru saja diperbarui. hidden notice", CreatedAt: now.Add(4 * time.Second)},
		{ID: fileID, RoomID: roomID, AuthorType: "agent", Content: "Files from this work session\n{\"text\":\"Files from this work session\"}", ReplyToID: &fileSourceID, CreatedAt: now.Add(5 * time.Second)},
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "user", Content: "visible three", CreatedAt: now.Add(6 * time.Second)},
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "user", Content: "visible four", CreatedAt: now.Add(7 * time.Second)},
	}
	for i := range messages {
		if err := repo.CreateMessage(ctx, &messages[i]); err != nil {
			t.Fatal(err)
		}
	}
	include := map[string]string{fileID: fileSourceID}
	page, visibleBefore, hasMore, err := repo.ListVisibleMessagesByRoomIDPage(ctx, roomID, 3, "", include)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 3 || visibleBefore != 5 || !hasMore {
		t.Fatalf("latest page len=%d visibleBefore=%d hasMore=%v", len(page), visibleBefore, hasMore)
	}
	if page[0].ID != fileID || page[1].Content != "visible three" || page[2].Content != "visible four" {
		t.Fatalf("latest page did not preserve chronological visible messages: %+v", page)
	}
	older, olderBefore, olderHasMore, err := repo.ListVisibleMessagesByRoomIDPage(ctx, roomID, 3, fileID, include)
	if err != nil {
		t.Fatal(err)
	}
	if len(older) != 2 || olderBefore != 2 || olderHasMore || older[0].Content != "visible one" || older[1].Content != "visible two" {
		t.Fatalf("older page=%+v visibleBefore=%d hasMore=%v", older, olderBefore, olderHasMore)
	}
}

func TestMemoryProjectStudioMessageStateCandidatesAreBoundedToPageReceipts(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryProjectStudioRepository()
	roomID := GenerateUUID()
	targetID := GenerateUUID()
	replyID := GenerateUUID()
	otherID := GenerateUUID()
	seed := []ProjectMessage{
		{ID: targetID, RoomID: roomID, AuthorType: "agent", Content: "form"},
		{ID: replyID, RoomID: roomID, AuthorType: "system", Content: "submitted", ReplyToID: &targetID},
		{ID: otherID, RoomID: roomID, AuthorType: "user", Content: "CUAN_MESSAGE_V1\n{\"approval\":{\"message_id\":\"target\"}}"},
		{ID: GenerateUUID(), RoomID: roomID, AuthorType: "system", Content: "unrelated receipt"},
	}
	for i := range seed {
		if err := repo.CreateMessage(ctx, &seed[i]); err != nil {
			t.Fatal(err)
		}
	}
	candidates, err := repo.ListInboxMessageStateCandidates(ctx, roomID, []string{targetID}, `"approval":`)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("expected approval and receipt candidates, got %+v", candidates)
	}
	ids := map[string]bool{}
	for _, candidate := range candidates {
		ids[candidate.ID] = true
	}
	if !ids[replyID] || !ids[otherID] {
		t.Fatalf("candidate IDs do not match page state: %v", ids)
	}
}

// This requires a disposable PostgreSQL database because it runs the project's
// migrations. The in-memory contract test above always runs in the fast suite.
func TestProjectStudioMessagePagingPostgres(t *testing.T) {
	dsn := os.Getenv("CUAN_CHAT_PAGING_SQL_DSN")
	if dsn == "" {
		t.Skip("dedicated disposable PostgreSQL required")
	}
	if !strings.Contains(dsn, "/cuan_chat_paging_") {
		t.Fatal("dedicated cuan_chat_paging database required")
	}
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	if err := Run(ctx, database, "up"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO projects(id,name,repo_url) VALUES('chat-paging-fixture','Chat Paging','') ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	repo := NewSQLProjectStudioRepository(database)
	roomID := GenerateUUID()
	now := time.Now().UTC()
	if err := repo.CreateRoom(ctx, &ProjectRoom{ID: roomID, ProjectID: "chat-paging-fixture", Title: "Paging", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	var visibleIDs []string
	for i := 1; i <= 8; i++ {
		id := GenerateUUID()
		message := ProjectMessage{ID: id, RoomID: roomID, AuthorType: "user", Content: "visible", CreatedAt: now.Add(time.Duration(i) * time.Second)}
		if i == 6 {
			message.AuthorType = "system"
			message.AuthorID = "cuan_work_review"
			message.Content = "hidden review"
		}
		if err := repo.CreateMessage(ctx, &message); err != nil {
			t.Fatal(err)
		}
		if i != 6 {
			visibleIDs = append(visibleIDs, id)
		}
	}
	page, visibleBefore, hasMore, err := repo.ListVisibleMessagesByRoomIDPage(ctx, roomID, 3, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 3 || visibleBefore != 7 || !hasMore || page[0].ID != visibleIDs[4] || page[2].ID != visibleIDs[6] {
		t.Fatalf("latest SQL page=%+v visibleBefore=%d hasMore=%v", page, visibleBefore, hasMore)
	}
	older, olderBefore, olderHasMore, err := repo.ListVisibleMessagesByRoomIDPage(ctx, roomID, 3, page[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(older) != 3 || olderBefore != 4 || !olderHasMore || older[0].ID != visibleIDs[1] || older[2].ID != visibleIDs[3] {
		t.Fatalf("older SQL page=%+v visibleBefore=%d hasMore=%v", older, olderBefore, olderHasMore)
	}
	recent, err := repo.ListRecentMessagesByRoomID(ctx, roomID, 2)
	if err != nil || len(recent) != 2 || recent[0].ID != visibleIDs[5] || recent[1].ID != visibleIDs[6] {
		t.Fatalf("recent SQL messages=%+v err=%v", recent, err)
	}
}
