package engine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"time"

	"modernc.org/sqlite"
)

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("atm_digest", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if value, ok := args[0].(string); ok {
			return DigestTitle(value), nil
		}
		return nil, nil
	})
}

type registryCursor struct {
	FirstSeenAt int64  `json:"firstSeenAt"`
	SessionKey  string `json:"sessionKey"`
}

type registryListRequest struct {
	Limit  int             `json:"limit"`
	Agent  string          `json:"agent"`
	Entry  string          `json:"entry"`
	Source string          `json:"sourceId"`
	State  string          `json:"state"`
	Query  string          `json:"query"`
	View   string          `json:"view"`
	Before *registryCursor `json:"before"`
}

type registryRecord struct {
	registryCursor
	Agent          string           `json:"agent"`
	Entry          string           `json:"entry"`
	SourceID       string           `json:"sourceId,omitempty"`
	LastSeenAt     int64            `json:"lastSeenAt"`
	Historical     bool             `json:"historical"`
	Generation     int64            `json:"generation"`
	Verified       bool             `json:"verified"`
	Revision       string           `json:"revision"`
	State          string           `json:"state"`
	Reason         string           `json:"reason"`
	Title          string           `json:"title"`
	Protection     string           `json:"protection"`
	Locked         bool             `json:"locked"`
	EventID        string           `json:"eventId,omitempty"`
	NamingStatus   string           `json:"namingStatus"`
	NamingReason   string           `json:"namingReason"`
	NativeStatus   string           `json:"nativeStatus"`
	OrcaStatus     string           `json:"orcaStatus"`
	OrcaTitle      string           `json:"orcaTitle,omitempty"`
	PriorOrcaWrite bool             `json:"priorOrcaWrite,omitempty"`
	RecoveryStatus string           `json:"recoveryStatus,omitempty"`
	InboxReason    string           `json:"inboxReason,omitempty"`
	SuggestedTitle string           `json:"suggestedTitle,omitempty"`
	Actions        []registryAction `json:"actions"`
	Attempts       []attemptRecord  `json:"attempts"`
	SessionID      string           `json:"sessionId,omitempty"`
	Kind           string           `json:"kind,omitempty"`
	IdentityName   string           `json:"identityName,omitempty"`
	OrcaOrigin     string           `json:"orcaTitleOrigin,omitempty"`
	SyncError      string           `json:"syncError,omitempty"`
	Failure        *failureReason   `json:"failure,omitempty"`
	orcaID         string
	id             int64
	namingID       string
	account        string
}

type registryList struct {
	Items          []registryRecord `json:"items"`
	Total          int              `json:"total"`
	AttentionCount int              `json:"attentionCount"`
	Next           *registryCursor  `json:"next,omitempty"`
}

const registryFields = `id,session_key,source_id,agent,entry,first_seen,last_seen,historical,
	generation,verified,revision,state,reason,title,protection,locked,event_id,naming_status,orca_status,naming_reason,native_status,naming_id,
	inbox_reason,suggested_title,public_id,kind,orca_id,orca_origin,sync_error,failure_code,failure_length,failure_limit,recovery_status,orca_title,scoped_account,prior_orca_write`

func scanRegistryRecord(scanner interface{ Scan(...any) error }) (registryRecord, error) {
	var r registryRecord
	var failure failureReason
	err := scanner.Scan(&r.id, &r.SessionKey, &r.SourceID, &r.Agent, &r.Entry, &r.FirstSeenAt, &r.LastSeenAt, &r.Historical,
		&r.Generation, &r.Verified, &r.Revision, &r.State, &r.Reason, &r.Title, &r.Protection, &r.Locked, &r.EventID, &r.NamingStatus,
		&r.OrcaStatus, &r.NamingReason, &r.NativeStatus, &r.namingID, &r.InboxReason, &r.SuggestedTitle, &r.SessionID,
		&r.Kind, &r.orcaID, &r.OrcaOrigin, &r.SyncError, &failure.Code, &failure.Length, &failure.Limit, &r.RecoveryStatus, &r.OrcaTitle, &r.account, &r.PriorOrcaWrite)
	sanitizeRegistryRecord(&r, failure)
	r.Actions = []registryAction{}
	r.Attempts = []attemptRecord{}
	if r.OrcaStatus == "" {
		r.OrcaStatus = "unobserved"
	}
	return r, err
}

