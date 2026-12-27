-- Pure extension tables for file-first Memory v2: structured garden
-- scheduling state (with reset_epoch + mirrored_key for two-step retirement
-- bidirectional sync with sys:garden:*), per-root reset sweep/victim ledgers,
-- desktop summary-publish node metadata, and epoch reset-anchor records.
-- memory_state gains zero new columns and its existing JSON columns keep
-- identical layouts so the previous release rolls back cleanly.

CREATE TABLE memory_scope_roots (
	owner    TEXT NOT NULL,
	scope_id TEXT NOT NULL,
	root_dir TEXT NOT NULL,
	PRIMARY KEY (owner, scope_id)
);

CREATE TABLE memory_garden_state (
	owner           TEXT NOT NULL,
	scope_id        TEXT NOT NULL,
	reset_epoch     INTEGER NOT NULL DEFAULT 0,
	mirrored_key    TEXT NOT NULL DEFAULT '',
	last_run_at     INTEGER,
	last_digest     TEXT NOT NULL DEFAULT '',
	next_due_at     INTEGER,
	active_run_id   TEXT NOT NULL DEFAULT '',
	baseline_run_id TEXT NOT NULL DEFAULT '',
	failed          INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (owner, scope_id)
);

CREATE TABLE memory_reset_sweeps (
	owner       TEXT NOT NULL,
	scope_id    TEXT NOT NULL,
	root_dir    TEXT NOT NULL DEFAULT '',
	reset_epoch INTEGER NOT NULL,
	active      INTEGER NOT NULL,
	PRIMARY KEY (owner, scope_id, root_dir)
);

CREATE TABLE memory_reset_victims (
	owner       TEXT NOT NULL,
	scope_id    TEXT NOT NULL,
	root_dir    TEXT NOT NULL DEFAULT '',
	reset_epoch INTEGER NOT NULL,
	rel_path    TEXT NOT NULL,
	file_id     TEXT NOT NULL DEFAULT '',
	token       TEXT NOT NULL,
	PRIMARY KEY (owner, scope_id, root_dir, reset_epoch, rel_path)
);

CREATE TABLE memory_summary_publish_state (
	owner                 TEXT NOT NULL,
	scope_id              TEXT NOT NULL,
	rel_path              TEXT NOT NULL,
	reset_epoch           INTEGER NOT NULL,
	target_token          TEXT NOT NULL,
	root_dir              TEXT NOT NULL DEFAULT '',
	expected_node_id      TEXT NOT NULL DEFAULT '',
	candidate_target_text TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (owner, scope_id, rel_path)
);

CREATE TABLE memory_epoch_anchors (
	owner        TEXT NOT NULL,
	scope_id     TEXT NOT NULL,
	epoch_branch TEXT NOT NULL,
	epoch_seq    INTEGER NOT NULL,
	reset_epoch  INTEGER NOT NULL,
	PRIMARY KEY (owner, scope_id, epoch_branch, epoch_seq)
);

-- Materialize historically disabled legacy branches into memory_cursors
-- without joining across contexts.
INSERT INTO memory_cursors (owner, scope_id, branch_id, due_at, closed, reset_epoch)
SELECT mt.owner, 'default', mt.branch, NULL, 1, COALESCE(ms.reset_epoch, 0)
FROM memory_threads mt
LEFT JOIN memory_state ms ON ms.owner = mt.owner AND ms.scope_id = 'default'
WHERE mt.mode = 'disabled'
ON CONFLICT (owner, scope_id, branch_id) DO UPDATE SET
	closed = 1,
	due_at = NULL;
