package db

import (
	"context"
	"testing"
	"time"
)

func TestClaimInboxRequestSeparatesReviewFromChatLane(t *testing.T) {
	ctx := context.Background()
	r := NewMemoryProjectStudioRepository()
	room := "room-lane-isolation"
	now := time.Now().UTC()

	// Seed a running background task-review request in the room.
	review1 := InboxRequest{
		RoomID:      room,
		RequestID:   "req-review-1",
		PayloadHash: "task-review:att_1",
		MessageID:   "msg-review-1",
		State:       "queued",
		CreatedAt:   now,
	}
	review2 := InboxRequest{
		RoomID:      room,
		RequestID:   "req-review-2",
		PayloadHash: "task-review:att_2",
		MessageID:   "msg-review-2",
		State:       "queued",
		CreatedAt:   now.Add(time.Second),
	}
	chat1 := InboxRequest{
		RoomID:      room,
		RequestID:   "req-chat-1",
		PayloadHash: "chat-hash-1",
		MessageID:   "msg-chat-1",
		State:       "queued",
		CreatedAt:   now.Add(2 * time.Second),
	}
	chat2 := InboxRequest{
		RoomID:      room,
		RequestID:   "req-chat-2",
		PayloadHash: "chat-hash-2",
		MessageID:   "msg-chat-2",
		State:       "queued",
		CreatedAt:   now.Add(3 * time.Second),
	}
	r.requests[room+review1.RequestID] = review1
	r.requests[room+review2.RequestID] = review2
	r.requests[room+chat1.RequestID] = chat1
	r.requests[room+chat2.RequestID] = chat2

	// Claim first review -> succeeds.
	if _, ok, err := r.ClaimInboxRequest(ctx, room, review1.RequestID); err != nil || !ok {
		t.Fatalf("expected review1 to claim, ok=%v err=%v", ok, err)
	}
	// Second review must wait behind review1 (FIFO within review lane).
	if _, ok, err := r.ClaimInboxRequest(ctx, room, review2.RequestID); err != nil || ok {
		t.Fatalf("expected review2 to stay queued behind review1, ok=%v err=%v", ok, err)
	}
	// Ordinary chat1 MUST NOT be blocked by running review1.
	if _, ok, err := r.ClaimInboxRequest(ctx, room, chat1.RequestID); err != nil || !ok {
		t.Fatalf("expected chat1 to claim concurrently with running review1, ok=%v err=%v", ok, err)
	}
	// Ordinary chat2 MUST wait behind chat1 (FIFO within chat lane).
	if _, ok, err := r.ClaimInboxRequest(ctx, room, chat2.RequestID); err != nil || ok {
		t.Fatalf("expected chat2 to stay queued behind chat1, ok=%v err=%v", ok, err)
	}
}
