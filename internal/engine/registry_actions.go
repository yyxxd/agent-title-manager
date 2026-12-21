package engine

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

type registryAction struct {
	Kind    string `json:"kind"`
	EventID string `json:"eventId"`
}

// Reuse the predicates of the legacy mutation methods. The representative
// event is a display value and can be newer than the actual action target.
func (e *Engine) fillRegistryActions(ctx context.Context, tx *sql.Tx, items []registryRecord) error {
	args := make([]any, 0, 2*len(items))
	oldRecords := []record{}
	positions := map[[2]string]int{}
	for n, item := range items {
		if item.EventID == "" || item.namingID == "" {
			continue
		}
		key := [2]string{item.Agent, item.namingID}
		positions[key] = n
		args = append(args, key[0], key[1])
		oldRecords = append(oldRecords, record{Agent: key[0], SessionID: key[1]})
	}
	if len(args) == 0 {
		return nil
	}
	values := strings.TrimSuffix(strings.Repeat("(?,?),", len(oldRecords)), ",")
	rows, err := tx.QueryContext(ctx, `SELECT s.agent,s.session_id,
		(SELECT e.id FROM events e WHERE e.agent=s.agent AND e.session_id=s.session_id AND `+recordRetryable+`
			AND `+currentRegistryDestination+` ORDER BY e.created DESC,e.rowid DESC LIMIT 1),
		(SELECT e.id FROM events e WHERE e.agent=s.agent AND e.session_id=s.session_id AND `+recordManualCandidate+`
			AND `+currentRegistryDestination+` ORDER BY e.created DESC,e.rowid DESC LIMIT 1),
		(SELECT e.id FROM events e WHERE e.agent=s.agent AND e.session_id=s.session_id AND `+recordAdoptable+`
			AND `+currentRegistryDestination+` ORDER BY e.created DESC,e.rowid DESC LIMIT 1),
		(SELECT e.id FROM events e WHERE e.agent=s.agent AND e.session_id=s.session_id AND s.manual=1
			AND `+unlockDestination+` ORDER BY e.created DESC,e.rowid DESC LIMIT 1)
		FROM sessions s LEFT JOIN ingress_observations source USING(agent,session_id)
		WHERE (s.agent,s.session_id) IN (VALUES `+values+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key [2]string
		var targets [4]sql.NullString
		if err := rows.Scan(&key[0], &key[1], &targets[0], &targets[1], &targets[2], &targets[3]); err != nil {
			return err
		}
		item := &items[positions[key]]
		for j, kind := range []string{"retry", "rebind", "adopt", "unlock"} {
			if targets[j].String == "" || ((kind == "retry" || kind == "adopt") && e.syncer == nil) {
				continue
			}
			item.Actions = append(item.Actions, registryAction{Kind: kind, EventID: targets[j].String})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := listSessionAttempts(ctx, tx, time.Local, oldRecords); err != nil {
		return err
	}
	for _, old := range oldRecords {
		item := &items[positions[[2]string{old.Agent, old.SessionID}]]
		if len(old.Attempts) > 0 {
			item.Attempts = old.Attempts
		}
		if item.Failure == nil && item.NamingStatus == "failed" {
			old.ID, old.Status = item.EventID, item.NamingStatus
			old.addLegacyFailure()
			item.Failure = old.Failure
		}
	}
	return nil
}

func sanitizeRegistryRecord(item *registryRecord, f failureReason) {
	if !registrationID.MatchString(item.SessionID) {
		item.SessionID = ""
	}
	if !validOrigin(item.OrcaOrigin) {
		item.OrcaOrigin = ""
	}
	if !registrationID.MatchString(item.NamingReason) {
		item.NamingReason = ""
	}
	if item.SyncError != "" && !knownLaunchFailure(item.SyncError) {
		switch item.OrcaStatus {
		case "readback_required", "recheck_required":
			item.SyncError = "write_unconfirmed"
		case "stale":
			item.SyncError = "identity_conflict"
		default:
			item.SyncError = "source_unavailable"
		}
	}
	switch item.InboxReason {
	case "", "external_forward_failed", "observation_scope_unverified", "stale_observation",
		"legacy_retry_deadline:external_forward_failed", "historical_snapshot_unverified:external_forward_failed",
		orcaWriterUnverified:
	default:
		item.InboxReason = item.NamingReason
	}
	if item.NamingReason == InboxTerminalFailed && item.State == "failed" {
		f = failureReason{Code: failureCode(InboxTerminalFailed)}
	}
	switch f.Code {
	case "":
	case failureTooLong, failureCategory, failureSeparator, failureTitleFormat, failureResponse, failureCodexLogin,
		failureClaudeLogin, failureModelSelection, failureUnauthorized, failureForbidden, failureRateLimited,
		failureQuota, failureTimeout, failureCanceled, failureRequest, failureTool, failureGeneric,
		failureLegacyTitle, failureUnrecorded, failureCode(InboxTerminalFailed):
		item.Failure = &f
	default:
		item.Failure = &failureReason{Code: failureGeneric}
	}
}
