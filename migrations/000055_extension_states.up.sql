-- Extension lifecycle state belongs to the host, not process memory. One row
-- per extension, plus optional per-project rows used to gate project events.
CREATE TABLE IF NOT EXISTS extension_states (
    extension_id TEXT NOT NULL,
    project_id   TEXT NOT NULL DEFAULT '',
    enabled      BOOLEAN NOT NULL DEFAULT FALSE,
    config       JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (extension_id, project_id)
);
