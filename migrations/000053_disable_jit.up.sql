-- Cuan Migration 000053: Disable JIT at the database scope
-- Cuan issues many short OLTP statements (claim polls, inbox scans, single-row
-- lookups). PostgreSQL's JIT compiler only pays off for expensive analytical
-- queries; for these short statements it adds planning/compile overhead and
-- raises latency. Turning JIT off at the database scope removes that overhead
-- for every connection without changing query results. ALTER DATABASE ... SET
-- is idempotent, so re-applying this has no effect.

DO $$
BEGIN
    EXECUTE format('ALTER DATABASE %I SET jit = off', current_database());
END $$;
