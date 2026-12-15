package engine

import "database/sql"

func recoverStartupWork(tx *sql.Tx) error {
	for _, recovery := range []string{
		`UPDATE events SET status=CASE WHEN status IN ('queued','running','candidate','claimed') THEN 'stale' ELSE status END,
			sync_status=CASE WHEN sync_status IN ('pending','writing') THEN 'readback_required' ELSE sync_status END
			WHERE id GLOB 'canary-*' AND (status IN ('queued','running','candidate','claimed') OR sync_status IN ('pending','writing'))`,
		"UPDATE session_reconciles SET status='queued' WHERE status='running'",
		"UPDATE attempts SET status='interrupted' WHERE status='running'",
		"UPDATE events SET status='interrupted',payload=NULL WHERE review_only=1 AND status='queued'",
		"UPDATE events SET status='interrupted',payload=NULL,updated=CAST(unixepoch('subsec')*1000 AS INTEGER) WHERE status='running'",
		`UPDATE events SET sync_status=CASE WHEN EXISTS (
			SELECT 1 FROM title_operations WHERE op_id='orca:'||events.id AND claim_state='claimed' AND host_target<>''
		) THEN 'pending' ELSE 'readback_required' END WHERE sync_status='writing'`,
		`UPDATE events SET sync_status='readback_required' WHERE sync_status='pending' AND NOT EXISTS (
			SELECT 1 FROM title_operations WHERE op_id='orca:'||events.id
			AND ((claim_state='claimed' AND (host_target<>'' OR (attempts=0 AND write_started=0)))
			     OR (claim_state='failed' AND write_started=0))
		)`,
	} {
		if _, err := tx.Exec(recovery); err != nil {
			return err
		}
	}
	return nil
}
