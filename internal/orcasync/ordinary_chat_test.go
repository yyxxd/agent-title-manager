package orcasync

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestOrdinaryUntitledChatSource(t *testing.T) {
	for _, tc := range []struct {
		name, source, alias string
		fresh               bool
		want                string
	}{
		{fresh: true, want: titleAuto},
		{name: `"automatic"`, fresh: true, want: titleUnknown},
		{name: `"same"`, source: `"user"`, fresh: true, want: titleManual},
		{name: `"Codex Chat"`, alias: `"Codex Chat"`, fresh: true, want: titleUnknown},
		{alias: `"Codex Chat"`, fresh: true, want: titleUnknown},
		{source: `null`, fresh: true, want: titleUnknown},
		{want: titleUnknown},
	} {
		got, _ := ordinaryChatName("codex", ordinaryNameFields{json.RawMessage(tc.name), json.RawMessage(tc.source), json.RawMessage(tc.alias)}, tc.fresh)
		if got != tc.want {
			t.Fatalf("unexpected origin for %+v: %s", tc, got)
		}
	}
}

func TestOrdinaryCodexReadsSameSettledHostAndProviderTurn(t *testing.T) {
	path := syntheticJournal(t, 65)
	account := filepath.Dir(path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const id = "00000000-0000-0000-0000-000000000000"
	at := time.Now().Add(-time.Minute).UnixMilli()
	_, err = db.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,
		'$.createdAt',?,'$.lastTurn.at',?,'$.location.workspaceId','folder:folder-fixture',
		'$.providerHandleChain[0]',json_object('origin','created','linkId','link-fixture','handle',
		json_object('transport','codex-app-server','agent','codex','nativeId',?))) WHERE session_id=?`, at-1, at, id, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO journal_items VALUES(?,'turn','completed',?,'provider-turn-9',?,'provider-turn-9')`, id, at, id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readOrdinaryChatRecord(t.Context(), path, "codex", id, id, nativeScopeDigest(account), at-3)
	if err != nil || got.HostRevision != engine.DigestTitle(strconv.FormatInt(at, 10)) || got.NativeRevision != "provider-turn-9" {
		t.Fatalf("settlement proof missing: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO journal_items VALUES(?,'turn','completed',?,'other-turn',?,'other-turn')`, id, at, id); err != nil {
		t.Fatal(err)
	}
	if _, err := readOrdinaryChatRecord(t.Context(), path, "codex", id, id, nativeScopeDigest(account), at-3); err == nil {
		t.Fatal("ambiguous settlement was accepted")
	}
}

func TestOrdinaryFolderRPCUsesOnlyTheFolderIdentifier(t *testing.T) {
	for workspace, want := range map[string]string{
		"folder:folder-fixture": "folder-fixture", "folder-fixture": "", "worktree:folder-fixture": "", "folder:other:folder": "",
	} {
		if got := ordinaryFolderID(workspace); got != want {
			t.Fatalf("workspace %q: got %q, want %q", workspace, got, want)
		}
	}
}

func TestOrdinaryRoundPairNeedsContentAndTimeOrNativeTurnID(t *testing.T) {
	const at = 1786250468000
	n := orcaChatTitle{Revision: "native-rev", RoundContent: "exact-prompt-and-reply", CompletedAt: at}
	for _, tc := range []struct {
		host orcaChatTitle
		want bool
	}{
		{host: orcaChatTitle{NativeRevision: "native-rev"}, want: true},
		{host: orcaChatTitle{RoundContent: n.RoundContent, CompletedAt: at + 100}, want: true},
		{host: orcaChatTitle{RoundContent: n.RoundContent, CompletedAt: at + 5001}},
		{host: orcaChatTitle{RoundContent: "different reply", CompletedAt: at}},
		{host: orcaChatTitle{NativeRevision: "other-turn", RoundContent: n.RoundContent, CompletedAt: at}},
	} {
		if got := sameOrdinarySettledRound(tc.host, n); got != tc.want {
			t.Fatalf("settled round match: got %t, want %t", got, tc.want)
		}
	}
}
