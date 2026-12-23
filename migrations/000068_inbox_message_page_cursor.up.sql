-- Keep Inbox history keyset pages in the same stable chronological order used
-- by message UUID cursors when timestamps tie.
CREATE INDEX IF NOT EXISTS idx_project_messages_room_created_at_id
    ON project_messages(room_id, created_at DESC, id DESC);
