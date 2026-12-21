-- Support the inbox notification joins and retry lookups without scanning the
-- full request history on every notifications refresh.
CREATE INDEX IF NOT EXISTS idx_inbox_requests_notification_reply_owner
    ON inbox_requests(reply_id, owner_id);

CREATE INDEX IF NOT EXISTS idx_inbox_requests_notification_message_owner
    ON inbox_requests(message_id, owner_id);

CREATE INDEX IF NOT EXISTS idx_inbox_requests_notification_room_message_latest
    ON inbox_requests(room_id, message_id, created_at DESC, request_id DESC);

CREATE INDEX IF NOT EXISTS idx_inbox_requests_notification_failed_owner_latest
    ON inbox_requests(owner_id, created_at DESC, request_id DESC)
    WHERE state IN ('failed', 'interrupted');
