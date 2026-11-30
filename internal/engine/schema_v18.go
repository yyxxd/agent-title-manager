package engine

// schemaV18 retires active review-only ghosts while preserving their reason and all other history.
const schemaV18 = `
UPDATE events SET status='stale', updated=updated
 WHERE status='needs_review';
PRAGMA user_version=18;`
