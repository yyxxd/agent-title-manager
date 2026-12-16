package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

func verifiedOrcaManual(ctx context.Context, tx *sql.Tx, p submission, s session) (bool, error) {
	if p.OrcaOrigin != "manual" || p.OrcaTitle == nil || p.OrcaID == "" || p.OrcaNativeHandle == "" ||
		(s.orcaID != "" && s.orcaID != p.OrcaID) || (p.Observation == nil && (!p.NativeOnly || p.SourceScope == "")) {
		return false, nil
	}
	title := *p.OrcaTitle
	if s.orcaID == p.OrcaID && ((s.orcaManaged != "" && title == s.orcaManaged) ||
		(s.orcaUnlockedBase != nil && title == *s.orcaUnlockedBase)) {
		return false, nil
	}
	// An applied native title does not prove that a pending Bot rename was sent.
	var ownWrite bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e
		WHERE agent=? AND session_id=? AND title=?
		AND NOT EXISTS (SELECT 1 FROM title_operations w WHERE w.op_id='orca:'||e.id
			AND w.policy_id='orca_unnamed_bot' AND w.write_started=0)
		AND NOT EXISTS (SELECT 1 FROM title_operations w WHERE w.op_id='orca:'||e.id
			AND w.policy_id IN `+orcaChatPolicies+` AND w.write_receipt<>2)
		AND (
			(orca_id=? AND (status='claimed' OR sync_status='writing')) OR
			(? AND status='applied' AND renamed_at IS NOT NULL AND (orca_id='' OR orca_id=?))
		))`, p.Agent, p.SessionID, title, p.OrcaID, title == s.title && title == p.CurrentTitle, p.OrcaID).Scan(&ownWrite)
	return err == nil && !ownWrite, err
}

func reconsiderCurrentTitle(ctx context.Context, tx *sql.Tx, p submission) (bool, error) {
	if p.NativeOnly || p.Observation == nil {
		return false, nil
	}
	var revision, recheck, reason string
	err := tx.QueryRowContext(ctx, `SELECT revision,recheck_revision,protection_reason FROM sessions WHERE agent=? AND session_id=?`,
		p.Agent, p.SessionID).Scan(&revision, &recheck, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	canRecheck := revision == p.Revision && (p.orcaManual || p.TitleOrigin == "manual" ||
		(len(p.Turns) != 0 && (recheck == revision || reason == decisionProtected && p.TitleOrigin == "auto")))
	return err == nil && canRecheck, err
}

func archiveEvaluation(ctx context.Context, tx *sql.Tx, p submission) error {
	// Keep the old decision, attempts, and write receipt on its event ID.
	// Its logical revision is retained for history while the fresh input gets
	// a new event ID, so an old native acknowledgement cannot apply it.
	_, err := tx.ExecContext(ctx, `UPDATE events SET archived_revision=revision,revision=? WHERE agent=? AND session_id=? AND revision=? AND native_only=0`,
		"archived:"+rand.Text(), p.Agent, p.SessionID, p.Revision)
	return err
}
