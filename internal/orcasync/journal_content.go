package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf16"
)

type journalReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type journalRound struct {
	epoch, userID, turnID, prompt, reply string
	userOrdinal                          int64
}

// 回合、提问和回答必须在同一快照、同一 epoch。不可用相邻行或 lastTurn 的截断预览代替正文。
func readJournalRound(ctx context.Context, q journalReader, host string, at int64) (journalRound, error) {
	var r journalRound
	var count int
	var user, answer []byte
	err := q.QueryRowContext(ctx, `SELECT count(*),t.epoch,t.opener_item_id,t.provider_turn_id,u.ordinal,u.payload_json,a.payload_json
 FROM journal_items t
 JOIN journal_items u ON u.session_id=t.session_id AND u.epoch=t.epoch AND u.item_id=t.opener_item_id
 JOIN journal_items a ON a.session_id=t.session_id AND a.epoch=t.epoch AND a.turn_item_id=t.item_id
 WHERE t.session_id=? AND t.kind='turn' AND t.lifecycle_state='completed' AND t.turn_completed_at=?
 AND t.hidden=0 AND u.hidden=0 AND a.hidden=0 AND t.root=1 AND u.root=1 AND a.root=1
 AND t.turn_id=t.provider_turn_id AND t.item_id=json_extract(t.payload_json,'$.itemId')
 AND t.opener_item_id=json_extract(t.payload_json,'$.body.userItemId')
 AND t.turn_id=json_extract(t.payload_json,'$.body.turnId') AND json_extract(t.payload_json,'$.body.outcome')='success'
 AND u.kind='message' AND u.message_role='user' AND u.prompt=1 AND u.ordinal<t.ordinal
 AND u.item_id=json_extract(u.payload_json,'$.itemId')
 AND a.kind='message' AND a.message_role='assistant' AND a.assistant_prose=1 AND a.ordinal>t.ordinal
 AND a.item_id=json_extract(a.payload_json,'$.itemId') AND t.item_id=json_extract(a.payload_json,'$.turnScope.turnItemId')
 AND length(u.payload_json)<=1048576 AND length(a.payload_json)<=1048576`, host, at).
		Scan(&count, &r.epoch, &r.userID, &r.turnID, &r.userOrdinal, &user, &answer)
	if err != nil {
		return r, err
	}
	r.prompt, r.reply = journalText(user, "user"), journalText(answer, "assistant")
	if count != 1 || r.epoch == "" || r.userID == "" || r.turnID == "" || r.prompt == "" || r.reply == "" {
		return journalRound{}, ErrNativeStale
	}
	return r, nil
}

func journalText(raw []byte, role string) string {
	var item struct {
		Body struct {
			Kind, Role string
			Blocks     []struct{ Type, Text string }
		}
	}
	if json.Unmarshal(raw, &item) != nil || item.Body.Kind != "message" || item.Body.Role != role {
		return ""
	}
	var parts []string
	for _, block := range item.Body.Blocks {
		if block.Type != "text" {
			return ""
		}
		parts = append(parts, block.Text)
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

var journalLines = regexp.MustCompile(`[\r\n]+`)

// 宿主以 JS 字符串单位保存 200 字预览。完整内容另与原生问答逐字核对。
func journalPreview(text string) string {
	flat := journalLines.ReplaceAllString(text, " ")
	units := utf16.Encode([]rune(flat))
	if len(units) > 200 {
		return string(utf16.Decode(units[:200]))
	}
	return flat
}

func (r journalRound) matches(record orcaRegistryRecord) bool {
	return journalPreview(r.prompt) == record.LastTurn.Prompt && journalPreview(r.reply) == record.LastTurn.Reply
}

func verifiedACPRound(ctx context.Context, q journalReader, host, native string, at int64, record orcaRegistryRecord) (journalRound, int64, error) {
	start, err := acpJournalStart(ctx, q, host, native, at)
	if err != nil {
		return journalRound{}, 0, err
	}
	r, err := readJournalRound(ctx, q, host, at)
	if err != nil {
		return journalRound{}, 0, err
	}
	token, ok := strings.CutPrefix(r.userID, "orca:")
	if !ok || token == "" || r.turnID != "p:"+native+":prompt%3A"+token || !r.matches(record) {
		return journalRound{}, 0, ErrNativeStale
	}
	return r, start, nil
}
