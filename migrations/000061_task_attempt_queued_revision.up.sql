ALTER TABLE task_attempts ADD COLUMN IF NOT EXISTS queued_revision text NOT NULL DEFAULT '';
