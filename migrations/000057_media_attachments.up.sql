-- Cuan Migration 000057: Media Attachments (000057_media_attachments.up.sql)
-- Inventory of every stored chat/visitor attachment so the Media menu can
-- list, search and deep-link files across rooms without scanning disk.
-- storage_path is relative to the owner's attachment root (the directory
-- named by attachmentRoot(owner)); the on-disk layout stays the source of
-- truth for serving, this table only mirrors its metadata.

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
