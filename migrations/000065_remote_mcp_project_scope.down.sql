DROP INDEX IF EXISTS idx_remote_mcp_connectors_project;
ALTER TABLE remote_mcp_connectors DROP COLUMN IF EXISTS project_id;
