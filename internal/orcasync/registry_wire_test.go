package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func TestRegistryWireReadsRedactedOrca14310AndFencesAccount(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", profile)
	db, err := sql.Open("sqlite", orcaDatabase())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY,record_json TEXT);
		CREATE TABLE journal_items(session_id TEXT, kind TEXT, lifecycle_state TEXT,turn_completed_at INTEGER,
			provider_turn_id TEXT,codex_thread_id TEXT,codex_turn_id TEXT)`); err != nil {
		t.Fatal(err)
	}
	bots, err := sql.Open("sqlite", filepath.Join(profile, "orchestration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer bots.Close()
	if _, err := bots.Exec(`CREATE TABLE bot_conversation_acts_for(session_id TEXT); INSERT INTO bot_conversation_acts_for VALUES('bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb')`); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/orca-1.4.310-handles.json")
	if err != nil {
		t.Fatal(err)
	}
	account := t.TempDir()
	encoded, _ := json.Marshal(account)
	raw = []byte(strings.ReplaceAll(string(raw), "<account>", string(encoded[1:len(encoded)-1])))
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	core, err := engine.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	i := &Integration{ValidatePiAt: (&pluginmgr.Manager{}).ValidatePiAt}
	for index, wire := range rows {
		var record orcaRegistryRecord
		if err := json.Unmarshal(wire, &record); err != nil {
			t.Fatal(err)
		}
		route := "orca"
		switch record.Provider {
		case "antigravity":
			realSlot := filepath.Join(profile, "agy-sessions", "f1d11edf5c5cbe84bc60d6c543d0d593")
			realBody := filepath.Join(realSlot, "brain", "aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa", ".system_generated", "logs", "transcript_full.jsonl")
			putRegistryFixture(t, realBody, "{}\n")
			// A matching native UUID at an unrelated slot is not a candidate.
			putRegistryFixture(t, strings.Replace(realBody, "f1d11edf5c5cbe84bc60d6c543d0d593", "00000000000000000000000000000000", 1), "{}\n")
			loc, err := acpLocationForFixture(profile, account, record.SessionID)
			if err != nil || !samePath(loc.TranscriptRoot, realSlot) || !samePath(loc.TranscriptFile, realBody) {
				t.Fatalf("wrong slot: %+v %v", loc, err)
			}
			wrongAccount := filepath.Join(profile, "agy-sessions", "00000000000000000000000000000000")
			if _, err := acpLocationForFixture(profile, wrongAccount, record.SessionID); err == nil {
				t.Fatal("foreign slot accepted as the AGY account")
			}
			if _, err := acpLocationForFixture(profile, account, "orca_session_id:"+record.SessionID); err == nil {
				t.Fatal("non-domain ID accepted for slot derivation")
			}
		case "pi":
			route = "bot"
			file := record.ProviderHandleChain[0].Handle.NativeID
			putRegistryFixture(t, file, `{"type":"session","version":3,"id":"cccccccc-cccc-4ccc-cccc-cccccccccccc"}`+"\n")
			wrong := record
			wrong.AccountHome.Path = t.TempDir()
			if native, _ := i.registryNativeBinding(t.Context(), orcaDatabase(), "pi", wrong, wrong.ProviderHandleChain[0].Handle); native != "" {
				t.Fatal("Pi session escaped the recorded account")
			}
		}
		if _, err := db.Exec(`INSERT INTO agent_session_records VALUES(?,?)`, record.SessionID, string(wire)); err != nil {
			t.Fatal(err)
		}
		s := RegistrySource(record.Provider, route)
		result, _, err := i.ReadRegistryPage(t.Context(), core, s, engine.SourceCoverage{StartedAt: 1})
		want := []string{"ready", "failed", "cancelled", "ready"}[index]
		if err != nil || len(result) != 1 || result[0].State != want || !result[0].Verified {
			t.Fatalf("%s/%s: %+v want %s (%v)", record.Provider, route, result, want, err)
		}
		if record.Provider == "codex" && want == "ready" {
			if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.location.workspaceKind','folder') WHERE session_id=?`, record.SessionID); err != nil {
				t.Fatal(err)
			}
			snapshot := Integration{RegistrySnapshot: func() (string, error) { return orcaDatabase(), nil }}
			for _, proof := range []bool{false, true} {
				snapshot.RegistryNoBots = func(context.Context) bool { return proof }
				got, _, err := snapshot.ReadRegistryPage(t.Context(), core, s, engine.SourceCoverage{StartedAt: 1})
				if err != nil || len(got) != 1 || got[0].Verified != proof {
					t.Fatalf("snapshot folder verification with roster proof %t: %+v (%v)", proof, got, err)
				}
			}
		}
	}
}

func acpLocationForFixture(profile, account, session string) (acpLocator, error) {
	return locateACPDomain(filepath.Join(profile, "agent-session-domain.db"), account,
		"aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa", session, true, false)
}

func putRegistryFixture(t *testing.T, file, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
