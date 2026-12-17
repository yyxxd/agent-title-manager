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

// 固定版本的宿主将用户命名标为 user。缺少来源本身不构成证明，还须首条提交凭据和原生回合对应。
func (r journalRound) provesInitialName(ctx context.Context, q journalReader, host ordinaryChatRecord, native string) (bool, error) {
	if host.Turns != 1 || r.userOrdinal != 1 || !r.matches(host.orcaRegistryRecord) || len(host.Name.ConversationNameSource) != 0 ||
		len(host.Name.CustomLabel) != 0 || host.ForkedFrom != nil || host.ProviderContextBoundary != nil || host.LegacyAlias != nil {
		return false, nil
	}
	candidate := host.witnessedName()
	if !validTitle(candidate.title) {
		return false, nil
	}
	switch host.Provider {
	case "codex":
		if candidate.providerPresent || candidate.title != r.prompt || r.turnID != host.NativeRevision {
			return false, nil
		}
	case "antigravity":
		if candidate.providerID != native || candidate.providerTitle != candidate.title {
			return false, nil
		}
	default:
		return false, nil
	}
	var count int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM journal_submission_attempts s
 JOIN agent_session_command_receipts c ON c.session_id=s.session_id AND c.status='accepted'
 AND c.method IN ('agentSession.create','agentSession.send') AND json_extract(c.result_json,'$.kind')='journal-row'
 AND json_extract(c.result_json,'$.epoch')=s.epoch AND json_extract(c.result_json,'$.sequence')=s.attempt_sequence
 WHERE s.session_id=? AND s.epoch=? AND s.item_id=? AND s.item_id='orca:'||s.message_id
 AND s.current=1 AND s.dispatch_state='accepted' AND s.attempt_sequence=1
 AND c.accepted_at BETWEEN ? AND ? AND (c.method<>'agentSession.create' OR c.accepted_at=?)
 AND json_extract(s.admission_body_json,'$.role')='user' AND json_array_length(s.admission_body_json,'$.blocks')=1
 AND json_extract(s.admission_body_json,'$.blocks[0].type')='text' AND json_extract(s.admission_body_json,'$.blocks[0].text')=?
 AND (?<>'codex' OR (s.codex_thread_id=? AND s.codex_turn_id=?))
 AND NOT EXISTS(SELECT 1 FROM journal_items j WHERE j.session_id=s.session_id AND
 ((j.kind='turn' AND j.provider_turn_id IS NOT ?) OR (j.kind='message' AND j.message_role='user' AND j.item_id<>s.item_id)))`,
		host.SessionID, r.epoch, r.userID, host.CreatedAt, host.LastTurn.At, host.CreatedAt, r.prompt, host.Provider, native, r.turnID, r.turnID).Scan(&count)
	return count == 1, err
}
