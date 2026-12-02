package engine

import (
	"context"
	"database/sql"
)

// attachDuplicateBinding only enriches an already applied event. It never
// creates a candidate, claims a ledger entry, or changes the native title.
func (e *Engine) attachDuplicateBinding(ctx context.Context, tx *sql.Tx, p submission) (string, error) {
	if p.NativeOnly || p.OrcaID == "" || p.OrcaTitle == nil || p.OrcaNativeHandle == "" ||
		p.OrcaOrigin == "manual" || !validOrigin(p.OrcaOrigin) {
		return "", nil
	}
	var eventTitle, sessionRevision, orcaID, eventStatus string
	var manual bool
	if err := tx.QueryRowContext(ctx, `SELECT e.title,s.revision,s.manual,s.orca_id,e.status
		FROM sessions s JOIN events e ON e.agent=s.agent AND e.session_id=s.session_id AND e.revision=?
		WHERE s.agent=? AND s.session_id=? AND e.native_only=0`, p.Revision, p.Agent, p.SessionID).
		Scan(&eventTitle, &sessionRevision, &manual, &orcaID, &eventStatus); err != nil {
		return "", err
	}
	if manual || sessionRevision != p.Revision || (p.CurrentTitle != "" && p.CurrentTitle != eventTitle) ||
		(eventStatus != "claimed" && eventStatus != "applied") || (orcaID != "" && orcaID != p.OrcaID) {
		return "", nil
	}
	status := syncPolicy(p.OrcaID, p.OrcaTitle, p.OrcaOrigin, "", eventTitle)
	result, err := tx.ExecContext(ctx, `UPDATE events SET orca_id=?,orca_base=?,orca_origin=?,native_handle=?,sync_status=?,updated=?
		WHERE agent=? AND session_id=? AND revision=? AND native_only=0 AND status='claimed' AND review_only=0`,
		p.OrcaID, *p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle, status, e.now().UnixMilli(),
		p.Agent, p.SessionID, p.Revision)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil {
		return "", err
	} else if n == 0 {
		result, err = tx.ExecContext(ctx, `UPDATE events SET orca_id=?,orca_base=?,orca_origin=?,native_handle=?,sync_status=?,updated=?
			WHERE agent=? AND session_id=? AND revision=? AND native_only=0 AND status='applied' AND sync_status='unbound'
			AND title=? AND review_only=0
			AND NOT EXISTS (SELECT 1 FROM events newer WHERE newer.agent=events.agent AND newer.session_id=events.session_id
				AND newer.rowid>events.rowid AND (newer.status='applied' OR newer.sync_status IN ('pending','writing','synced','unchanged','protected','blocked')))`,
			p.OrcaID, *p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle, status, e.now().UnixMilli(),
			p.Agent, p.SessionID, p.Revision, eventTitle)
		if err != nil {
			return "", err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return "", err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET orca_id=?,orca_managed=? WHERE agent=? AND session_id=?`,
		p.OrcaID, *p.OrcaTitle, p.Agent, p.SessionID)
	return status, err
}
