-- Notification refreshes inspect saved approval decisions in rooms that have
-- a proposal. Keep these structured user messages out of a full message scan.
CREATE INDEX IF NOT EXISTS idx_project_messages_notification_decision_candidates
    ON project_messages(room_id, created_at DESC)
    WHERE author_type = 'user' AND content LIKE '%"approval":%';
