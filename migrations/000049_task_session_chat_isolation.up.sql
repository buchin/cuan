ALTER TABLE project_rooms
    ADD COLUMN IF NOT EXISTS actor_type TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS actor_handle TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS created_by_task_id TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_project_rooms_task_actor
    ON project_rooms (created_by_task_id, actor_type)
    WHERE created_by_task_id <> '';

ALTER TABLE project_messages
    ADD COLUMN IF NOT EXISTS actor_type TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS actor_handle TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS source_task_id TEXT NOT NULL DEFAULT '';
