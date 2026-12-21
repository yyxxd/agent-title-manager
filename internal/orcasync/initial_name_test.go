package orcasync

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func nameFixture(t *testing.T, agent, prompt, title string, follow bool) (*sql.DB, ordinaryChatRecord) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	turn, next := "first-turn", "next-turn"
	if agent == "antigravity" {
		turn, next = "p:native:prompt%3Aabc", "p:native:prompt%3Axyz"
	}
	putJournalRound(t, db, "host", turn, prompt, "answer", 100, 200)
	exec(`CREATE TABLE agent_session_command_receipts(session_id,method,status,result_json,accepted_at);
 CREATE TABLE journal_queue_cards(session_id,epoch,message_id,state,payload_json);
 CREATE TABLE journal_submission_attempts(session_id,epoch,item_id,message_id,current,dispatch_state,attempt_sequence,admission_body_json,codex_thread_id,codex_turn_id,admission_family_id);
 INSERT INTO agent_session_command_receipts VALUES('host','agentSession.create','accepted','{"kind":"journal-row","epoch":"current","sequence":1}',10);`)
	exec(`INSERT INTO journal_submission_attempts VALUES('host','current','orca:abc','abc',1,'accepted',1,
 json_object('role','user','blocks',json_array(json_object('type','text','text',?))),'native',?,NULL)`, prompt, turn)
	var host ordinaryChatRecord
	host.SessionID, host.Turns, host.Provider, host.CreatedAt = "host", 1, agent, 10
	host.LastTurn.At, host.LastTurn.Prompt, host.LastTurn.Reply = 200, journalPreview(prompt), "answer"
	host.NativeRevision = turn
	host.Name.ConversationName, _ = json.Marshal(title)
	if agent == "antigravity" {
		if err := json.Unmarshal([]byte(`{"providerConversationTitle":{"providerSessionId":"native","title":"provider"}}`), &host.Name); err != nil {
			t.Fatal(err)
		}
	}
	if follow {
		putJournalRound(t, db, "other", next, "follow", "latest", 240, 300)
		exec(`UPDATE journal_items SET session_id='host',ordinal=ordinal+4,
 item_id=replace(replace(replace(item_id,'abc','xyz'),'turn','second'),'answer','second-answer'),opener_item_id=replace(opener_item_id,'abc','xyz'),
 turn_item_id=replace(turn_item_id,'turn','second'),payload_json=replace(replace(payload_json,'orca:abc','orca:xyz'),'"itemId":"turn"','"itemId":"second"')
 WHERE session_id='other';
 UPDATE journal_items SET payload_json=replace(replace(payload_json,'"turnItemId":"turn"','"turnItemId":"second"'),'"itemId":"answer"','"itemId":"second-answer"') WHERE ordinal>4;
 INSERT INTO agent_session_command_receipts VALUES('host','agentSession.send','accepted','{"kind":"queued-draft","messageId":"draft"}',50);
 INSERT INTO journal_queue_cards VALUES('host','current','draft','dispatched','{"consumedAs":"xyz","body":{"role":"user","blocks":[{"type":"text","text":"follow"}]}}');`)
		exec(`INSERT INTO journal_submission_attempts VALUES('host','current','orca:xyz','xyz',1,'accepted',16,'{"role":"user","blocks":[{"type":"text","text":"follow"}]}','native',?,'draft')`, next)
		host.Turns, host.LastTurn.At, host.LastTurn.Prompt, host.LastTurn.Reply, host.NativeRevision = 2, 300, "follow", "latest", next
	}
	return db, host
}

func assertNameProof(t *testing.T, db *sql.DB, host ordinaryChatRecord, want bool) {
	t.Helper()
	r, err := readJournalRound(t.Context(), db, host.SessionID, host.LastTurn.At)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.provesInitialName(t.Context(), db, host, "native")
	if err != nil || got != want {
		t.Fatalf("initial name proof = %t, want %t, err %v", got, want, err)
	}
}
func TestInitialNameDisplayRequiresWholeAdmission(t *testing.T) {
	prefix := strings.Repeat("字", 48)
	for _, c := range []struct{ prompt, title string }{
		{prefix[:47*3], prefix[:47*3]}, {prefix, prefix}, {prefix + "甲", prefix + "…"}, {prefix + "乙丙", prefix + "…"}, {strings.Repeat("字", 256), prefix + "…"},
		{"短句\r\n\n第二行", "短句 第二行"}, {strings.Repeat("字", 47) + "🌊海浪", strings.Repeat("字", 47) + "…"},
		{"🌊" + strings.Repeat("字", 47), "🌊" + strings.Repeat("字", 46) + "…"},
		{strings.Repeat("a", 24) + " " + strings.Repeat("b", 30), strings.Repeat("a", 24) + "…"},
	} {
		t.Run(c.title, func(t *testing.T) {
			db, h := nameFixture(t, "codex", c.prompt, c.title, false)
			assertNameProof(t, db, h, true)
			h.Name.ConversationName, _ = json.Marshal(c.title + "?")
			assertNameProof(t, db, h, false)
			h.Name.ConversationName, _ = json.Marshal(c.title)
			if _, err := db.Exec(`UPDATE journal_submission_attempts SET admission_body_json=json_set(admission_body_json,'$.blocks[0].text',?)`, c.prompt+"别的意图"); err != nil {
				t.Fatal(err)
			}
			assertNameProof(t, db, h, false)
		})
	}
}
func TestInitialNameWithQueuedFollowUp(t *testing.T) {
	for _, agent := range []string{"codex", "antigravity"} {
		t.Run(agent, func(t *testing.T) {
			db, h := nameFixture(t, agent, "provider", "provider", true)
			assertNameProof(t, db, h, true)
			for _, change := range []string{
				"UPDATE journal_queue_cards SET state='pending'",
				"UPDATE journal_queue_cards SET payload_json=json_set(payload_json,'$.consumedAs','another')",
				"DELETE FROM agent_session_command_receipts WHERE method='agentSession.send'",
				"UPDATE journal_submission_attempts SET current=0 WHERE attempt_sequence=1",
				"UPDATE journal_items SET epoch='previous' WHERE ordinal<4",
				"UPDATE journal_items SET hidden=1 WHERE ordinal=1",
				"UPDATE journal_items SET lifecycle_state='failed' WHERE ordinal=2",
				"INSERT INTO journal_items SELECT * FROM journal_items WHERE ordinal=2",
				"UPDATE journal_submission_attempts SET admission_body_json=json_set(admission_body_json,'$.blocks[0].text','wrong') WHERE attempt_sequence=16",
			} {
				if _, err := db.Exec("SAVEPOINT negative;" + change); err != nil {
					t.Fatal(err)
				}
				assertNameProof(t, db, h, false)
				if _, err := db.Exec("ROLLBACK TO negative; RELEASE negative"); err != nil {
					t.Fatal(err)
				}
			}
			h.Name.ConversationNameSource = json.RawMessage(`"user"`)
			assertNameProof(t, db, h, false)
		})
	}
}
