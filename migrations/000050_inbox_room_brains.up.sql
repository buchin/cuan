-- Per-room brain continuity: the brain that answered a room keeps answering it
-- until it is no longer usable, so a follow-up ("lanjutkan", "yang tadi") is
-- never answered by a brain that did not see the previous turn.
CREATE TABLE IF NOT EXISTS inbox_room_brains (
    room_id    UUID PRIMARY KEY,
    owner_id   VARCHAR(64) NOT NULL DEFAULT '',
    account_id VARCHAR(64) NOT NULL,
    provider   VARCHAR(64) NOT NULL DEFAULT '',
    model      TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_inbox_room_brains_account
    ON inbox_room_brains (account_id);
