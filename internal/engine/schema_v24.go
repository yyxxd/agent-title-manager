package engine

const schemaV24 = `
ALTER TABLE settings ADD COLUMN api_model_levels TEXT NOT NULL DEFAULT '';
PRAGMA user_version=24;
`
