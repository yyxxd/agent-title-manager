package engine

const schemaV16 = `
CREATE TABLE event_inbox (
	id INTEGER PRIMARY KEY,
	idempotency_key TEXT NOT NULL UNIQUE,
	agent TEXT NOT NULL,
	session_id TEXT NOT NULL,
	payload_json BLOB NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('received','queued','processing','applied','skipped_protected','retryable_failed','terminal_failed')),
	attempts INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	next_retry_at INTEGER,
	error_code TEXT NOT NULL DEFAULT '',
	observed_title TEXT NOT NULL DEFAULT '',
	observed_origin TEXT NOT NULL DEFAULT '',
	observed_version TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX event_inbox_ready ON event_inbox(status,next_retry_at);
CREATE INDEX event_inbox_session ON event_inbox(agent,session_id,created_at);
CREATE TABLE title_operations (
	op_id TEXT PRIMARY KEY,
	agent TEXT NOT NULL,
	session_id TEXT NOT NULL,
	surface TEXT NOT NULL,
	policy_id TEXT NOT NULL,
	ownership_state TEXT NOT NULL CHECK(ownership_state IN ('atm_owned','user_owned','native_observed','unknown_protected','unreadable')),
	ownership_epoch INTEGER NOT NULL DEFAULT 0,
	turn_id TEXT NOT NULL DEFAULT '',
	before_title_digest TEXT NOT NULL DEFAULT '',
	after_title TEXT NOT NULL DEFAULT '',
	host_target TEXT NOT NULL DEFAULT '',
	claim_state TEXT NOT NULL CHECK(claim_state IN ('claimed','committed','failed','invalidated')),
	readback_confirmed INTEGER NOT NULL DEFAULT 0,
	error_code TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX title_operations_session ON title_operations(agent,session_id,created_at);
CREATE INDEX title_operations_claim ON title_operations(agent,session_id,claim_state);
PRAGMA user_version=16;`
