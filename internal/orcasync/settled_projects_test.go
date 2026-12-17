package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalWorktreeObservation(t *testing.T) {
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
 '$.createdAt',?,'$.lastTurn.at',?,'$.location.workspaceId',?,'$.location.workspaceKind','git-worktree',
 '$.providerHandleChain[0]',json_object('origin','created','linkId','link-fixture','handle',
 json_object('transport','codex-app-server','agent','codex','nativeId',?))) WHERE session_id=?`, at-1, at, id+"::"+filepath.ToSlash(account), id, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO journal_items VALUES(?,'turn','completed',?,'provider-turn-9',?,'provider-turn-9')`, id, at, id)
	if err != nil {
		t.Fatal(err)
	}
	read := func() error {
		_, err := readOrdinaryChatRecord(t.Context(), path, "codex", id, id, nativeScopeDigest(account), at-3)
		return err
	}
	if err := read(); err != nil {
		t.Errorf("rejected verified git worktree: %v", err)
	}
	rows, err := readOrdinaryNameObservations(t.Context(), path, at-3, time.Now())
	if err != nil || len(rows) != 1 {
		t.Errorf("name observation missing: %d %v", len(rows), err)
	}
	for _, bad := range []string{"folder:unrelated", "repo::relative", id + "::../outside", id + ":://remote/path"} {
		if _, err = db.Exec("UPDATE agent_session_records SET record_json=json_set(record_json,'$.location.workspaceId',?) WHERE session_id=?", bad, id); err != nil {
			t.Fatal(err)
		}
		if read() == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestNullBotResolvesOnIngressOnlyWithCompleteRoster(t *testing.T) {
	delegatedBotFixture(t, "codex")
	position := "Bot"
	i := Integration{Enabled: alwaysEnabled}
	for _, variant := range []string{"null", "missing", "empty", "duplicate", "incomplete"} {
		i.run = func(_ context.Context, args ...string) ([]byte, error) {
			switch args[0] + " " + args[1] {
			case "agent show":
				if args[2] == acpNative {
					return providerMapping(acpChat)
				}
				return replyPlace(place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Title: &position, Workspace: position})
			case "bot list":
				return rosterEnvelope(position, "Other"), nil
			case "bot chats":
				if args[3] != "bot-00" && variant != "duplicate" {
					if variant == "incomplete" {
						return nil, fmt.Errorf("unavailable")
					}
					return envelope(map[string]any{"chats": []any{}}), nil
				}
				chat := map[string]any{"id": acpChat, "title": nil}
				if variant == "missing" {
					delete(chat, "title")
				}
				if variant == "empty" {
					chat["title"] = ""
				}
				return envelope(map[string]any{"chats": []any{chat}}), nil
			}
			return nil, fmt.Errorf("unexpected command")
		}
		b, ok := i.ResolveTitleOrigin(t.Context(), "codex", acpNative, acpNative, acpChat)
		if ok != (variant == "null") || ok && (!b.unnamedBot || b.Kind != "bot" || b.Title != "" || b.Origin != titleAuto) {
			t.Errorf("%s resolution=%t %+v", variant, ok, b)
		}
	}
}

