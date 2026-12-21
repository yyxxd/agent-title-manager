package orcasync

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf16"
)

// 仅用于已固定的 Orca 版本。按 UTF-16 截断，不能切开代理对。
func clipJS(units []uint16, limit int) []uint16 {
	if len(units) <= limit {
		return units
	}
	if utf16.IsSurrogate(rune(units[limit-1])) && units[limit-1] < 0xdc00 {
		limit--
	}
	return units[:limit]
}

// 重建宿主首句占位名。这个有损投影仅用于比对显示值，不能证明标题来源。
func initialPromptTitle(prompt string) string {
	input := string(utf16.Decode(clipJS(utf16.Encode([]rune(strings.TrimSpace(prompt))), 4000)))
	if strings.IndexFunc(input, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
		return ""
	}
	fields := strings.FieldsFunc(input, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d'
	})
	title := strings.Join(fields, " ")
	units := utf16.Encode([]rune(title))
	if len(units) > 200 {
		title = strings.TrimRight(string(utf16.Decode(clipJS(units, 200))), " \u200c\u200d")
		units = utf16.Encode([]rune(title))
	}
	const width = 48
	if len(units) <= width {
		return title
	}
	visible := clipJS(units, width)
	for i := len(visible) - 1; i >= width/2; i-- {
		if visible[i] == ' ' {
			visible = visible[:i]
			break
		}
	}
	return string(utf16.Decode(visible)) + "…"
}

// 标题来源看首次接收，命名内容和写入版本看最新结算。二者必须在同一事务、同一会话与 epoch。
func (r journalRound) provesInitialName(ctx context.Context, q journalReader, host ordinaryChatRecord, native string) (bool, error) {
	if host.Turns < 1 || !r.matches(host.orcaRegistryRecord) || len(host.Name.ConversationNameSource) != 0 ||
		len(host.Name.CustomLabel) != 0 || host.ForkedFrom != nil || host.ProviderContextBoundary != nil || host.LegacyAlias != nil {
		return false, nil
	}
	candidate := host.witnessedName()
	if !validTitle(candidate.title) {
		return false, nil
	}
	switch host.Provider {
	case "codex":
		if candidate.providerPresent || r.turnID != host.NativeRevision {
			return false, nil
		}
	case "antigravity":
		if candidate.providerID != native || candidate.providerTitle != candidate.title {
			return false, nil
		}
	default:
		return false, nil
	}
	var firstAt int64
	var verified bool
	err := q.QueryRowContext(ctx, initialNameAdmissions, host.SessionID, r.epoch, host.CreatedAt, host.Provider, native, host.LastTurn.At, r.userID, r.turnID, host.Turns).Scan(&firstAt, &verified)
	if err != nil || !verified {
		return false, err
	}
	first := r
	if firstAt != host.LastTurn.At {
		first, err = readJournalRound(ctx, q, host.SessionID, firstAt)
		if err != nil {
			return false, err
		}
	}
	return first.userOrdinal == 1 && first.epoch == r.epoch && (host.Provider != "codex" || candidate.title == initialPromptTitle(first.prompt)), nil
}

// 直接发送以 epoch 和提交序号关联，忙时排队需从草稿回执经 dispatched 卡片追到实际消息。
// 所有用户消息和回合都必须一一对应，不能用前缀、末轮预览或相邻消息推断第一条提问。
const initialNameAdmissions = `WITH admitted AS (
 SELECT u.ordinal,u.item_id,t.provider_turn_id,t.turn_completed_at,s.attempt_sequence
 FROM journal_items u
 JOIN journal_items t ON t.session_id=u.session_id AND t.epoch=u.epoch AND t.opener_item_id=u.item_id
 JOIN journal_submission_attempts s ON s.session_id=u.session_id AND s.epoch=u.epoch AND s.item_id=u.item_id
 LEFT JOIN journal_queue_cards d ON d.session_id=s.session_id AND d.epoch=s.epoch AND d.message_id=s.admission_family_id
 JOIN agent_session_command_receipts c ON c.session_id=s.session_id AND c.status='accepted'
 AND c.accepted_at BETWEEN ?3 AND t.turn_completed_at
 AND ((c.method IN ('agentSession.create','agentSession.send') AND json_extract(c.result_json,'$.kind')='journal-row'
  AND (c.method='agentSession.send' OR (c.accepted_at=?3 AND u.ordinal=1))
  AND json_extract(c.result_json,'$.epoch')=s.epoch AND json_extract(c.result_json,'$.sequence')=s.attempt_sequence)
 OR (u.ordinal>1 AND c.method='agentSession.send' AND json_extract(c.result_json,'$.kind')='queued-draft'
  AND json_extract(c.result_json,'$.messageId')=d.message_id AND d.state='dispatched'
  AND json_extract(d.payload_json,'$.consumedAs')=s.message_id
  AND json_extract(d.payload_json,'$.body.blocks')=json_extract(s.admission_body_json,'$.blocks')))
 WHERE u.session_id=?1 AND u.epoch=?2 AND u.kind='message' AND u.message_role='user' AND u.prompt=1
 AND u.hidden=0 AND u.root=1 AND t.hidden=0 AND t.root=1 AND t.kind='turn' AND t.lifecycle_state='completed'
 AND t.turn_completed_at=CAST(t.turn_completed_at AS INTEGER) AND u.ordinal<t.ordinal AND t.turn_id=t.provider_turn_id AND t.turn_completed_at BETWEEN ?3 AND ?6
 AND json_extract(t.payload_json,'$.body.outcome')='success'
 AND s.item_id='orca:'||s.message_id AND s.current=1 AND s.dispatch_state='accepted'
 AND ((u.ordinal=1 AND s.attempt_sequence=1) OR (u.ordinal>1 AND s.attempt_sequence>1))
 AND json_extract(s.admission_body_json,'$.role')='user' AND json_array_length(s.admission_body_json,'$.blocks')=1
 AND json_extract(s.admission_body_json,'$.blocks[0].type')='text'
 AND json_extract(s.admission_body_json,'$.blocks[0].text')=json_extract(u.payload_json,'$.body.blocks[0].text')
 AND json_array_length(u.payload_json,'$.body.blocks')=1
 AND ((?4='codex' AND s.codex_thread_id=?5 AND s.codex_turn_id=t.provider_turn_id)
  OR (?4='antigravity' AND t.provider_turn_id='p:'||?5||':prompt%3A'||s.message_id))
)
 SELECT CAST(coalesce(min(turn_completed_at),0) AS INTEGER),
 count(*)>0 AND min(count(*),3)=?9 AND count(*)=count(DISTINCT item_id)
 AND count(*)=count(DISTINCT provider_turn_id) AND count(*)=count(DISTINCT attempt_sequence)
 AND count(*)=count(DISTINCT turn_completed_at)
 AND count(*)=(SELECT count(*) FROM journal_items WHERE session_id=?1 AND kind='turn')
 AND count(*)=(SELECT count(*) FROM journal_items WHERE session_id=?1 AND kind='message' AND message_role='user')
 AND count(*)=(SELECT count(*) FROM agent_session_command_receipts WHERE session_id=?1 AND status='accepted'
  AND method IN ('agentSession.create','agentSession.send') AND json_extract(result_json,'$.kind') IN ('journal-row','queued-draft'))
 AND min(turn_completed_at)=max(CASE WHEN ordinal=1 THEN turn_completed_at END)
 AND max(ordinal)=max(CASE WHEN item_id=?7 AND provider_turn_id=?8 AND turn_completed_at=?6 THEN ordinal END)
 FROM admitted`
