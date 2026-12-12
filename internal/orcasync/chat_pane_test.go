package orcasync

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func fixtureChatPane(mode string) string {
	if mode == "success" {
		return ""
	}
	// Opaque synthetic location. No terminal handle on this chat.
	return "chat:" + strings.Repeat("p", 93)
}

func assertPinnedChatPane(t *testing.T, db *sql.DB, at place, owner, scope, status string, confirmed bool, writes int) {
	t.Helper()

	var pinned, claim string
	var started, receipt bool
	if err := db.QueryRow("SELECT host_target,claim_state,write_started,write_receipt FROM title_operations WHERE op_id='orca:ack'").Scan(&pinned, &claim, &started, &receipt); err != nil {
		t.Fatal(err)
	}
	observed := at
	observed.BotOwner = owner
	digest := func(p place) string { return endpointDigest(p, "codex", acpNative, acpNative, scope, scope) }
	actual := digest(observed)
	observed.PaneKey = ""
	t.Logf("pane length=%d pinned matches actual=%t matches stripped=%t status=%s claim=%s started=%t receipt=%t confirmed=%t writes=%d", len(at.PaneKey), pinned == actual, pinned == digest(observed), status, claim, started, receipt, confirmed, writes)
	if pinned != actual || !started || !receipt || claim != "committed" {
		t.Error("expected verified chat location to survive binding and readback")
	}
}

func seedBotChat(t *testing.T, records *sql.DB, account, mode string) {
	t.Helper()
	tail := acpNative
	if mode == "stale tail" {
		tail = manualNative
	}
	if _, err := records.Exec(`CREATE TABLE journal_items(session_id TEXT,kind TEXT,lifecycle_state TEXT,turn_completed_at REAL,
 provider_turn_id TEXT,codex_thread_id TEXT,codex_turn_id TEXT);
 INSERT INTO journal_items VALUES(?,'turn','completed',10,'turn',?,'turn')`, acpChat, acpNative); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,
 '$.accountHome',json_object('variable','CODEX_HOME','path',?),
 '$.lastTurn',json_object('at',10,'state','settled','outcome','success'),
 '$.providerHandleChain',json_array(
 json_object('origin','created','handle',json_object('provider','codex','threadId',?)),
 json_object('handle',json_object('provider','codex','threadId',?)),
 json_object('handle',json_object('provider','codex','threadId',?))))`, account, acpNative, manualNative, tail); err != nil {
		t.Fatal(err)
	}
}

func seedBotEvents(t *testing.T, db *sql.DB, scope string) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, query := range []string{
		`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('codex',?1,'turn','Native title',0,'')`,
		`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated) VALUES('ack','codex',?1,'first','','Native title','applied','','','unbound',1,1)`,
		`WITH RECURSIVE turns(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM turns WHERE n<5)
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated,decision_reason)
 SELECT 'kept-'||n,'codex',?1,CASE WHEN n=5 THEN 'turn' ELSE 'followup-'||n END,'Native title','Native title','kept','','','',n+1,n+1,'throttled' FROM turns`,
		`INSERT INTO ingress_observations(agent,session_id,version,scope) VALUES('codex',?1,'v',?2)`,
		`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,created_at,updated_at,readback_confirmed,source_scope) VALUES('event:ack','codex',?1,'native','native_candidate','atm_owned','Native title','committed',1,1,1,?2)`,
	} {
		if _, err := tx.Exec(query, acpNative, scope); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func assertBotRestart(t *testing.T, dir string, db *sql.DB, syncer func(context.Context, string, string, string) error, mode string, writes *int) {
	t.Helper()
	gate := make(chan struct{})
	core, err := engine.Open(dir, func(ctx context.Context, id, expected, next string) error {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return syncer(ctx, id, expected, next)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	done := watchOrcaSyncCompletion(t, core)
	close(gate)
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("restart timeout")
	}
	want := "synced"
	if mode == "restart move" {
		want = "stale"
	}
	var status string
	var receipt, confirmed bool
	if err := db.QueryRow("SELECT sync_status,write_receipt,readback_confirmed FROM events JOIN title_operations ON op_id='orca:'||id WHERE id='ack'").Scan(&status, &receipt, &confirmed); err != nil || status != want || !receipt || confirmed != (want == "synced") || *writes != 1 {
		t.Fatal(status, receipt, confirmed, *writes, err)
	}
}
func delegatedBotFixture(t *testing.T, provider string) *sql.DB {
	t.Helper()
	db := folderBotFixture(t, provider)
	if _, err := db.Exec(`ALTER TABLE bot_conversation_acts_for ADD COLUMN acts_for TEXT;
 ALTER TABLE bot_conversation_acts_for ADD COLUMN triggered_by TEXT;
 ALTER TABLE bot_conversation_acts_for ADD COLUMN created_at INTEGER;
 ALTER TABLE bot_conversation_acts_for ADD COLUMN list_holder TEXT;
 INSERT INTO bot_conversation_acts_for VALUES(?, 'delegate-123456789','fixture',1,NULL)`, acpChat); err != nil {
		t.Fatal(err)
	}
	return db
}

func assertNoBotInference(t *testing.T, db *sql.DB) {
	t.Helper()
	var attempts int
	if err := db.QueryRow("SELECT count(*) FROM attempts").Scan(&attempts); err != nil || attempts != 0 {
		t.Errorf("unexpected model attempts: %d, err=%v", attempts, err)
	}
}
