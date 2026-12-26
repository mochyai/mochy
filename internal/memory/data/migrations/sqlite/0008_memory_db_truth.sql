-- Additive DB single-source-of-truth schema for memory cards, structured
-- garden scheduling state, lazy one-time upgrade seeding, and monotonic card
-- and export revisions. Legacy tables from 0002 and 0003 remain untouched so
-- the previous release can roll back cleanly.

CREATE TABLE memory_cards (
	doc_id           INTEGER PRIMARY KEY AUTOINCREMENT,
	owner            TEXT NOT NULL,
	scope_id         TEXT NOT NULL,
	rel_path         TEXT NOT NULL,
	section          TEXT NOT NULL,
	card_id          TEXT NOT NULL,
	title            TEXT NOT NULL,
	summary          TEXT NOT NULL,
	body             TEXT NOT NULL,
	raw_markdown     TEXT NOT NULL,
	content_hash     TEXT NOT NULL,
	pinned           INTEGER NOT NULL DEFAULT 0,
	frontpage_hidden INTEGER NOT NULL DEFAULT 0,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL,
	last_used_at     INTEGER
);
CREATE UNIQUE INDEX memory_cards_owner_scope_path ON memory_cards (owner, scope_id, rel_path);
CREATE INDEX memory_cards_section ON memory_cards (owner, scope_id, section);
CREATE INDEX memory_cards_card_id ON memory_cards (owner, scope_id, card_id);

CREATE VIRTUAL TABLE memory_cards_fts USING fts5(
	title,
	summary,
	body,
	content='memory_cards',
	content_rowid='doc_id',
	tokenize='unicode61'
);

CREATE TRIGGER memory_cards_fts_ai AFTER INSERT ON memory_cards BEGIN
	INSERT INTO memory_cards_fts(rowid, title, summary, body)
	VALUES (new.doc_id, new.title, new.summary, new.body);
END;

CREATE TRIGGER memory_cards_fts_ad AFTER DELETE ON memory_cards BEGIN
	INSERT INTO memory_cards_fts(memory_cards_fts, rowid, title, summary, body)
	VALUES ('delete', old.doc_id, old.title, old.summary, old.body);
END;

CREATE TRIGGER memory_cards_fts_au AFTER UPDATE OF title, summary, body ON memory_cards
WHEN old.title IS NOT new.title OR old.summary IS NOT new.summary OR old.body IS NOT new.body BEGIN
	INSERT INTO memory_cards_fts(memory_cards_fts, rowid, title, summary, body)
	VALUES ('delete', old.doc_id, old.title, old.summary, old.body);
	INSERT INTO memory_cards_fts(rowid, title, summary, body)
	VALUES (new.doc_id, new.title, new.summary, new.body);
END;

CREATE TABLE memory_garden_state (
	owner           TEXT NOT NULL,
	scope_id        TEXT NOT NULL,
	last_run_at     INTEGER,
	last_digest     TEXT NOT NULL DEFAULT '',
	next_due_at     INTEGER,
	active_run_id   TEXT NOT NULL DEFAULT '',
	baseline_run_id TEXT NOT NULL DEFAULT '',
	failed          INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (owner, scope_id)
);

ALTER TABLE memory_state ADD COLUMN seeded INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memory_state ADD COLUMN cards_rev INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memory_state ADD COLUMN export_rev INTEGER NOT NULL DEFAULT 0;

-- Materialize historically disabled legacy branches into memory_cursors so
-- disabled sessions never reopen once legacy memory_threads queries retire.
INSERT INTO memory_cursors (owner, scope_id, branch_id, due_at, closed, reset_epoch)
SELECT mt.owner, 'default', mt.branch, NULL, 1, COALESCE(ms.reset_epoch, 0)
FROM memory_threads mt
LEFT JOIN memory_state ms ON ms.owner = mt.owner AND ms.scope_id = 'default'
WHERE mt.mode = 'disabled'
ON CONFLICT (owner, scope_id, branch_id) DO UPDATE SET
	closed = 1,
	due_at = NULL;
