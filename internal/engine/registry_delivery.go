package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// RegistryNeedsBinding includes ordinary Hook deliveries claimed by recovery.
func (e *Engine) RegistryNeedsBinding(ctx context.Context, inboxKey string) (bool, error) {
	var needsBinding bool
	err := e.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_recovery_attempts a
		JOIN session_sources s USING(source_id) WHERE a.inbox_key=? AND s.entry<>'native')`, inboxKey).Scan(&needsBinding)
	return needsBinding, err
}

func registryRecoveredEvent(ctx context.Context, q queryer, eventID string) (bool, error) {
	var tracked bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events ev
		JOIN session_recovery_attempts a ON a.native_id=ev.session_id AND a.inbox_key<>''
		JOIN event_inbox ix ON ix.idempotency_key=a.inbox_key AND ix.agent=ev.agent
		JOIN ingress_observations obs ON obs.agent=ev.agent AND obs.session_id=ev.session_id AND obs.scope=a.native_scope
		WHERE ev.id=? AND ev.native_only=0 AND ev.revision=CASE WHEN json_valid(ix.payload_json)
		THEN json_extract(ix.payload_json,'$.revision') END)`, eventID).Scan(&tracked)
	return tracked, err
}

// Drain durable receipts on committed state changes and after missed signals.
// A host may finish the native write hours after the scanner submitted it.
func (e *Engine) RunRegistryReceipts(ctx context.Context) {
	after := int64(0)
	for {
		next, err := e.refreshRegistryReceiptPage(ctx, after)
		if err == nil {
			after = next
			if next != 0 && ctx.Err() == nil {
				continue
			}
		}
		select {
		case <-e.receiptWake:
		case <-time.After(30 * time.Second):
		case <-ctx.Done():
			return
		}
	}
}

func (e *Engine) refreshRegistryReceiptPage(ctx context.Context, after int64) (int64, error) {
	rows, err := e.reader().QueryContext(ctx, `SELECT a.rowid,s.agent,s.entry,s.scope,a.session_id,a.revision,a.native_id,a.native_scope
		FROM session_recovery_attempts a JOIN session_sources s USING(source_id)
		WHERE a.rowid>? AND a.inbox_key<>'' AND a.phase NOT IN ('completed','kept','protected','delivery_failed','binding_changed')
		ORDER BY a.rowid LIMIT 64`, after)
	if err != nil {
		return after, err
	}
	defer rows.Close()
	type linked struct {
		source SessionSource
		item   SessionSighting
	}
	buffer := []linked{}
	next := int64(0)
	for rows.Next() {
		var row linked
		if err := rows.Scan(&next, &row.source.Agent, &row.source.Entry, &row.source.Scope, &row.item.SessionID,
			&row.item.Revision, &row.item.NativeID, &row.item.NativeScope); err != nil {
			return after, err
		}
		buffer = append(buffer, row)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return after, err
	}
	changed := false
	for _, row := range buffer {
		_, newState, err := e.refreshRegistryRecovery(ctx, row.source, row.item)
		if err != nil {
			return after, err
		}
		changed = changed || newState
	}
	if changed {
		e.notifyChange("records.recovery")
	}
	if len(buffer) < 64 {
		return 0, nil
	}
	return next, nil
}

