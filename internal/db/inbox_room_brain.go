package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// InboxRoomBrain is the brain that answered a room most recently. Cuan records it
// after a successful turn and prefers it on the next one, so a follow-up question
// continues on the brain that saw the previous turn instead of flapping to
// whichever brain currently reports the most quota.
type InboxRoomBrain struct {
	RoomID    string    `json:"room_id"`
	OwnerID   string    `json:"owner_id"`
	AccountID string    `json:"account_id"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	UpdatedAt time.Time `json:"updated_at"`
}

// InboxRoomBrainRepository persists per-room brain continuity. It is optional:
// repositories that do not implement it simply run without stickiness.
type InboxRoomBrainRepository interface {
	GetInboxRoomBrain(ctx context.Context, roomID string) (InboxRoomBrain, bool, error)
	SaveInboxRoomBrain(ctx context.Context, brain InboxRoomBrain) error
}

func (r *SQLProjectStudioRepository) GetInboxRoomBrain(ctx context.Context, roomID string) (InboxRoomBrain, bool, error) {
	if roomID == "" {
		return InboxRoomBrain{}, false, nil
	}
	var brain InboxRoomBrain
	err := r.db.QueryRowContext(ctx, `SELECT room_id,owner_id,account_id,provider,model,updated_at FROM inbox_room_brains WHERE room_id=$1`, roomID).
		Scan(&brain.RoomID, &brain.OwnerID, &brain.AccountID, &brain.Provider, &brain.Model, &brain.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return InboxRoomBrain{}, false, nil
		}
		return InboxRoomBrain{}, false, err
	}
	return brain, true, nil
}

func (r *SQLProjectStudioRepository) SaveInboxRoomBrain(ctx context.Context, brain InboxRoomBrain) error {
	if brain.RoomID == "" || brain.AccountID == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO inbox_room_brains (room_id,owner_id,account_id,provider,model,updated_at)
VALUES ($1,$2,$3,$4,$5,now())
ON CONFLICT (room_id) DO UPDATE SET owner_id=EXCLUDED.owner_id,account_id=EXCLUDED.account_id,provider=EXCLUDED.provider,model=EXCLUDED.model,updated_at=now()`,
		brain.RoomID, brain.OwnerID, brain.AccountID, brain.Provider, brain.Model)
	return err
}

func (r *MemoryProjectStudioRepository) GetInboxRoomBrain(_ context.Context, roomID string) (InboxRoomBrain, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	brain, ok := r.brains[roomID]
	return brain, ok, nil
}

func (r *MemoryProjectStudioRepository) SaveInboxRoomBrain(_ context.Context, brain InboxRoomBrain) error {
	if brain.RoomID == "" || brain.AccountID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.brains == nil {
		r.brains = make(map[string]InboxRoomBrain)
	}
	brain.UpdatedAt = time.Now().UTC()
	r.brains[brain.RoomID] = brain
	return nil
}
