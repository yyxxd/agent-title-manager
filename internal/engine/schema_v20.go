package engine

// The boundary uses existing row identities. Moving the wall clock cannot
// make historical input appear to have arrived after the upgrade.
const schemaV20 = `
CREATE TABLE ingress_observations (
	agent TEXT NOT NULL,
	session_id TEXT NOT NULL,
	version TEXT NOT NULL,
	scope TEXT NOT NULL,
	PRIMARY KEY(agent,session_id)
);
CREATE TABLE ingress_cutover (id INTEGER PRIMARY KEY CHECK(id=1), last_inbox_id INTEGER NOT NULL);
INSERT INTO ingress_cutover SELECT 1,coalesce(max(id),0) FROM event_inbox;
UPDATE event_inbox SET status='terminal_failed',error_code='legacy_retry_deadline:'||error_code
WHERE status='retryable_failed' AND error_code='external_forward_failed'
  AND attempts>0 AND attempts<max_attempts
  AND next_retry_at-updated_at=1000000000*(1 << min(attempts-1,8));
UPDATE events SET sync_status=CASE sync_status WHEN 'writing' THEN 'readback_required' ELSE 'recheck_required' END
WHERE sync_status IN ('pending','writing');
PRAGMA user_version=20;`
