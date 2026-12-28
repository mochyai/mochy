CREATE TABLE client_executor_leases (
	executor_id   text PRIMARY KEY,
	owner_id      text NOT NULL,
	instance_id   text NOT NULL,
	holder_id     text NOT NULL,
	expires_at_ms bigint NOT NULL,
	created_at_ms bigint NOT NULL
);
CREATE INDEX client_executor_leases_owner_exp
	ON client_executor_leases (owner_id, expires_at_ms DESC, created_at_ms DESC);

CREATE TABLE client_executor_calls (
	call_id           text PRIMARY KEY,
	executor_id       text NOT NULL,
	owner_id          text NOT NULL,
	method            text NOT NULL,
	url               text NOT NULL,
	allowed_base_url  text NOT NULL,
	sealed_headers    bytea NOT NULL,
	body              bytea NOT NULL,
	timeout_ms        bigint NOT NULL,
	state             text NOT NULL,
	status_code       integer NOT NULL DEFAULT 0,
	resp_headers_json text NOT NULL DEFAULT '{}',
	err_code          text NOT NULL DEFAULT '',
	err_message       text NOT NULL DEFAULT '',
	created_at_ms     bigint NOT NULL,
	updated_at_ms     bigint NOT NULL
);
CREATE INDEX client_executor_calls_exec_state
	ON client_executor_calls (executor_id, state, created_at_ms);

CREATE TABLE client_executor_chunks (
	call_id text NOT NULL,
	seq     bigint NOT NULL,
	data    bytea NOT NULL,
	PRIMARY KEY (call_id, seq)
);
