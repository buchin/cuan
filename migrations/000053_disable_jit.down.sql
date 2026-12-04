-- Cuan Migration 000053 (down): Restore PostgreSQL's default JIT behaviour

DO $$
BEGIN
    EXECUTE format('ALTER DATABASE %I RESET jit', current_database());
END $$;
