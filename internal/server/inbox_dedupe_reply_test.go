package server

import (
	"context"
	"testing"

	"github.com/buchin/cuan/internal/db"
)

// A new owner turn must never be answered by silence. The old rule dropped a
// reply whenever identical text referenced the same task, even though the turn
// it answered was different — which is exactly how production produced a
// completed request with no reply.
func TestDuplicateReplyOnlySuppressedForTheSameTarget(t *testing.T) {
	s, _, _, _, _, _, _ := setupFailoverFixture(t)
	ctx := context.Background()
	roomID := "55555555-5555-4555-8555-555555555555"
	if err := s.projectStudioRepo.CreateRoom(ctx, &db.ProjectRoom{ID: roomID, ProjectID: "default", Title: "Dedupe room"}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	const text = "Hasil kode tersimpan; bukti belum lengkap.\n\n[View work](/tasks/msg_abc)"
	earlierMsg := "22222222-2222-4222-8222-222222222222"
	newMsg := "33333333-3333-4333-8333-333333333333"
	otherMsg := "44444444-4444-4444-8444-444444444444"
	if err := s.projectStudioRepo.CreateMessage(ctx, &db.ProjectMessage{
		ID: "11111111-1111-4111-8111-111111111111", RoomID: roomID,
		AuthorType: "agent", AuthorID: "agent_cuan", AuthorName: "Cuan",
		Content: text, ReplyToID: &earlierMsg,
	}); err != nil {
		t.Fatalf("seed message: %v", err)
	}

	// A different turn: the identical answer must still be delivered.
	if shouldSkipDuplicateInboxReply(ctx, s.projectStudioRepo, roomID, newMsg, text, false) {
		t.Fatal("a reply to a different message must not be suppressed")
	}
	// The same turn repeated (a retry re-rendering one result) stays suppressed.
	if !shouldSkipDuplicateInboxReply(ctx, s.projectStudioRepo, roomID, earlierMsg, text, false) {
		t.Fatal("an identical reply to the same message must stay suppressed")
	}
	// Snapshot reviews re-render one saved result and keep the strict rule.
	if !shouldSkipDuplicateInboxReply(ctx, s.projectStudioRepo, roomID, otherMsg, text, true) {
		t.Fatal("snapshot review dedupe must remain")
	}
}
