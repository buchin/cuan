-- Cuan Migration 000057 (down): restore archived legacy personas to active
-- and archive @cuan only if it had been archived. Idempotent in both directions.

UPDATE agents SET status = 'active', updated_at = NOW() WHERE id = 'agent_sm' AND status = 'archived';
UPDATE agents SET status = 'active', updated_at = NOW() WHERE id = 'agent_dev' AND status = 'archived';
UPDATE agents SET status = 'active', updated_at = NOW() WHERE id = 'agent_support' AND status = 'archived';
UPDATE agents SET status = 'active', updated_at = NOW() WHERE id = 'agent_cuan' AND status = 'archived';
