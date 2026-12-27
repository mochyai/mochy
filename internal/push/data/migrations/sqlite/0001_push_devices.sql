CREATE TABLE push_devices (
	owner_id     TEXT NOT NULL,
	device_id    TEXT NOT NULL,
	platform     TEXT NOT NULL,
	environment  TEXT NOT NULL,
	device_token TEXT NOT NULL,
	session_id   TEXT NOT NULL,
	updated_at   INTEGER NOT NULL,
	PRIMARY KEY (owner_id, device_id)
);
CREATE INDEX push_devices_session ON push_devices (session_id);

CREATE TABLE push_live_activities (
	owner_id       TEXT NOT NULL,
	branch_id      TEXT NOT NULL,
	device_id      TEXT NOT NULL,
	environment    TEXT NOT NULL,
	activity_token TEXT NOT NULL,
	session_id     TEXT NOT NULL,
	updated_at     INTEGER NOT NULL,
	PRIMARY KEY (owner_id, branch_id, device_id)
);
CREATE INDEX push_live_activities_owner_device ON push_live_activities (owner_id, device_id);
CREATE INDEX push_live_activities_session ON push_live_activities (session_id);
