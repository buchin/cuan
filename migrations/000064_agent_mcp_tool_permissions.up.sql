-- Optional per-tool narrowing for an agent's remote MCP connector binding.
-- NULL preserves the legacy behavior: all tools on an enabled connector are allowed.
ALTER TABLE agent_skill_permissions
    ADD COLUMN IF NOT EXISTS allowed_tools JSONB;
