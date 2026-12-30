-- Repair databases that recorded the old 000057 persona migration before
-- 000057_media_attachments took that version. Migration tracking is keyed by
-- version, so those databases skipped the attachments inventory forever.
-- Keep this idempotent: fresh installs already created the same table at 57.

CREATE TABLE IF NOT EXISTS attachments (
    id           VARCHAR(36) PRIMARY KEY,
    owner_id     VARCHAR(64) NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
    name         VARCHAR(180) NOT NULL,
    mime_type    VARCHAR(128) NOT NULL DEFAULT '',
    size         BIGINT NOT NULL DEFAULT 0,
    storage_path VARCHAR(512) NOT NULL DEFAULT '',
    source       VARCHAR(32) NOT NULL DEFAULT 'chat' CHECK (source IN ('chat', 'visitor', 'task_artifact')),
    created_at   TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at   TIMESTAMP WITH TIME ZONE
);

CREATE INDEX IF NOT EXISTS idx_attachments_owner_created ON attachments(owner_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_attachments_owner_name ON attachments(owner_id, lower(name));
