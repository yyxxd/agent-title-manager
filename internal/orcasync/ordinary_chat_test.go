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
		got, _ := ordinaryChatName("codex", ordinaryNameFields{ConversationName: json.RawMessage(tc.name),
			ConversationNameSource: json.RawMessage(tc.source), CustomLabel: json.RawMessage(tc.alias)}, tc.fresh)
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
	// The pinned Windows host still persists this handle shape for new chats.
	if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.providerHandleChain[0].handle',
		json_object('provider','codex','threadId',?)) WHERE session_id=?`, id, id); err != nil {
		t.Fatal(err)
	}
	legacy, err := readOrdinaryChatRecord(t.Context(), path, "codex", id, id, nativeScopeDigest(account), at-3)
	if err != nil || legacy.HostRevision != got.HostRevision || legacy.NativeRevision != got.NativeRevision || legacy.physicalID() != got.physicalID() {
		t.Fatalf("persisted Codex handle lost the ordinary settlement proof: %v", err)
	}
	if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.providerHandleChain[0].handle.nativeId','other') WHERE session_id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := readOrdinaryChatRecord(t.Context(), path, "codex", id, id, nativeScopeDigest(account), at-3); err == nil {
		t.Fatal("legacy record with a conflicting native ID was accepted")
	}
	if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_remove(record_json,'$.providerHandleChain[0].handle.nativeId') WHERE session_id=?`, id); err != nil {
		t.Fatal(err)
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

func TestOrdinaryResumedHandleChain(t *testing.T) {
	dir := t.TempDir()
	scope, at := nativeScopeDigest(dir), time.Now().Add(-time.Minute).UnixMilli()
	link := func(id, origin, thread string, fence int) map[string]any {
		return map[string]any{"origin": origin, "linkId": id, "mintedAtFence": fence, "observedAt": at + int64(fence),
			"handle": map[string]string{"provider": "codex", "threadId": thread}}
	}
	read := func(source string, since int64, chain ...map[string]any) (ordinaryChatRecord, error) {
		raw, err := json.Marshal(map[string]any{
			"schemaVersion": 2, "provider": "codex", "sessionId": "host", "createdAt": at,
			"location":    map[string]any{"workspaceId": "folder:room", "workspaceKind": "folder", "executionHostId": "local"},
			"accountHome": registryAccount{"CODEX_HOME", dir}, "providerHandleChain": chain,
			"lastTurn":               map[string]any{"at": at + 10, "state": "settled", "outcome": "success"},
			"conversationNameSource": source, "conversationName": "原名",
		})
		if err != nil {
			t.Fatal(err)
		}
		var r ordinaryChatRecord
		err = decodeOrdinaryChatRecord(raw, &r, filepath.Join(dir, "unused.db"), "codex", "host", "native", scope, since)
		return r, err
	}
	first, second, third := link("first", "created", "native", 2), link("second", "resumed", "native", 4), link("third", "resumed", "native", 6)
	initial, err := read("user", at-1, first)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := read("user", at+5, first, second, third)
	if err != nil || initial.physicalID() != resumed.physicalID() || resumed.ActiveLink != "third" {
		t.Fatal("resumed chat did not retain the original identity and pin the new link", err)
	}
	for _, middle := range []map[string]any{link("second", "resumed", "other", 4), link("second", "created", "native", 4),
		link("first", "resumed", "native", 4), link("second", "resumed", "native", 1), link("second", "resumed", "native", 6)} {
		if _, err := read("user", at+5, first, middle, third); err == nil {
			t.Fatal("ambiguous chain", middle)
		}
	}
	if _, err := read("user", at+10, first, second); err == nil {
		t.Fatal("prior turn accepted after restart")
	}
	if _, err := read("auto", at+5, first, second); err == nil {
		t.Fatal("an automatic title was treated as managed")
	}
}

func TestOrdinaryClaudeAcceptsPersistedSessionIDOnlyForClaude(t *testing.T) {
	h := registryHandle{Provider: "claude", SessionID: "native-id"}
	if !ordinaryHandleMatches("claude", "native-id", h) || ordinaryHandleMatches("codex", "native-id", h) ||
		ordinaryHandleMatches("claude", "changed-id", h) {
		t.Fatal("persisted Claude handle did not retain exactly its provider and native ID")
	}
	h.ThreadID = "other"
	if ordinaryHandleMatches("claude", "native-id", h) {
		t.Fatal("ambiguous Claude handle was accepted")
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
