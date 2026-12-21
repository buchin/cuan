-- Cuan Migration 000067: workspace retention candidate indexes
-- Scheduled cleanup should seek only terminal project tasks, not sort the
-- complete task history on every task-completion maintenance trigger.

CREATE INDEX IF NOT EXISTS idx_tasks_workspace_retention_terminal
    ON tasks (created_at DESC, id DESC)
    WHERE status IN ('done', 'cancelled', 'canceled');

CREATE INDEX IF NOT EXISTS idx_tasks_idle_workspace_retention
    ON tasks (updated_at ASC, id ASC)
    WHERE status IN ('done', 'cancelled', 'canceled')
      AND project_id IS NOT NULL AND project_id <> '';

CREATE INDEX IF NOT EXISTS idx_project_rooms_resolved_retention
    ON project_rooms (id)
    WHERE resolved_at IS NOT NULL;
