-- Allow batch delegation: multiple tasks may originate from a single PO approval message.
-- Task idempotency is enforced by the primary key (tasks.id = 'msg_' || deterministic_uuid).
DROP INDEX IF EXISTS tasks_source_message;
CREATE INDEX IF NOT EXISTS tasks_source_message ON tasks(source_message_id) WHERE source_message_id IS NOT NULL;
