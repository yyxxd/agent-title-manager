package engine

// schemaV17 adds the access paths used by the records read side. These are
// rebuildable indexes and deliberately keep derived state out of sessions.
const schemaV17 = `
-- SQLite does not allow the implicit rowid in an index definition. The
-- primary-key id provides the same deterministic tie-breaker for this table.
CREATE INDEX IF NOT EXISTS events_session_order ON events(agent, session_id, created DESC, id DESC);
CREATE INDEX IF NOT EXISTS events_session_sync ON events(agent, session_id, sync_status, created DESC);
CREATE INDEX IF NOT EXISTS events_unread_partial ON events(id) WHERE reminder_read=0;
PRAGMA user_version=17;`
