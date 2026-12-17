package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func roundDigest(prompt, reply string) string {
	prompt, reply = strings.TrimSpace(prompt), strings.TrimSpace(reply)
	if prompt == "" || reply == "" {
		return ""
	}
	return engine.DigestTitle(prompt) + engine.DigestTitle(reply)
}

// AGY 的 created_at 是生成开始时间。宿主完成时间必须唯一对应同一原生会话的成功回合。
func acpJournalStart(ctx context.Context, q journalReader, orca, native string, at int64) (int64, error) {
	var turn string
	var raw []byte
	var count int
	err := q.QueryRowContext(ctx, `SELECT count(*),provider_turn_id,payload_json FROM journal_items
 WHERE session_id=? AND kind='turn' AND lifecycle_state='completed' AND turn_completed_at=?`, orca, at).Scan(&count, &turn, &raw)
	if err != nil {
		return 0, err
	}
	var j struct {
		Body struct {
			Kind, State, Outcome, TurnID string
			StartedAt, CompletedAt       int64
		}
	}
	token, valid := strings.CutPrefix(turn, "p:"+native+":prompt%3A")
	if count != 1 || !valid || token == "" || len(raw) > 1<<20 || json.Unmarshal(raw, &j) != nil {
		return 0, ErrNativeStale
	}
	b := j.Body
	if b.Kind != "turn" || b.State != "completed" || b.Outcome != "success" || b.TurnID != turn || b.CompletedAt != at || b.StartedAt <= 0 || b.StartedAt > at {
		return 0, ErrNativeStale
	}
	return b.StartedAt, nil
}

func (s *settlement) verifyRound(ctx context.Context, db *sql.DB, r orcaRegistryRecord) bool {
	if r.LastTurn.Prompt == "" && r.LastTurn.Reply == "" {
		return true
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	defer tx.Rollback()
	round, start, err := verifiedACPRound(ctx, tx, s.Orca, s.Native, s.At, r)
	if err != nil {
		return false
	}
	s.StartedAt = start
	s.RoundContent = roundDigest(round.prompt, round.reply)
	if s.RoundContent == "" {
		return false
	}
	return tx.Commit() == nil
}

type settlement struct {
	Orca           string `json:"orca"`
	Native         string `json:"native"`
	Root           string `json:"root"`
	TitleRoot      string `json:"titleRoot,omitempty"`
	Scope          string `json:"scope,omitempty"`
	TranscriptFile string `json:"transcriptFile,omitempty"`
	At             int64  `json:"at"`
	StartedAt      int64  `json:"startedAt,omitempty"`
	RoundContent   string `json:"roundContent,omitempty"`
}
