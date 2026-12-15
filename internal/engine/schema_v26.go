package engine

const schemaV26 = `
ALTER TABLE session_sources ADD COLUMN started_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_sources ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0;
CREATE INDEX session_registration_history ON session_registration_bindings(native_id,scope,ended_at);
CREATE TABLE session_recovery_attempts(
	source_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	revision TEXT NOT NULL,
	due INTEGER NOT NULL,
	done INTEGER NOT NULL,
	attempts INTEGER NOT NULL,
	PRIMARY KEY(source_id,session_id)
);
PRAGMA user_version=26;`
