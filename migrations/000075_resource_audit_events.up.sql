CREATE TABLE IF NOT EXISTS resource_audit_events (
    event_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    resource_id TEXT,
    requested_at TIMESTAMPTZ NOT NULL,
    event_json JSONB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_resource_audit_project_requested
    ON resource_audit_events(project_id, requested_at DESC, event_id DESC);
CREATE INDEX IF NOT EXISTS idx_resource_audit_project_resource_requested
    ON resource_audit_events(project_id, resource_id, requested_at DESC);
