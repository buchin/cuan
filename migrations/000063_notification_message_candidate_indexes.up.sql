-- Notifications poll recent customer messages and approval previews from a
-- small subset of project_messages. Keep those rows in focused partial indexes.
CREATE INDEX IF NOT EXISTS idx_project_messages_notification_approval_candidates
    ON project_messages(created_at DESC)
    WHERE author_type = 'agent' AND content LIKE '%cuan-approval%';

CREATE INDEX IF NOT EXISTS idx_project_messages_notification_customer_candidates
    ON project_messages(room_id, created_at DESC)
    WHERE author_type = 'user' AND author_id <> 'operator_user';
