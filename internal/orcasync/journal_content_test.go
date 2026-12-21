package orcasync

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func putJournalRound(t *testing.T, db *sql.DB, id, turn, prompt, answer string, start, at int64) {
	t.Helper()
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS journal_items(
 session_id TEXT,kind TEXT,lifecycle_state TEXT,provider_turn_id TEXT,turn_completed_at REAL,payload_json TEXT,
 epoch TEXT DEFAULT 'current',item_id TEXT,opener_item_id TEXT,turn_item_id TEXT,turn_id TEXT,
 hidden INTEGER DEFAULT 0,root INTEGER DEFAULT 1,message_role TEXT,prompt INTEGER,ordinal INTEGER,assistant_prose INTEGER)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO journal_items(session_id,kind,lifecycle_state,provider_turn_id,turn_completed_at,payload_json,item_id,opener_item_id,turn_id,ordinal)
 VALUES(?1,'turn','completed',?2,?3,json_object('itemId','turn','body',json_object('kind','turn','state','completed','outcome','success','startedAt',?4,'completedAt',?3,'turnId',?2,'userItemId','orca:abc')),'turn','orca:abc',?2,2)`, id, turn, at, start)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO journal_items(session_id,kind,message_role,item_id,turn_item_id,ordinal,prompt,assistant_prose,payload_json) VALUES
 (?1,'message','user','orca:abc',NULL,1,1,0,json_object('itemId','orca:abc','body',json_object('kind','message','role','user','blocks',json_array(json_object('type','text','text',?2))))),
 (?1,'message','assistant','answer','turn',3,0,1,json_object('itemId','answer','turnScope',json_object('turnItemId','turn'),'body',json_object('kind','message','role','assistant','blocks',json_array(json_object('type','text','text',?3)))))`, id, prompt, answer)
	if err != nil {
		t.Fatal(err)
	}
}

func TestJournalLongAnswerDoesNotUsePreviewAsProof(t *testing.T) {
	prompt, reply := strings.Repeat("问", 208)+"甲", "开头\n\n"+strings.Repeat("答", 1680)+"乙"
	for _, change := range []string{"", "UPDATE journal_items SET hidden=1 WHERE message_role='user'", "UPDATE journal_items SET epoch='wrong' WHERE message_role='assistant'", "UPDATE journal_items SET opener_item_id='wrong' WHERE kind='turn'", "INSERT INTO journal_items SELECT * FROM journal_items WHERE message_role='assistant'"} {
		db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		putJournalRound(t, db, "host", "p:native:prompt%3Aabc", prompt, reply, 100, 200)
		if change != "" {
			if _, err := db.Exec(change); err != nil {
				t.Fatal(err)
			}
		}
		var record orcaRegistryRecord
		record.LastTurn.Prompt, record.LastTurn.Reply = strings.Repeat("问", 200), "开头 "+strings.Repeat("答", 197)
		s := settlement{Orca: "host", Native: "native", At: 200}
		if s.verifyRound(t.Context(), db, record) != (change == "") {
			t.Fatalf("wrong evidence: %s", change)
		}
		if change == "" {
			if s.RoundContent != roundDigest(prompt, reply) || s.RoundContent == roundDigest(prompt+"x", reply) || s.RoundContent == roundDigest(prompt, reply+"x") {
				t.Fatal("truncated proof")
			}
			record.LastTurn.Prompt = "wrong"
			if s.verifyRound(t.Context(), db, record) {
				t.Fatal("accepted inconsistent host preview")
			}
		}
		db.Close()
	}
}

func TestJournalInitialNameRequiresExactAdmissionAndOrigin(t *testing.T) {
	for _, agent := range []string{"codex", "antigravity"} {
		db, host := nameFixture(t, agent, "provider", "provider", false)
		j, err := readJournalRound(t.Context(), db, host.SessionID, host.LastTurn.At)
		if err != nil {
			t.Fatal(err)
		}
		proof := func(r ordinaryChatRecord, native string) bool {
			t.Helper()
			ok, err := j.provesInitialName(t.Context(), db, r, native)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		if !proof(host, "native") || proof(host, "other") {
			t.Fatal("native identity mismatch", agent)
		}
		for _, modify := range []func(*ordinaryChatRecord){
			func(r *ordinaryChatRecord) { r.Name.ConversationNameSource = json.RawMessage(`"user"`) },
			func(r *ordinaryChatRecord) { r.Name.ConversationNameSource = json.RawMessage(`null`) },
			func(r *ordinaryChatRecord) { r.Name.ConversationName = json.RawMessage(`"unknown"`) },
			func(r *ordinaryChatRecord) { r.Turns = 2 },
			func(r *ordinaryChatRecord) { r.CreatedAt = 1 },
			func(r *ordinaryChatRecord) { r.ForkedFrom = json.RawMessage(`{}`) },
		} {
			other := host
			modify(&other)
			if proof(other, "native") {
				t.Fatal("ambiguous source admitted", agent)
			}
		}
		for _, change := range []string{"UPDATE agent_session_command_receipts SET method='agentSession.send',accepted_at=20", "INSERT INTO agent_session_command_receipts SELECT * FROM agent_session_command_receipts", "DELETE FROM agent_session_command_receipts"} {
			if _, err := db.Exec(change); err != nil {
				t.Fatal(err)
			}
			if proof(host, "native") != strings.HasPrefix(change, "UPDATE") {
				t.Fatal(change)
			}
		}
		db.Close()
	}
}