func TestDelayedACPContentBoundToJournal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", home)
	db := makeACPDatabase(t, home)
	now := time.Now().Add(-time.Second)
	for n, delay := range []time.Duration{7 * time.Second, 17 * time.Second} {
		at := now.Add(-delay)
		id := fmt.Sprintf("host-session-%d", n)
		native := fmt.Sprintf("b68b5391-bfed-45ae-948e-259bb4abf01%d", n)
		putACPFixture(t, db, filepath.Join(home, "antigravity-cli"), home, id, native, "", at)
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS journal_items(session_id TEXT,kind TEXT,lifecycle_state TEXT,provider_turn_id TEXT,turn_completed_at INTEGER,payload_json TEXT);
    UPDATE agent_session_records SET record_json=json_set(record_json,'$.lastTurn.at',?,'$.lastTurn.prompt','request','$.lastTurn.reply','answer') WHERE session_id=?`, now.UnixMilli(), id)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO journal_items VALUES(?,'turn','completed',?,?,json_object('body',json_object('kind','turn','state','completed','outcome','success','startedAt',?,'completedAt',?,'turnId',?)))`,
			id, "p:"+native+":prompt%3Aabc", now.UnixMilli(), at.Add(-time.Second).UnixMilli(), now.UnixMilli(), "p:"+native+":prompt%3Aabc")
		if err != nil {
			t.Fatal(err)
		}
		i := Integration{Enabled: alwaysEnabled}
		page, err := i.readACPSettlementPage(t.Context(), settlementQuery{Since: at.Add(-time.Minute).UnixMilli(), Only: id, Limit: 1})
		if err != nil || len(page.Rows) != 1 {
			t.Fatalf("page unavailable %v", err)
		}
		wire, _ := json.Marshal(page.Rows[0])
		var proof struct {
			RoundContent string
			StartedAt    int64
		}
		if json.Unmarshal(wire, &proof) != nil || proof.RoundContent == "" || proof.StartedAt != at.Add(-time.Second).UnixMilli() {
			t.Errorf("missing journal proof for %s", delay)
		}
	}
}
func TestAGYRoundRequiresUniqueContentAndBothTimestamps(t *testing.T) {
	const start = int64(1786250468751)
	host := orcaChatTitle{StartedAt: start, CompletedAt: start + 19000, RoundContent: roundDigest("ask", "answer")}
	native := orcaChatTitle{StartedAt: start - 751, CompletedAt: start + 2000, RoundContent: host.RoundContent}
	if !sameOrdinarySettledRound(host, native) {
		t.Fatal("17 second delay rejected")
	}
	for _, change := range []func(*orcaChatTitle){
		func(n *orcaChatTitle) { n.StartedAt -= 1000 },
		func(n *orcaChatTitle) { n.StartedAt = 0 },
		func(n *orcaChatTitle) { n.CompletedAt = n.StartedAt - 1 },
		func(n *orcaChatTitle) { n.CompletedAt = host.CompletedAt + 1 },
		func(n *orcaChatTitle) { n.RoundContent = roundDigest("other", "answer") },
		func(n *orcaChatTitle) { n.RoundContent = roundDigest("ask", "other") },
	} {
		wrong := native
		change(&wrong)
		if sameOrdinarySettledRound(host, wrong) {
			t.Fatal("conflicting AGY round accepted")
		}
	}
}

func TestAGYJournalRejectsDuplicateOrForeignTurn(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE journal_items(session_id TEXT,kind TEXT,lifecycle_state TEXT,provider_turn_id TEXT,turn_completed_at INTEGER,payload_json TEXT);
 INSERT INTO journal_items VALUES('host','turn','completed','p:native:prompt%3Axyz',200,json_object('body',json_object('kind','turn','state','completed','outcome','success','startedAt',100,'completedAt',200,'turnId','p:native:prompt%3Axyz')))`)
	if err != nil {
		t.Fatal(err)
	}
	read := func(id string) error { _, err := acpJournalStart(t.Context(), db, "host", id, 200); return err }
	if read("native") != nil || read("other") == nil {
		t.Fatal("wrong journal target")
	}
	if _, err = db.Exec("INSERT INTO journal_items SELECT * FROM journal_items"); err != nil {
		t.Fatal(err)
	}
	if read("native") == nil {
		t.Fatal("ambiguous journal accepted")
	}
}

func TestWorktreeProofBindsLiveInstance(t *testing.T) {
	const repo = "abcde123-1234-1234-1234-123456789abc"
	const instance = "abcde000-1234-1234-1234-123456789abc"
	w := worktreeProof{ID: repo + "::C:/lab", RepoID: repo, HostID: "local", Path: "C:/lab", InstanceID: instance}
	w.Identity.Key, w.Identity.ExecutionHostID, w.Identity.InstanceID = "wt2:local:"+instance, "local", instance
	if !w.matches(w.ID) || w.matches(repo+"::C:/other") {
		t.Fatal("wrong worktree")
	}
	for _, change := range []func(*worktreeProof){
		func(p *worktreeProof) { p.HostID = "remote" },
		func(p *worktreeProof) { p.InstanceID = repo },
		func(p *worktreeProof) { p.Identity.Key = "other" },
		func(p *worktreeProof) { p.Path = "C:/replacement" },
		func(p *worktreeProof) { p.RepoID = instance },
	} {
		wrong := w
		change(&wrong)
		if wrong.matches(w.ID) {
			t.Fatal("conflicting worktree proof accepted")
		}
	}
}
