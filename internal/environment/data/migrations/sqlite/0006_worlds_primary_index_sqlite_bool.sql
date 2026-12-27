-- Rebuild environment_worlds_owner_primary_live with SQLite INTEGER boolean
-- literals (= 1) instead of = true from 0004. SQLite does not treat
-- TK_TRUEFALSE (true) as equivalent to TK_INTEGER (1) for partial-index
-- planning or targeted ON CONFLICT matching, and SQLite < 3.23 rejects = true
-- in sqlite_master.
DROP INDEX IF EXISTS environment_worlds_owner_primary_live;

CREATE UNIQUE INDEX environment_worlds_owner_primary_live
	ON environment_worlds (owner)
	WHERE trust = 'personal' AND persistent = 1 AND is_default = 1 AND reclaimed_at IS NULL;
