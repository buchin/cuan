-- Cuan Migration 000056: Owner Refresh Tokens (000056_owner_refresh_tokens.up.sql)
-- Single-use, rotating refresh tokens for remembered CLI/MCP logins. Kept in
-- their own table so a refresh token can never authenticate a request as an
-- access session; only the hash is stored.

CREATE TABLE IF NOT EXISTS owner_refresh_tokens (
    token_hash VARCHAR(64) PRIMARY KEY,
    owner_id VARCHAR(64) NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_owner_refresh_tokens_owner_id ON owner_refresh_tokens(owner_id);
CREATE INDEX IF NOT EXISTS idx_owner_refresh_tokens_expires_at ON owner_refresh_tokens(expires_at);
