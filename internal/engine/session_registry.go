package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"regexp"
)

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

var registrationID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var registrationScope = regexp.MustCompile(`^[a-f0-9]{64}$`)

type SessionSource struct {
	Agent string
	Entry string
	Scope string
}

func (s SessionSource) valid() bool {
	switch s.Agent {
	case "antigravity", "codex", "claude", "pi":
	default:
		return false
	}
	return (s.Entry == "native" || s.Entry == "orca" || s.Entry == "bot") && registrationScope.MatchString(s.Scope)
}

func (s SessionSource) id() string { return DigestTitle(s.Agent + "\x00" + s.Entry + "\x00" + s.Scope) }

type SessionSighting struct {
	SessionID           string
	NativeID            string
	NativeScope         string
	Revision            string
	State               string
	Reason              string
	Historical          bool
	Verified            bool
	Authoritative       bool
	ObservedAt          int64
	PreviousGeneration  int64
	PreviousNativeScope string
	ManualTitle         string
	PiAccount           string
}

// SourceCoverage acknowledges one page. Its version is checked in the same
// transaction as its sightings so concurrent or interrupted pages can replay.
type SourceCoverage struct {
	Version    int64
	Checkpoint string
	Finished   bool
	StartedAt  int64
}

type sourceObservation struct {
	Agent     string `json:"agent"`
	SessionID string `json:"sessionId"`
	Scope     string `json:"sourceScope"`
	Revision  string `json:"revision"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
}

func (e *Engine) observePluginSession(ctx context.Context, p sourceObservation) (accepted, error) {
	// The bridge authenticates the Windows user, not the reporting process.
	// A hook can record that it saw an ID. Only a trusted reader binds it.
	err := e.ObserveSessions(ctx, SessionSource{Agent: p.Agent, Entry: "native", Scope: p.Scope},
		[]SessionSighting{{SessionID: p.SessionID, Revision: p.Revision, State: p.State, Reason: p.Reason}}, nil)
	if err == nil {
		e.notifyChange("session.sighted")
	}
	return accepted{Accepted: err == nil}, err
}

func validSighting(p SessionSighting) bool {
	if !registrationID.MatchString(p.SessionID) || !registrationID.MatchString(p.NativeID) && p.NativeID != "" ||
		!registrationID.MatchString(p.Revision) && p.Revision != "" || p.ObservedAt < 0 || p.PreviousGeneration < 0 {
		return false
	}
	switch p.State {
	case "discovered", "awaiting_content", "ready", "protected", "cancelled", "failed", "format_error", "identity_unverified":
	default:
		return false
	}
	if p.ManualTitle != "" && (!p.Verified || !p.Authoritative || p.NativeScope == "" || (p.Reason != "manual_lock" && p.State != "failed" && p.State != "cancelled") || !validString(p.ManualTitle, 2048)) {
		return false
	}
	if !validRegistryReason(p.Reason) || !p.Verified && (p.NativeID != "" || p.NativeScope != "" || p.PreviousGeneration != 0 || p.PreviousNativeScope != "") ||
		p.PreviousNativeScope != "" && (!p.Authoritative || !registrationScope.MatchString(p.PreviousNativeScope)) {
		return false
	}
	return (p.NativeID == "") == (p.NativeScope == "") && (p.NativeScope == "" || registrationScope.MatchString(p.NativeScope))
}

var ErrRegistrationStale = errors.New("会话绑定或对账游标已变更")

// ObserveSessions stores only discovery metadata. Existing title events are
// joined at read time and remain the authority for naming and lock state.
func (e *Engine) ObserveSessions(ctx context.Context, source SessionSource, batch []SessionSighting, coverage *SourceCoverage) error {
	if !source.valid() || len(batch) > 128 || coverage != nil &&
		(coverage.Version < 0 || !validString(coverage.Checkpoint, 512)) {
		return errors.New("会话来源或对账页无效")
	}
	for _, item := range batch {
		if item.PiAccount != "" && (source.Agent != "pi" || source.Entry == "native" || !item.Authoritative || !item.Verified || item.NativeScope == "" || !registrationScope.MatchString(item.PiAccount)) {
			return errors.New("Pi 账户未经核验")
		}
		if !validSighting(item) || source.Entry == "native" && item.NativeID != "" &&
			(item.NativeID != item.SessionID || source.Agent != "pi" && item.NativeScope != source.Scope) {
			return errors.New("会话登记数据无效")
		}
	}
	now := e.now().UnixMilli()
	reason := "session.observe"
	keys := make([]chatSendKey, 0, len(batch))
	if source.Entry == "orca" || source.Entry == "bot" {
		for _, item := range batch {
			keys = append(keys, chatSendKey{agent: source.Agent, id: item.SessionID, orca: true})
		}
	}
	unlock, err := e.chatSends.lock(ctx, keys...)
	if err != nil {
		return err
	}
	err = transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		if err := ensureSessionSource(ctx, tx, source); err != nil {
			return err
		}
		for _, item := range batch {
			if err := storeSighting(ctx, tx, source, item, now); err != nil {
				return err
			}
		}
		if coverage != nil {
			var err error
			reason, err = saveSourceCoverage(ctx, tx, source.id(), *coverage, now)
			return err
		}
		return nil
	})
	unlock()
	if err == nil {
		e.notifyChange(reason)
	}
	return err
}

func storeSighting(ctx context.Context, tx *sql.Tx, source SessionSource, p SessionSighting, now int64) error {
	if p.ObservedAt == 0 {
		p.ObservedAt = now
	}
	var id, generation int64
	err := tx.QueryRowContext(ctx, `INSERT INTO session_registry(session_key,agent,entry,source_id,source_session,
		first_seen,last_seen,observed_at,historical,verified,revision,state,reason,manual_title)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(source_id,source_session) DO UPDATE SET
		last_seen=max(last_seen,excluded.last_seen), observed_at=excluded.observed_at, historical=excluded.historical,
		verified=excluded.verified, revision=excluded.revision,state=excluded.state,reason=excluded.reason,manual_title=excluded.manual_title
		WHERE (excluded.verified>=verified OR ?)
		AND (excluded.historical<historical OR (excluded.historical=historical AND excluded.observed_at>=observed_at))
		RETURNING id,generation`, rand.Text(), source.Agent, source.Entry, source.id(), p.SessionID,
		now, now, p.ObservedAt, p.Historical, p.Verified, p.Revision, p.State, p.Reason, p.ManualTitle, p.Authoritative).Scan(&id, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		// A historical page may establish the first verified identity after a live sighting.
		// Keep the live revision/state and refuse to replace a previously verified binding.
		if p.NativeID == "" {
			return nil
		}
		err = tx.QueryRowContext(ctx, `SELECT id,generation FROM session_registry WHERE source_id=? AND source_session=?`,
			source.id(), p.SessionID).Scan(&id, &generation)
		if err == nil && generation != 0 {
			return nil
		}
	}
	if err != nil || p.NativeID == "" {
		return err
	}
	return storeRegistrationBinding(ctx, tx, id, generation, p, now)
}

func storeRegistrationBinding(ctx context.Context, tx *sql.Tx, id, generation int64, p SessionSighting, now int64) error {
	if generation > 0 {
		var scope, native, account string
		if err := tx.QueryRowContext(ctx, `SELECT scope,native_id,pi_account FROM session_registration_bindings
			WHERE registry_id=? AND generation=? AND ended_at IS NULL`, id, generation).Scan(&scope, &native, &account); err != nil {
			return err
		}
		if scope == p.NativeScope && native == p.NativeID {
			if p.PiAccount != "" && account != p.PiAccount {
				if account != "" {
					return ErrRegistrationStale
				}
				_, err := tx.ExecContext(ctx, `UPDATE session_registration_bindings SET pi_account=? WHERE registry_id=? AND generation=? AND ended_at IS NULL AND pi_account=''`, p.PiAccount, id, generation)
				return err
			}
			return nil
		}
		if p.Historical || generation != p.PreviousGeneration || scope != p.NativeScope && scope != p.PreviousNativeScope {
			return ErrRegistrationStale
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session_registration_bindings SET ended_at=? WHERE registry_id=? AND generation=?`, now, id, generation); err != nil {
			return err
		}
	} else if p.PreviousGeneration != 0 {
		return ErrRegistrationStale
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_registration_bindings(registry_id,generation,scope,native_id,started_at,pi_account) VALUES(?,?,?,?,?,?)`, id, generation+1, p.NativeScope, p.NativeID, now, p.PiAccount); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE session_registry SET generation=? WHERE id=?`, generation+1, id)
	return err
}

