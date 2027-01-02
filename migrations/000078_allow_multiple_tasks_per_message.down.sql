DROP INDEX IF EXISTS tasks_source_message;
CREATE UNIQUE INDEX tasks_source_message ON tasks(source_message_id) WHERE source_message_id IS NOT NULL;
