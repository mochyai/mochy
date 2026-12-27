CREATE TABLE push_devices (
	owner_id     text NOT NULL,
	device_id    text NOT NULL,
	platform     text NOT NULL,
	environment  text NOT NULL,
	device_token text NOT NULL,
	session_id   text NOT NULL,
	updated_at   timestamptz NOT NULL,
	PRIMARY KEY (owner_id, device_id)
);
CREATE INDEX push_devices_session ON push_devices (session_id);

CREATE TABLE push_live_activities (
	owner_id       text NOT NULL,
	branch_id      text NOT NULL,
	device_id      text NOT NULL,
	environment    text NOT NULL,
	activity_token text NOT NULL,
	session_id     text NOT NULL,
	updated_at     timestamptz NOT NULL,
	PRIMARY KEY (owner_id, branch_id, device_id)
);
CREATE INDEX push_live_activities_owner_device ON push_live_activities (owner_id, device_id);
CREATE INDEX push_live_activities_session ON push_live_activities (session_id);
