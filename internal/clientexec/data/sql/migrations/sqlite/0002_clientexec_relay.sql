CREATE TABLE clientexec_sessions (
	executor_id   TEXT PRIMARY KEY,
	owner_id      TEXT NOT NULL,
	instance_id   TEXT NOT NULL,
	epoch         INTEGER NOT NULL,
	expires_at_ms INTEGER NOT NULL,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX clientexec_sessions_owner_exp
	ON clientexec_sessions (owner_id, expires_at_ms DESC, created_at_ms DESC);

CREATE TABLE clientexec_calls (
	id                TEXT PRIMARY KEY,
	executor_id       TEXT NOT NULL,
	owner_id          TEXT NOT NULL,
	epoch             INTEGER NOT NULL,
	caller_key        TEXT NOT NULL,
	caller_gen        INTEGER NOT NULL,
	method            TEXT NOT NULL,
	url               TEXT NOT NULL,
	bound_url         TEXT NOT NULL,
	sealed_headers    BLOB,
	req_body          BLOB,
	deadline_ms       INTEGER NOT NULL,
	state             INTEGER NOT NULL,
	dispatched        INTEGER NOT NULL,
	cancel_requested  INTEGER NOT NULL,
	status_code       INTEGER NOT NULL DEFAULT 0,
	resp_headers_json TEXT NOT NULL DEFAULT '{}',
	outcome           INTEGER NOT NULL DEFAULT 0,
	err_code          TEXT NOT NULL DEFAULT '',
	err_message       TEXT NOT NULL DEFAULT '',
	created_at_ms     INTEGER NOT NULL,
	ended_at_ms       INTEGER,
	version           INTEGER NOT NULL
);
CREATE INDEX clientexec_calls_exec_state
	ON clientexec_calls (executor_id, state, created_at_ms);
CREATE INDEX clientexec_calls_state_deadline
	ON clientexec_calls (state, deadline_ms);

CREATE TABLE clientexec_bodies (
	key  TEXT NOT NULL,
	seq  INTEGER NOT NULL,
	type TEXT NOT NULL,
	ver  INTEGER NOT NULL,
	data BLOB,
	at   INTEGER NOT NULL,
	PRIMARY KEY (key, seq)
);

CREATE TABLE clientexec_bodies_heads (
	key       TEXT PRIMARY KEY,
	head      INTEGER NOT NULL,
	fence_key TEXT NOT NULL
);
