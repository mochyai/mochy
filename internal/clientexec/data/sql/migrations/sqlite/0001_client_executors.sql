CREATE TABLE client_executor_leases (
	executor_id   TEXT PRIMARY KEY,
	owner_id      TEXT NOT NULL,
	instance_id   TEXT NOT NULL,
	holder_id     TEXT NOT NULL,
	expires_at_ms INTEGER NOT NULL,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX client_executor_leases_owner_exp
	ON client_executor_leases (owner_id, expires_at_ms DESC, created_at_ms DESC);

CREATE TABLE client_executor_calls (
	call_id           TEXT PRIMARY KEY,
	executor_id       TEXT NOT NULL,
	owner_id          TEXT NOT NULL,
	method            TEXT NOT NULL,
	url               TEXT NOT NULL,
	allowed_base_url  TEXT NOT NULL,
	sealed_headers    BLOB NOT NULL,
	body              BLOB NOT NULL,
	timeout_ms        INTEGER NOT NULL,
	state             TEXT NOT NULL,
	status_code       INTEGER NOT NULL DEFAULT 0,
	resp_headers_json TEXT NOT NULL DEFAULT '{}',
	err_code          TEXT NOT NULL DEFAULT '',
	err_message       TEXT NOT NULL DEFAULT '',
	created_at_ms     INTEGER NOT NULL,
	updated_at_ms     INTEGER NOT NULL
);
CREATE INDEX client_executor_calls_exec_state
	ON client_executor_calls (executor_id, state, created_at_ms);

CREATE TABLE client_executor_chunks (
	call_id TEXT NOT NULL,
	seq     INTEGER NOT NULL,
	data    BLOB NOT NULL,
	PRIMARY KEY (call_id, seq)
);
