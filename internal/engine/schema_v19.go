package engine

const schemaV19 = `
ALTER TABLE settings ADD COLUMN api_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE attempts ADD COLUMN requested_effort TEXT;
ALTER TABLE attempts ADD COLUMN actual_effort TEXT;
ALTER TABLE attempts ADD COLUMN effort_source TEXT;
PRAGMA user_version=19;`
