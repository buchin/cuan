DROP INDEX IF EXISTS idx_project_rooms_task_actor;

ALTER TABLE project_rooms
    DROP COLUMN IF EXISTS created_by_task_id,
    DROP COLUMN IF EXISTS actor_handle,
    DROP COLUMN IF EXISTS actor_type;

ALTER TABLE project_messages
    DROP COLUMN IF EXISTS source_task_id,
    DROP COLUMN IF EXISTS actor_handle,
    DROP COLUMN IF EXISTS actor_type;
