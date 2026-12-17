package engine

import (
	"context"
	"database/sql"
	"time"
)

// AGY 保持原生标题时，events.status 为 kept。只有对应的 Orca 写入确实提交、回读后才显示这次改名。
func (d *registryDetail) addOrcaChanges(ctx context.Context, tx *sql.Tx) error {
	r := d.Session
	if r.Agent != "antigravity" || r.id == 0 || r.Entry == "native" || r.account == "" {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.id,e.orca_base,w.after_title,w.updated_at
 FROM session_registration_bindings b JOIN session_registry r ON r.id=b.registry_id
 JOIN title_operations w ON w.agent=r.agent AND w.session_id=b.native_id AND w.source_scope=b.scope
 AND w.write_token=r.session_key||':'||b.generation
 JOIN events e ON w.op_id='orca:'||e.id AND e.agent=r.agent AND e.session_id=b.native_id AND e.orca_id=r.source_session
 WHERE b.registry_id=? AND b.scope=? AND e.revision=w.source_revision AND e.status='kept' AND e.sync_status='synced'
 AND e.orca_base<>w.after_title AND w.policy_id='orca_chat_only' AND w.ownership_state='atm_owned'
 AND w.claim_state='committed' AND w.write_started=1 AND w.write_receipt IN (2,3) AND w.readback_confirmed=1
 ORDER BY w.updated_at DESC,w.rowid DESC`, r.id, r.account)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		change := recordChange{Source: "auto", Side: "orca"}
		if err := rows.Scan(&change.ID, &change.From, &change.Title, &at); err != nil {
			return err
		}
		change.At = formatTime(at, time.Local)
		d.Changes = append(d.Changes, change)
	}
	return rows.Err()
}
