-- Allow a self-hosted connector to opt in to private MCP endpoints without
-- enabling private-network access for every connector in the installation.
ALTER TABLE remote_mcp_connectors
    ADD COLUMN IF NOT EXISTS allow_private_network BOOLEAN NOT NULL DEFAULT FALSE;
