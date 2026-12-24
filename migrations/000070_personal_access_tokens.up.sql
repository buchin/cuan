CREATE TABLE IF NOT EXISTS personal_access_tokens (
    id           VARCHAR(64) PRIMARY KEY,
    owner_id     VARCHAR(64) NOT NULL REFERENCES owners(id) ON DELETE CASCADE,
    name         VARCHAR(120) NOT NULL,
    token_prefix VARCHAR(32) NOT NULL,
    token_hash   VARCHAR(128) NOT NULL UNIQUE,
    last_used_at TIMESTAMP WITH TIME ZONE,
    expires_at   TIMESTAMP WITH TIME ZONE,
    created_at   TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    revoked_at   TIMESTAMP WITH TIME ZONE
);

CREATE INDEX IF NOT EXISTS idx_personal_access_tokens_owner_id ON personal_access_tokens(owner_id);
