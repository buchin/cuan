-- Remote MCP connectors may be available globally or limited to one project.
ALTER TABLE remote_mcp_connectors
    ADD COLUMN IF NOT EXISTS project_id VARCHAR(128) NULL;

CREATE INDEX IF NOT EXISTS idx_remote_mcp_connectors_project
    ON remote_mcp_connectors(project_id, enabled, created_at ASC);
