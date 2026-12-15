package engine

const schemaV27 = `
ALTER TABLE session_recovery_attempts ADD COLUMN token TEXT NOT NULL DEFAULT '';
ALTER TABLE session_recovery_attempts ADD COLUMN inbox_key TEXT NOT NULL DEFAULT '';
ALTER TABLE session_recovery_attempts ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session_recovery_attempts ADD COLUMN native_id TEXT NOT NULL DEFAULT '';
ALTER TABLE session_recovery_attempts ADD COLUMN native_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE session_recovery_attempts ADD COLUMN phase TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX recovery_by_token ON session_recovery_attempts(token) WHERE token<>'';
CREATE INDEX recovery_by_inbox ON session_recovery_attempts(inbox_key) WHERE inbox_key<>'';
PRAGMA user_version=27;`

func registryRecoveryMigration(resume bool) string {
	if resume {
		return schemaV27 + "\nUPDATE session_recovery_attempts SET done=0,due=0;"
	}
	return schemaV27
}
