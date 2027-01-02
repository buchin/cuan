package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConversationResolutionPreservesHistoryAndReopensOnNewMessage(t *testing.T) {
	ctx := context.Background()
	repo := NewMemoryProjectStudioRepository()
	room := &ProjectRoom{ProjectID: "project", Title: "Customer request"}
	if err := repo.CreateRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC().Add(-time.Minute)
	first := &ProjectMessage{RoomID: room.ID, AuthorType: "user", Content: "Keep my history", CreatedAt: before}
	if err := repo.CreateMessage(ctx, first); err != nil {
		t.Fatal(err)
	}
	cutoff := before.Add(time.Second)
	if err := repo.SetRoomResolved(ctx, room.ID, &cutoff); err != nil {
		t.Fatal(err)
	}
	saved, _ := repo.GetRoomByID(ctx, room.ID)
	if !saved.IsResolved(first.CreatedAt) || !saved.UpdatedAt.Equal(room.UpdatedAt) {
		t.Fatal("resolution changed ordering or was not saved")
	}
	// Returned values cannot mutate shared resolution state.
	*saved.ResolvedAt = before.Add(-time.Hour)
	saved, _ = repo.GetRoomByID(ctx, room.ID)
	if !saved.IsResolved(first.CreatedAt) {
		t.Fatal("resolution pointer escaped repository")
	}
	second := &ProjectMessage{RoomID: room.ID, AuthorType: "user", Content: "Additional scope", CreatedAt: cutoff.Add(time.Second)}
	if err := repo.CreateMessage(ctx, second); err != nil {
		t.Fatal(err)
	}
	if saved.IsResolved(second.CreatedAt) {
		t.Fatal("new message did not reopen conversation")
	}
	if err := repo.SetRoomResolved(ctx, room.ID, &cutoff); !errors.Is(err, ErrConversationChanged) {
		t.Fatal("stale resolution accepted", err)
	}
	messages, err := repo.ListMessagesByRoomID(ctx, room.ID)
	if err != nil || len(messages) != 2 {
		t.Fatal("resolution lost history", err)
	}
	if err := repo.SetRoomResolved(ctx, room.ID, nil); err != nil {
		t.Fatal(err)
	}
	saved, _ = repo.GetRoomByID(ctx, room.ID)
	if saved.ResolvedAt != nil || saved.IsResolved(second.CreatedAt) {
		t.Fatal("explicit reopening failed")
	}
	resolvedAt := second.CreatedAt.Add(time.Second)
	for _, internal := range []*ProjectMessage{
		{RoomID: room.ID, AuthorType: "system", AuthorID: "cuan_secret_resume", Content: "resume", CreatedAt: resolvedAt.Add(time.Second)},
		{RoomID: room.ID, AuthorType: "system", AuthorID: "cuan_auto_continue", Content: "step", CreatedAt: resolvedAt.Add(2 * time.Second)},
		{RoomID: room.ID, AuthorType: "system", AuthorID: "cuan_auto_delegation", Content: "phase", CreatedAt: resolvedAt.Add(3 * time.Second)},
		{RoomID: room.ID, AuthorType: "system", AuthorID: "cuan_mcp", Content: "MCP form response accepted.\n```cuan-mcp-input-receipt\n{}\n```", CreatedAt: resolvedAt.Add(4 * time.Second)},
	} {
		if err := repo.CreateMessage(ctx, internal); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.SetRoomResolved(ctx, room.ID, &resolvedAt); err != nil {
		t.Fatalf("internal system handoffs must not block room resolution: %v", err)
	}
}
