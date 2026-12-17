package engine

const schemaV25 = `
CREATE TABLE session_registry_cutover (id INTEGER PRIMARY KEY CHECK(id=1), last_inbox_id INTEGER NOT NULL);
INSERT INTO session_registry_cutover SELECT 1,coalesce(max(id),0) FROM event_inbox;
CREATE TABLE session_registry (
	id INTEGER PRIMARY KEY,
	session_key TEXT NOT NULL UNIQUE,
	agent TEXT NOT NULL,
	entry TEXT NOT NULL CHECK(entry IN ('native','orca','bot')),
	source_id TEXT NOT NULL,
	source_session TEXT NOT NULL,
	first_seen INTEGER NOT NULL,
	last_seen INTEGER NOT NULL,
	observed_at INTEGER NOT NULL,
	historical INTEGER NOT NULL,
	verified INTEGER NOT NULL,
	revision TEXT NOT NULL,
	state TEXT NOT NULL,
	reason TEXT NOT NULL,
	generation INTEGER NOT NULL DEFAULT 0,
	UNIQUE(source_id,source_session)
);
CREATE INDEX session_registry_page ON session_registry(first_seen DESC,id DESC);
CREATE INDEX session_registry_source ON session_registry(source_id,state,first_seen);
CREATE TABLE session_registration_bindings (
	registry_id INTEGER NOT NULL REFERENCES session_registry(id),
	generation INTEGER NOT NULL,
	scope TEXT NOT NULL,
	native_id TEXT NOT NULL,
	started_at INTEGER NOT NULL,
	ended_at INTEGER,
	PRIMARY KEY(registry_id,generation)
);
CREATE INDEX session_registration_native ON session_registration_bindings(scope,native_id) WHERE ended_at IS NULL;
CREATE TABLE session_sources (
	source_id TEXT PRIMARY KEY,
	agent TEXT NOT NULL,
	entry TEXT NOT NULL,
	scope TEXT NOT NULL,
	checkpoint TEXT NOT NULL DEFAULT '',
	checkpoint_version INTEGER NOT NULL DEFAULT 0,
	last_success INTEGER NOT NULL DEFAULT 0,
	last_failure INTEGER NOT NULL DEFAULT 0,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	reason TEXT NOT NULL DEFAULT '',
	next_retry INTEGER NOT NULL DEFAULT 0,
	alert_key TEXT NOT NULL DEFAULT ''
);
CREATE TABLE session_reconciles (
	request_id TEXT PRIMARY KEY,
	source_id TEXT NOT NULL REFERENCES session_sources(source_id),
	status TEXT NOT NULL CHECK(status IN ('queued','running','completed','failed')),
	requested_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	reason TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX session_reconciles_pending ON session_reconciles(source_id) WHERE status IN ('queued','running');
PRAGMA user_version=25;`

const schemaV29 = `ALTER TABLE session_registry ADD COLUMN manual_title TEXT NOT NULL DEFAULT '';
PRAGMA user_version=29;`

const schemaV30 = `ALTER TABLE session_registration_bindings ADD COLUMN pi_account TEXT NOT NULL DEFAULT '';
PRAGMA user_version=30;`