// 真实的操作、锁和失败优先于扫描时间。无正文的登记不会挤占对话列表。
const registryConversation = `(locked OR attention OR event_id<>'' OR title<>'' OR orca_title<>''
	OR (NOT historical AND verified AND state IN ('ready','protected') AND revision<>''))`

func (e *Engine) registryRecords(ctx context.Context, p registryListRequest) (registryList, error) {
	if !validString(p.Query, 256) || p.Source != "" && !registrationScope.MatchString(p.Source) ||
		p.Before != nil && (!validString(p.Before.SessionKey, 1200) || p.Before.FirstSeenAt < 0) {
		return registryList{}, errors.New("会话列表参数无效")
	}
	ctx, cancel := readContext(ctx)
	defer cancel()
	limit := p.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return transact(ctx, e.reader(), func(tx *sql.Tx) (registryList, error) {
		value := registryList{Items: []registryRecord{}}
		where := ` WHERE (?='' OR agent=?) AND ((?='' OR entry=?) AND (?='' OR source_id=?)
			OR (alias_source IS NOT NULL AND ? IN ('','native') AND (?='' OR alias_source=?)))
			AND (?='' OR state=?) AND (?='' OR instr(atm_lower(title),?)>0 OR instr(atm_lower(revision),?)>0
			OR (public_id NOT GLOB '*[^A-Za-z0-9_-]*' AND instr(atm_lower(public_id),?)>0)
			OR instr(atm_lower(orca_title),?)>0 OR instr(atm_lower(alias_revision),?)>0
			OR (source_session NOT GLOB '*[^A-Za-z0-9_-]*' AND instr(atm_lower(source_session),?)>0) OR (alias_source IS NOT NULL AND instr(atm_lower(scoped_id),?)>0)
			OR instr(atm_lower(agent),?)>0 OR (agent='claude' AND instr('claude code',?)>0)
			OR EXISTS(SELECT 1 FROM events se LEFT JOIN attempts a ON a.event_id=se.id AND a.agent=se.agent
				WHERE se.agent=projected.agent AND se.session_id=projected.naming_id
				AND (projected.id=0 OR projected.event_id<>'')
				AND (instr(atm_lower(se.base),?)>0 OR instr(atm_lower(se.title),?)>0 OR instr(atm_lower(a.model),?)>0 OR instr(atm_lower(a.actual_model),?)>0)))`
		query := strings.ToLower(strings.TrimSpace(p.Query))
		args := []any{p.Agent, p.Agent, p.Entry, p.Entry, p.Source, p.Source, p.Entry, p.Source, p.Source, p.State, p.State,
			query, query, query, query, query, query, query,
			query, query, query, query, query, query, query}
		view := "1"
		switch p.View {
		case "", "all":
		case "conversations":
			view = registryConversation
		case "history":
			view = "historical AND NOT " + registryConversation
		case "observations":
			view = "NOT historical AND NOT " + registryConversation
		case "attention":
			view = "attention"
		case "changes":
			view = "has_change"
		case "locked":
			view = "locked"
		default:
			return value, errors.New("会话视图无效")
		}
		counts := registryRecordRows + " SELECT count(*) FILTER(WHERE " + view + "),count(*) FILTER(WHERE attention) FROM projected" + where
		if err := tx.QueryRowContext(ctx, counts, args...).Scan(&value.Total, &value.AttentionCount); err != nil {
			return value, err
		}
		where += " AND " + view
		if p.Before != nil {
			where += " AND (first_seen,session_key)<(?,?)"
			args = append(args, p.Before.FirstSeenAt, p.Before.SessionKey)
		}
		rows, err := tx.QueryContext(ctx, registryRecordRows+` SELECT `+registryFields+` FROM projected`+where+
			` ORDER BY first_seen DESC,session_key DESC LIMIT ?`, append(args, limit+1)...)
		if err != nil {
			return value, err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRegistryRecord(rows)
			if err != nil {
				return value, err
			}
			if len(value.Items) == limit {
				value.Next = &value.Items[limit-1].registryCursor
				break
			}
			value.Items = append(value.Items, r)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return value, err
		}
		return value, e.fillRegistryActions(ctx, tx, value.Items)
	})
}

