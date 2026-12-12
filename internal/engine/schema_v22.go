package engine

const schemaV22 = `
ALTER TABLE sessions ADD COLUMN recheck_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN archived_revision TEXT NOT NULL DEFAULT '';
PRAGMA user_version=22;`
