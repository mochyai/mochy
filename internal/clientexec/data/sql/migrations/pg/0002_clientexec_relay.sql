CREATE TABLE clientexec_sessions (
	executor_id   text PRIMARY KEY,
	owner_id      text NOT NULL,
	instance_id   text NOT NULL,
	epoch         bigint NOT NULL,
	expires_at_ms bigint NOT NULL,
	created_at_ms bigint NOT NULL
);
CREATE INDEX clientexec_sessions_owner_exp
	ON clientexec_sessions (owner_id, expires_at_ms DESC, created_at_ms DESC);

CREATE TABLE clientexec_calls (
	id                text PRIMARY KEY,
	executor_id       text NOT NULL,
	owner_id          text NOT NULL,
	epoch             bigint NOT NULL,
	caller_key        text NOT NULL,
	caller_gen        bigint NOT NULL,
	method            text NOT NULL,
	url               text NOT NULL,
	bound_url         text NOT NULL,
	sealed_headers    bytea,
	req_body          bytea,
	deadline_ms       bigint NOT NULL,
	state             integer NOT NULL,
	dispatched        integer NOT NULL,
	cancel_requested  integer NOT NULL,
	status_code       integer NOT NULL DEFAULT 0,
	resp_headers_json text NOT NULL DEFAULT '{}',
	outcome           integer NOT NULL DEFAULT 0,
	err_code          text NOT NULL DEFAULT '',
	err_message       text NOT NULL DEFAULT '',
	created_at_ms     bigint NOT NULL,
	ended_at_ms       bigint,
	version           bigint NOT NULL
);
CREATE INDEX clientexec_calls_exec_state
	ON clientexec_calls (executor_id, state, created_at_ms);
CREATE INDEX clientexec_calls_state_deadline
	ON clientexec_calls (state, deadline_ms);

CREATE TABLE clientexec_bodies (
	key  text NOT NULL,
	seq  bigint NOT NULL,
	type text NOT NULL,
	ver  integer NOT NULL,
	data bytea,
	at   timestamptz NOT NULL,
	PRIMARY KEY (key, seq)
);

CREATE TABLE clientexec_bodies_heads (
	key       text PRIMARY KEY,
	head      bigint NOT NULL,
	fence_key text NOT NULL
);