type registryBinding struct {
	Generation int64  `json:"generation"`
	NativeID   string `json:"nativeId"`
	StartedAt  int64  `json:"startedAt"`
	EndedAt    *int64 `json:"endedAt"`
}

type registryDetail struct {
	Session  registryRecord    `json:"session"`
	Bindings []registryBinding `json:"bindings"`
	Changes  []recordChange    `json:"changes"`
	Attempts []attemptRecord   `json:"attempts"`
}

func (e *Engine) registrySessionDetail(ctx context.Context, key string) (registryDetail, error) {
	if key == "" || !validString(key, 1200) {
		return registryDetail{}, errors.New("会话标识无效")
	}
	ctx, cancel := readContext(ctx)
	defer cancel()
	return transact(ctx, e.reader(), func(tx *sql.Tx) (registryDetail, error) {
		value := registryDetail{Bindings: []registryBinding{}, Changes: []recordChange{}}
		r, err := scanRegistryRecord(tx.QueryRowContext(ctx, registryRecordRows+` SELECT `+registryFields+
			` FROM projected WHERE session_key=? OR alias_key=? OR id=(SELECT id FROM represented
				WHERE `+representedRegistryKey+`=? ORDER BY id LIMIT 1)
				ORDER BY session_key=? DESC LIMIT 1`, key, key, key, key))
		if err != nil {
			return value, err
		}
		items := []registryRecord{r}
		if err := e.fillRegistryActions(ctx, tx, items); err != nil {
			return value, err
		}
		value.Session = items[0]
		value.Attempts = value.Session.Attempts
		changes := []record{}
		if r.namingID != "" {
			changes = append(changes, record{Agent: r.Agent, SessionID: r.namingID})
		}
		rows, err := tx.QueryContext(ctx, `SELECT b.generation,b.native_id,b.started_at,b.ended_at,coalesce(o.session_id,'')
			FROM session_registration_bindings b JOIN session_registry r ON r.id=b.registry_id
   `+bindingHistory+`
			LEFT JOIN ingress_observations o ON o.agent=r.agent AND o.scope=b.scope AND o.session_id=b.native_id
			WHERE b.registry_id=? AND active.scope=? ORDER BY b.generation DESC LIMIT 100`, r.id, r.account)
		if err != nil {
			return value, err
		}
		defer rows.Close()
		seen := map[string]bool{r.namingID: true, "": true}
		for rows.Next() {
			var b registryBinding
			var namingID string
			if err := rows.Scan(&b.Generation, &b.NativeID, &b.StartedAt, &b.EndedAt, &namingID); err != nil {
				return value, err
			}
			value.Bindings = append(value.Bindings, b)
			if !seen[namingID] {
				changes = append(changes, record{Agent: r.Agent, SessionID: namingID})
				seen[namingID] = true
			}
		}
		if err := rows.Err(); err != nil {
			return value, err
		}
		// modernc SQLite may retain the read cursor's b-tree lock until Close.
		// Release it before issuing the change/history queries on this tx.
		if err := rows.Close(); err != nil {
			return value, err
		}
		if err := listChanges(ctx, tx, time.Local, changes); err != nil {
			return value, err
		}
		for _, item := range changes {
			value.Changes = append(value.Changes, item.Changes...)
		}
		err = value.addOrcaChanges(ctx, tx)
		return value, err
	})
}
