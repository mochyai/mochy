-- No-op on PostgreSQL: 0004 already defines environment_worlds_owner_primary_live
-- against native boolean columns (persistent = true AND is_default = true).
-- Keeps PG/SQLite migration version parity with the SQLite 0006 index rebuild.
SELECT 1;
