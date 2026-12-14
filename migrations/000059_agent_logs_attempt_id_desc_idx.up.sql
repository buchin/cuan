-- Migration 000059: Composite Index for Attempt Log Tail & Retention Queries
-- Without (attempt_id, id DESC), PostgreSQL frequently picks a backward index
-- scan on agent_logs_pkey filtering by attempt_id, scanning millions of rows
-- when an attempt has fewer than LIMIT rows.

CREATE INDEX IF NOT EXISTS idx_agent_logs_attempt_id_id_desc
    ON agent_logs(attempt_id, id DESC);
