-- Cuan Migration 000052 (down): Claim lane lookup indexes

DROP INDEX IF EXISTS idx_attempts_task_running;
DROP INDEX IF EXISTS idx_launches_task_active;
DROP INDEX IF EXISTS idx_task_projects_project_task;
DROP INDEX IF EXISTS idx_tasks_project_status;
