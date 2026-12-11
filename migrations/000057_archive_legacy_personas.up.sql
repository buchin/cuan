-- Cuan Migration 000057: Archive Legacy Personas (000057_archive_legacy_personas.up.sql)
-- The platform runs one public assistant: @cuan. The pre-single-assistant
-- personas (@sm, @dev, @support) are archived, never deleted, so historical
-- references stay readable forever through the runtime aliases in
-- internal/db/agent_alias.go. @cuan is ensured active; historical references
-- (messages, tasks, room topics) are never rewritten.

UPDATE agents SET status = 'archived', updated_at = NOW() WHERE id = 'agent_sm' AND status = 'active';
UPDATE agents SET status = 'archived', updated_at = NOW() WHERE id = 'agent_dev' AND status = 'active';
UPDATE agents SET status = 'archived', updated_at = NOW() WHERE id = 'agent_support' AND status = 'active';
UPDATE agents SET status = 'active', updated_at = NOW() WHERE id = 'agent_cuan' AND status = 'archived';
