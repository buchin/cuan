-- Cuan Migration 000067 (down): workspace retention candidate indexes

DROP INDEX IF EXISTS idx_tasks_idle_workspace_retention;
DROP INDEX IF EXISTS idx_tasks_workspace_retention_terminal;
DROP INDEX IF EXISTS idx_project_rooms_resolved_retention;
