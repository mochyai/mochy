-- Pure extension tables for file-first Memory v2: structured garden
-- scheduling state (with reset_epoch + mirrored_key for two-step retirement
-- bidirectional sync with sys:garden:*), per-root reset sweep/victim ledgers,
-- desktop summary-publish node metadata, and epoch reset-anchor records.
-- memory_state gains zero new columns and its existing JSON columns keep
-- identical layouts so the previous release rolls back cleanly.

CREATE TABLE memory_scope_roots (
	owner    text NOT NULL,
	scope_id text NOT NULL,
	root_dir text NOT NULL,
	PRIMARY KEY (owner, scope_id)
);

CREATE TABLE memory_garden_state (
	owner           text NOT NULL,
	scope_id        text NOT NULL,
	reset_epoch     bigint NOT NULL DEFAULT 0,
	mirrored_key    text NOT NULL DEFAULT '',
	last_run_at     timestamptz,
	last_digest     text NOT NULL DEFAULT '',
	next_due_at     timestamptz,
	active_run_id   text NOT NULL DEFAULT '',
	baseline_run_id text NOT NULL DEFAULT '',
	failed          boolean NOT NULL DEFAULT false,
	PRIMARY KEY (owner, scope_id)
);

CREATE TABLE memory_reset_sweeps (
	owner       text NOT NULL,
	scope_id    text NOT NULL,
	root_dir    text NOT NULL DEFAULT '',
	reset_epoch bigint NOT NULL,
	active      boolean NOT NULL,
	PRIMARY KEY (owner, scope_id, root_dir)
);

CREATE TABLE memory_reset_victims (
	owner       text NOT NULL,
	scope_id    text NOT NULL,
	root_dir    text NOT NULL DEFAULT '',
	reset_epoch bigint NOT NULL,
	rel_path    text NOT NULL,
	file_id     text NOT NULL DEFAULT '',
	token       text NOT NULL,
	PRIMARY KEY (owner, scope_id, root_dir, reset_epoch, rel_path)
);

CREATE TABLE memory_summary_publish_state (
	owner                 text NOT NULL,
	scope_id              text NOT NULL,
	rel_path              text NOT NULL,
	reset_epoch           bigint NOT NULL,
	target_token          text NOT NULL,
	root_dir              text NOT NULL DEFAULT '',
	expected_node_id      text NOT NULL DEFAULT '',
	candidate_target_text text NOT NULL DEFAULT '',
	PRIMARY KEY (owner, scope_id, rel_path)
);

CREATE TABLE memory_epoch_anchors (
	owner        text NOT NULL,
	scope_id     text NOT NULL,
	epoch_branch text NOT NULL,
	epoch_seq    bigint NOT NULL,
	reset_epoch  bigint NOT NULL,
	PRIMARY KEY (owner, scope_id, epoch_branch, epoch_seq)
);

-- Materialize historically disabled legacy branches into memory_cursors
-- without joining across contexts.
INSERT INTO memory_cursors (owner, scope_id, branch_id, due_at, closed, reset_epoch)
SELECT mt.owner, 'default', mt.branch, NULL, true, COALESCE(ms.reset_epoch, 0)
FROM memory_threads mt
LEFT JOIN memory_state ms ON ms.owner = mt.owner AND ms.scope_id = 'default'
WHERE mt.mode = 'disabled'
ON CONFLICT (owner, scope_id, branch_id) DO UPDATE SET
	closed = true,
	due_at = NULL;
