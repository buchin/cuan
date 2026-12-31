DROP TRIGGER IF EXISTS trg_resource_audit_events_append_only ON resource_audit_events;
DROP FUNCTION IF EXISTS prevent_resource_audit_events_mutation();
DROP TABLE IF EXISTS resource_audit_events;
