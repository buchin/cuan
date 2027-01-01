ALTER TABLE task_launches
    ADD COLUMN IF NOT EXISTS read_only BOOLEAN NOT NULL DEFAULT FALSE;

-- Backfill existing typed read-only launches from historical revision envelopes.
UPDATE task_launches
SET read_only = TRUE
WHERE read_only = FALSE
  AND (
    revision LIKE 'Scope: read-only repository. Do not push. Do not deploy.%'
    OR revision LIKE 'Cuan verification-only intent v1: %'
    OR revision LIKE 'Cuan live-result inspection v1: %'
  );