func nativeWriteInDoubt(ctx context.Context, q queryer, eventID string) (bool, error) {
	tracked, err := registryRecoveredEvent(ctx, q, eventID)
	if err != nil {
		return false, err
	}
	var started bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM title_operations WHERE op_id=?
		AND (write_started=1 OR attempts>0) AND readback_confirmed=0 AND (source_scope<>'' OR ?))`,
		"event:"+eventID, tracked).Scan(&started)
	return started, err
}

type registrySubmission struct {
	Token      string            `json:"recoveryToken"`
	Revision   string            `json:"revision"`
	Hint       string            `json:"hostSessionHint"`
	NativeOnly bool              `json:"nativeTitleOnly"`
	Observed   *eventObservation `json:"observation"`
}

func linkRegistrySubmission(ctx context.Context, tx *sql.Tx, agent, native string, p registrySubmission) (string, error) {
	var key, source, destination, scope string
	err := tx.QueryRowContext(ctx, `SELECT a.inbox_key,r.entry,r.source_session,a.native_scope
		FROM session_recovery_attempts a JOIN session_registry r USING(source_id)
		WHERE a.token=? AND r.source_session=a.session_id AND r.agent=? AND a.native_id=?
		AND a.generation=r.generation AND a.revision=r.revision AND r.verified=1 AND r.historical=0 AND r.state='ready'
        AND EXISTS(SELECT 1 FROM session_sources src WHERE src.source_id=r.source_id AND src.disabled=0)`,
		p.Token, agent, native).Scan(&key, &source, &destination, &scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrRegistrationStale
	}
	if err != nil {
		return "", err
	}
	hint := strings.TrimPrefix(p.Hint, "orca_session_id:")
	if p.NativeOnly || p.Observed == nil || p.Observed.Scope != scope || !validString(p.Revision, 512) ||
		p.Revision == "" || source != "native" && hint != destination {
		return "", ErrRegistrationStale
	}
	if key != "" {
		return key, nil
	}
	// A live hook may have submitted the same scoped round first.
	err = tx.QueryRowContext(ctx, `SELECT idempotency_key FROM event_inbox ix
		WHERE agent=? AND session_id=? AND json_valid(payload_json)
		AND json_extract(payload_json,'$.revision')=? AND `+registryInboxScope+`=?
		AND coalesce(json_extract(payload_json,'$.nativeTitleOnly'),0)=0
		AND (?='native' OR replace(coalesce(json_extract(payload_json,'$.hostSessionHint'),''),'orca_session_id:','')=?)
		AND id>(SELECT last_inbox_id FROM ingress_cutover WHERE id=1)
		ORDER BY id DESC LIMIT 1`, agent, native, p.Revision, scope, source, destination).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		key = "recovery:" + p.Token
	} else if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE session_recovery_attempts SET inbox_key=?,phase='queued'
		WHERE token=? AND inbox_key=''`, key, p.Token)
	return key, err
}

func permitRegistryDelivery(ctx context.Context, tx *sql.Tx, key string, p submission) (bool, error) {
	var denied bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_recovery_attempts a
		JOIN session_registry r ON r.source_id=a.source_id AND r.source_session=a.session_id
		WHERE a.inbox_key=? AND (r.agent<>? OR a.native_id<>? OR a.native_scope<>? OR r.generation<>a.generation OR r.revision<>a.revision
        OR EXISTS(SELECT 1 FROM session_sources src WHERE src.source_id=r.source_id AND src.disabled=1)
		OR r.verified=0 OR r.state IN ('identity_unverified','format_error','cancelled','protected','failed')
		OR (r.entry<>'native' AND (r.source_session<>replace(?,'orca_session_id:','') OR ?<>r.entry))))`,
		key, p.Agent, p.SessionID, registrySubmissionScope(p), p.OrcaID, registrySubmissionEntry(p)).Scan(&denied)
	if err == nil && !denied && strings.HasPrefix(key, "recovery:") {
		var linked bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_recovery_attempts WHERE inbox_key=?)`, key).Scan(&linked)
		denied = !linked
	}
	return !denied, err
}

func registrySubmissionScope(p submission) string {
	if p.Observation != nil {
		return p.Observation.Scope
	}
	return ""
}

func registrySubmissionEntry(p submission) string {
	if p.SessionKind == "bot" {
		return "bot"
	}
	return "orca"
}

