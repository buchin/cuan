-- Migration 000059 (down): Drop composite attempt log index.

DROP INDEX IF EXISTS idx_agent_logs_attempt_id_id_desc;
