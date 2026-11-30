package server

import (
	"context"

	"github.com/buchin/cuan/internal/db"
)

// inboxRoomID reads the room this turn belongs to from the request trace. The
// trace is set once when an Inbox request starts, so every nested step of the
// same turn shares it.
func inboxRoomID(ctx context.Context) string {
	trace, _ := ctx.Value(inboxRequestTraceKey{}).(inboxRequestTrace)
	return trace.RoomID
}

// inboxRoomBrain returns the brain that answered this room's previous turn.
// Continuity is a preference, never a guarantee: a missing record, a repository
// without the capability, or a read error simply means the turn ranks the pool
// normally rather than failing the reply over bookkeeping.
func (s *Server) inboxRoomBrain(ctx context.Context, owner string) (db.InboxRoomBrain, bool) {
	roomID := inboxRoomID(ctx)
	if roomID == "" || s.projectStudioRepo == nil {
		return db.InboxRoomBrain{}, false
	}
	repo, ok := s.projectStudioRepo.(db.InboxRoomBrainRepository)
	if !ok {
		return db.InboxRoomBrain{}, false
	}
	brain, found, err := repo.GetInboxRoomBrain(ctx, roomID)
	if err != nil || !found {
		return db.InboxRoomBrain{}, false
	}
	// A room id belongs to one owner. A record written under another owner must
	// not steer this turn, or a reused room id could pin one owner's question to
	// another owner's brain.
	if brain.OwnerID != "" && owner != "" && brain.OwnerID != owner {
		return db.InboxRoomBrain{}, false
	}
	return brain, true
}

// rememberInboxRoomBrain records the brain that just answered, so the next turn
// in this room continues on it. A failure to save only costs continuity; the
// reply itself is already complete and must never be reported as failed for it.
func (s *Server) rememberInboxRoomBrain(ctx context.Context, owner string, route inboxAccountRoute) {
	roomID := inboxRoomID(ctx)
	if roomID == "" || route.accountID == "" || s.projectStudioRepo == nil {
		return
	}
	repo, ok := s.projectStudioRepo.(db.InboxRoomBrainRepository)
	if !ok {
		return
	}
	_ = repo.SaveInboxRoomBrain(ctx, db.InboxRoomBrain{
		RoomID:    roomID,
		OwnerID:   owner,
		AccountID: route.accountID,
		Provider:  route.provider,
		Model:     route.model,
	})
}