func (e *Engine) refreshRegistryRecovery(ctx context.Context, source SessionSource, item SessionSighting) (string, bool, error) {
	var prior, key string
	var generation, current int64
	err := e.reader().QueryRowContext(ctx, `SELECT a.phase,a.inbox_key,a.generation,r.generation FROM session_recovery_attempts a
		JOIN session_registry r ON r.source_id=a.source_id AND r.source_session=a.session_id
		WHERE a.source_id=? AND a.session_id=? AND a.revision=?`, source.id(), item.SessionID, item.Revision).
		Scan(&prior, &key, &generation, &current)
	if errors.Is(err, sql.ErrNoRows) || err == nil && generation != current {
		return "", false, nil
	}
	if err != nil || key == "" {
		return "", false, err
	}
	var inbox, naming, orca, bound string
	var nativeRead, orcaRead, nativeStarted bool
	err = e.reader().QueryRowContext(ctx, `SELECT ix.status,coalesce(ev.status,''),coalesce(ev.sync_status,''),
		coalesce(ev.orca_id,''),coalesce(n.readback_confirmed,0) OR
		coalesce(o.policy_id='orca_chat_forward' AND o.claim_state='committed' AND o.write_started=1
			AND o.write_receipt IN (2,3) AND o.readback_confirmed=1 AND ev.sync_status='synced',0),
		coalesce(o.readback_confirmed,0),coalesce(n.write_started,0)
		FROM event_inbox ix LEFT JOIN ingress_observations obs ON obs.agent=ix.agent AND obs.session_id=ix.session_id AND obs.scope=?
		LEFT JOIN events ev ON ev.agent=obs.agent AND ev.session_id=obs.session_id AND ev.native_only=0
		AND ev.revision=CASE WHEN json_valid(ix.payload_json) THEN json_extract(ix.payload_json,'$.revision') END
		LEFT JOIN title_operations n ON n.op_id='event:'||ev.id AND n.source_scope=?
		LEFT JOIN title_operations o ON o.op_id='orca:'||ev.id AND o.source_scope=?
		WHERE ix.idempotency_key=?`, item.NativeScope, item.NativeScope, item.NativeScope, key).Scan(&inbox, &naming, &orca, &bound, &nativeRead, &orcaRead, &nativeStarted)
	if err != nil {
		return "", false, err
	}
	requireOrca := source.Entry != "native" || bound != ""
	phase := registryDeliveryPhase(inbox, naming, orca, requireOrca, nativeRead, orcaRead, nativeStarted)
	if source.Entry != "native" && bound != "" && strings.TrimPrefix(bound, "orca_session_id:") != item.SessionID {
		phase = "binding_changed"
	}
	if phase == prior {
		return phase, false, nil
	}
	_, err = e.db.ExecContext(ctx, `UPDATE session_recovery_attempts SET phase=? WHERE source_id=? AND session_id=?
		AND revision=? AND generation=? AND inbox_key=?`, phase, source.id(), item.SessionID, item.Revision, generation, key)
	return phase, err == nil, err
}

func registryDeliveryPhase(inbox, naming, orca string, requireOrca, nativeRead, orcaRead, nativeStarted bool) string {
	switch inbox {
	case InboxTerminalFailed:
		return "delivery_failed"
	case InboxSkippedProtected:
		return "protected"
	case InboxRetryableFailed:
		return "delivery_retry"
	case InboxApplied:
	default:
		return "queued"
	}
	switch naming {
	case "kept":
		return "kept"
	case "failed", "interrupted", "stale", "disabled", "needs_review":
		if nativeStarted && !nativeRead {
			return "native_readback_pending"
		}
		return "naming_failed"
	case "candidate", "claimed":
		if nativeStarted {
			return "native_readback_pending"
		}
		return "awaiting_native_host"
	case "applied":
		if !nativeRead {
			return "native_readback_pending"
		}
		if !requireOrca || (orca == "synced" || orca == "unchanged") && orcaRead {
			return "completed"
		}
		switch orca {
		case "failed", "stale", "skipped", "blocked", "protected":
			return "orca_failed"
		default:
			return "orca_readback_pending"
		}
	default:
		return "naming_pending"
	}
}

func registrySubmissionFromJSON(body []byte) (registrySubmission, error) {
	var p registrySubmission
	err := json.Unmarshal(body, &p)
	return p, err
}