// CheckSessionBinding is a generation fence for future registry-driven writes.
// It consults the existing naming lock on the exact scoped binding.
func (e *Engine) CheckSessionBinding(ctx context.Context, key string, generation, protectionEpoch int64, nativeScope, nativeID, revision string) error {
	var allowed bool
	err := e.reader().QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM session_registry r JOIN session_registration_bindings b ON b.registry_id=r.id AND b.generation=r.generation
		JOIN ingress_observations o ON o.agent=r.agent AND o.session_id=b.native_id AND o.scope=b.scope
		JOIN sessions s ON s.agent=o.agent AND s.session_id=o.session_id
		WHERE r.session_key=? AND r.generation=? AND b.scope=? AND b.native_id=? AND b.ended_at IS NULL
		AND r.verified=1 AND r.historical=0 AND r.state='ready' AND r.revision=s.revision AND r.revision=?
		AND s.manual=0 AND s.protection_reason='' AND s.protection_epoch=?
		AND NOT EXISTS(SELECT 1 FROM session_registration_bindings old
			JOIN ingress_observations own ON own.agent=r.agent AND own.session_id=old.native_id AND own.scope=old.scope
			JOIN sessions hs ON hs.agent=own.agent AND hs.session_id=own.session_id
			WHERE old.registry_id=r.id AND old.ended_at IS NOT NULL AND (hs.manual=1 OR hs.protection_reason<>'')))`,
		key, generation, nativeScope, nativeID, revision, protectionEpoch).Scan(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrRegistrationStale
	}
	return nil
}
