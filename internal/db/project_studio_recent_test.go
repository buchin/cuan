package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestSQLProjectStudioRecentMessagesByRoomID(t *testing.T) {
	ctx := context.Background()
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.ExecContext(ctx, `CREATE TABLE project_messages (
		id TEXT PRIMARY KEY,
		room_id TEXT NOT NULL,
		author_type TEXT NOT NULL,
		author_id TEXT NOT NULL DEFAULT '',
		author_name TEXT NOT NULL DEFAULT '',
		actor_type TEXT NOT NULL DEFAULT '',
		actor_handle TEXT NOT NULL DEFAULT '',
		source_task_id TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL,
		prompt_choices TEXT,
		reply_to_id TEXT,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `CREATE INDEX idx_project_messages_room_created_at_id ON project_messages(room_id, created_at DESC, id DESC)`); err != nil {
		t.Fatal(err)
	}

	roomID := GenerateUUID()
	otherRoomID := GenerateUUID()
	tiedAt := time.Date(2026, time.December, 24, 0, 0, 0, 0, time.UTC)
	rows := []ProjectMessage{
		{ID: "00000000-0000-4000-8000-000000000003", RoomID: roomID, AuthorType: "user", Content: "third", CreatedAt: tiedAt},
		{ID: "00000000-0000-4000-8000-000000000001", RoomID: roomID, AuthorType: "user", Content: "first", CreatedAt: tiedAt},
		{ID: "00000000-0000-4000-8000-000000000002", RoomID: roomID, AuthorType: "user", Content: "second", CreatedAt: tiedAt},
		{ID: "00000000-0000-4000-8000-000000000004", RoomID: roomID, AuthorType: "user", Content: "older", CreatedAt: tiedAt.Add(-time.Second)},
		{ID: "00000000-0000-4000-8000-000000000005", RoomID: otherRoomID, AuthorType: "user", Content: "other room", CreatedAt: tiedAt.Add(time.Second)},
	}
	for _, message := range rows {
		if _, err := database.ExecContext(ctx, `INSERT INTO project_messages(id,room_id,author_type,content,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$5)`, message.ID, message.RoomID, message.AuthorType, message.Content, message.CreatedAt); err != nil {
			t.Fatal(err)
		}
	}

	repo := NewSQLProjectStudioRepository(database)
	recent, err := repo.ListRecentMessagesByRoomID(ctx, roomID, 2)
	if err != nil || len(recent) != 2 || recent[0].ID != rows[2].ID || recent[1].ID != rows[0].ID {
		t.Fatalf("recent SQL messages must be bounded to the room and stable for tied timestamps: messages=%+v err=%v", recent, err)
	}
	empty, err := repo.ListRecentMessagesByRoomID(ctx, GenerateUUID(), 5)
	if err != nil || len(empty) != 0 {
		t.Fatalf("room without messages should return an empty list: messages=%+v err=%v", empty, err)
	}
	if empty, err := repo.ListRecentMessagesByRoomID(ctx, roomID, 0); err != nil || len(empty) != 0 {
		t.Fatalf("non-positive limit should return an empty list: messages=%+v err=%v", empty, err)
	}
	if _, err := repo.ListRecentMessagesByRoomID(ctx, "invalid-room-id", 1); err == nil {
		t.Fatal("invalid room ID must be rejected")
	}
}
