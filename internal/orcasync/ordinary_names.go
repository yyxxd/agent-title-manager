package orcasync

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

const ordinaryNameContinuity = 2500 * time.Millisecond

type ordinaryNameObservation struct {
	id, agent, birth, title, source, link string
	providerID, providerTitle             string
	providerPresent                       bool
	turns                                 int
	createdAt                             int64
}

type ordinaryNameState struct {
	row                          ordinaryNameObservation
	proven, lost                 bool
	providerProven, providerLost bool
}

type ordinaryNameWatch struct {
	mu      sync.Mutex
	host    string
	seen    time.Time
	started int64
	states  map[string]ordinaryNameState
}

func (w *ordinaryNameWatch) observe(host string, now time.Time, rows []ordinaryNameObservation) {
	w.mu.Lock()
	defer w.mu.Unlock()
	continuous := host == w.host && now.After(w.seen) && now.Sub(w.seen) <= ordinaryNameContinuity
	if !continuous || len(w.states) > 256 {
		w.states = make(map[string]ordinaryNameState)
		w.started = now.UnixMilli()
	}
	for _, row := range rows {
		if row.createdAt < w.started {
			continue
		}
		prior, exists := w.states[row.id]
		w.states[row.id] = trackOrdinaryName(prior, exists, row)
	}
	present := make(map[string]bool, len(rows))
	for _, row := range rows {
		present[row.id] = true
	}
	for id, state := range w.states {
		if !present[id] {
			state.lost = true
			w.states[id] = state
		}
	}
	w.host, w.seen = host, now
}

func trackOrdinaryName(prior ordinaryNameState, exists bool, row ordinaryNameObservation) ordinaryNameState {
	state := ordinaryNameState{row: row}
	if row.source != "" || row.turns < 0 || row.turns > 2 {
		state.lost = true
		return state
	}
	if !exists {
		state.lost = row.turns != 0 || row.title != ""
		state.providerLost = row.providerPresent
		return state
	}
	if prior.lost || prior.row.birth != row.birth || prior.row.agent != row.agent ||
		prior.row.link != "" && prior.row.link != row.link || row.turns < prior.row.turns || row.turns-prior.row.turns > 1 {
		state.lost = true
		return state
	}
	state.proven = (prior.proven || row.turns == 1) && row.link != "" && validTitle(row.title)
	state.providerLost = prior.providerLost || prior.providerProven &&
		(row.providerID != prior.row.providerID || row.providerTitle != prior.row.providerTitle)
	state.providerProven = !state.providerLost && (prior.providerProven ||
		row.agent == "antigravity" && row.turns == 1 && state.proven && nativeID.MatchString(row.providerID) &&
			row.providerPresent && validTitle(row.providerTitle) && row.providerTitle == row.title)
	return state
}

func (w *ordinaryNameWatch) proves(host string, now time.Time, row ordinaryNameObservation) bool {
	proven, _ := w.proof(host, now, row)
	return proven
}

func (w *ordinaryNameWatch) proof(host string, now time.Time, row ordinaryNameObservation) (bool, bool) {
	if w == nil {
		return false, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	state := w.states[row.id]
	proven := w.host == host && !now.Before(w.seen) && now.Sub(w.seen) <= ordinaryNameContinuity && state.proven && !state.lost && state.row == row
	return proven, proven && state.providerProven
}

const ordinaryCompletedTurns = `(SELECT count(*) FROM (SELECT 1 FROM journal_items j WHERE j.session_id=r.session_id
	AND j.kind='turn' AND j.lifecycle_state='completed' LIMIT 3))`

func readOrdinaryNameObservations(ctx context.Context, path string, startedAt int64, now time.Time) ([]ordinaryNameObservation, error) {
	db, err := openOrcaDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT r.session_id,json_extract(record_json,'$.provider'),json_extract(record_json,'$.createdAt'),
		json_extract(record_json,'$.location.workspaceId'),coalesce(json_extract(record_json,'$.accountHome.path'),''),
		coalesce(json_extract(record_json,'$.conversationName'),''),coalesce(json_type(record_json,'$.conversationNameSource'),''),
		coalesce(json_extract(record_json,'$.providerHandleChain[0].linkId'),''),
		coalesce(json_extract(record_json,'$.providerConversationTitle.providerSessionId'),''),
		coalesce(json_extract(record_json,'$.providerConversationTitle.title'),''),
		json_type(record_json,'$.providerConversationTitle') IS NOT NULL, `+ordinaryCompletedTurns+`
		FROM agent_session_records r WHERE CASE WHEN json_valid(record_json) THEN (
		json_extract(record_json,'$.schemaVersion')=2 AND json_extract(record_json,'$.sessionId')=r.session_id
		AND json_extract(record_json,'$.provider') IN ('codex','claude','antigravity')
		AND json_extract(record_json,'$.location.executionHostId')='local' AND json_extract(record_json,'$.location.workspaceKind') IN ('folder','git-worktree')
		AND json_extract(record_json,'$.createdAt')>? AND json_extract(record_json,'$.createdAt')<=?
		AND json_array_length(record_json,'$.providerHandleChain') BETWEEN 0 AND 1
		AND (json_array_length(record_json,'$.providerHandleChain')=0 OR json_extract(record_json,'$.providerHandleChain[0].origin')='created')
		AND json_type(record_json,'$.customLabel') IS NULL AND json_type(record_json,'$.legacyAlias') IS NULL
		AND json_type(record_json,'$.providerContextBoundary') IS NULL
		AND (json_type(record_json,'$.conversationName') IS NULL OR json_type(record_json,'$.conversationName')='text')
		) ELSE 0 END LIMIT 129`, max(startedAt, now.Add(-10*time.Minute).UnixMilli()), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	observed := make([]ordinaryNameObservation, 0)
	for rows.Next() {
		var row ordinaryNameObservation
		var workspace, account string
		var created int64
		if err := rows.Scan(&row.id, &row.agent, &created, &workspace, &account, &row.title, &row.source, &row.link,
			&row.providerID, &row.providerTitle, &row.providerPresent, &row.turns); err != nil {
			return nil, err
		}
		row.birth = ordinaryNameBirth(workspace, account, created)
		row.createdAt = created
		observed = append(observed, row)
	}
	if len(observed) > 128 {
		return nil, ErrUnavailable
	}
	return observed, rows.Err()
}

func ordinaryNameBirth(workspace, account string, created int64) string {
	return engine.DigestTitle(workspace + "\x00" + account + "\x00" + strconv.FormatInt(created, 10))
}

func (r ordinaryChatRecord) witnessedName() ordinaryNameObservation {
	var title string
	_ = json.Unmarshal(r.Name.ConversationName, &title)
	row := ordinaryNameObservation{id: r.SessionID, agent: r.Provider, birth: ordinaryNameBirth(r.Workspace, r.Account, r.CreatedAt),
		title: title, link: r.Link, turns: r.Turns, createdAt: r.CreatedAt}
	if provider := r.Name.ProviderConversationTitle; provider != nil {
		row.providerID, row.providerTitle, row.providerPresent = provider.ProviderSessionID, provider.Title, true
	}
	return row
}
