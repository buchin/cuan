-- Cuan Migration 000074: Attachment Message Links (000074_attachment_message_links.up.sql)
-- Maps each attachment ID referenced in a CUAN_MESSAGE_V1 message envelope to
-- the message and room carrying it, so GET /api/v1/media resolves page context
-- via an indexed lookup instead of scanning project_messages.content with LIKE.

CREATE TABLE IF NOT EXISTS attachment_message_links (
    attachment_id VARCHAR(36) NOT NULL,
    message_id    UUID NOT NULL REFERENCES project_messages(id) ON DELETE CASCADE,
    room_id       UUID NOT NULL REFERENCES project_rooms(id) ON DELETE CASCADE,
    created_at    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    PRIMARY KEY (attachment_id, message_id)
);

CREATE INDEX IF NOT EXISTS idx_attachment_message_links_lookup
    ON attachment_message_links (attachment_id, created_at ASC, message_id ASC);
