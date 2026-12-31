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

CREATE OR REPLACE FUNCTION prevent_resource_audit_events_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'resource_audit_events is append-only';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_resource_audit_events_append_only ON resource_audit_events;
CREATE TRIGGER trg_resource_audit_events_append_only
    BEFORE UPDATE OR DELETE ON resource_audit_events
    FOR EACH ROW
    EXECUTE FUNCTION prevent_resource_audit_events_mutation();
