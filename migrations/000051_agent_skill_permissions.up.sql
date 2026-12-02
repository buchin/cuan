-- Cuan Migration 000051: Agent Skill Permissions Persistence
-- Persists per-agent enable/disable bindings for built-in, disk, and remote MCP companion skills.

CREATE TABLE IF NOT EXISTS agent_skill_permissions (
    agent_id VARCHAR(128) NOT NULL,
    skill_id VARCHAR(128) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (agent_id, skill_id)
);

CREATE INDEX IF NOT EXISTS idx_agent_skill_permissions_skill_id
    ON agent_skill_permissions(skill_id);
