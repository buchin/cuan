-- Cuan Migration 000052: Claim lane lookup indexes
-- The runner claim query correlates several NOT EXISTS probes per queued
-- candidate: running attempts by task, live launches by task and state, and
-- project membership. Without matching indexes each candidate re-scans the
-- attempt and launch tables, and the claim round trip measured seconds on a
-- runner that polls continuously.

CREATE INDEX IF NOT EXISTS idx_attempts_task_running
    ON task_attempts(task_id) WHERE status = 'running';

CREATE INDEX IF NOT EXISTS idx_launches_task_active
    ON task_launches(task_id) WHERE state IN ('claimed', 'started');

CREATE INDEX IF NOT EXISTS idx_task_projects_project_task
    ON task_projects(project_id, task_id);

CREATE INDEX IF NOT EXISTS idx_tasks_project_status
    ON tasks(project_id, status);
