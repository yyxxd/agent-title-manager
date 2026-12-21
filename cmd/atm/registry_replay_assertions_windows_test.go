package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type replayVisibleRow struct {
	SessionKey, SessionID, Revision, State, Reason, Title, NamingStatus string
	RecoveryStatus                                                      string
	Generation                                                          int64
	Locked                                                              bool
}

func waitReplayRecord(t *testing.T, ctx context.Context, core *engine.Engine, p registryReplaySource, view string, match func(replayVisibleRow) bool) replayVisibleRow {
	t.Helper()
	var found replayVisibleRow
	waitRegistryReplay(t, ctx, func() bool {
		id := p.source.Identity
		source := engine.DigestTitle(strings.Join([]string{id.Agent, id.Entry, id.Scope}, "\x00"))
		value, err := core.Handle(ctx, "records.sessions.list", replayJSON(map[string]string{"sourceId": source, "view": view}))
		if err != nil {
			t.Fatal(err)
		}
		var list struct {
			Items          []replayVisibleRow
			AttentionCount int
		}
		if err := json.Unmarshal(replayJSON(value), &list); err != nil {
			t.Fatal(err)
		}
		if view == "attention" && list.AttentionCount == 0 {
			return false
		}
		for _, row := range list.Items {
			if match(row) {
				found = row
				return true
			}
		}
		return false
	}, "visible registry record "+view)
	return found
}

func replayAssertTitle(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("fixture title %q want %q: %v", got, want, err)
	}
}

func (p registryReplaySource) breakFormat(t *testing.T) {
	t.Helper()
	if p.domain == nil {
		p.writeTranscript(t, "{invalid fixture row}\n")
		return
	}
	if _, err := p.domain.Exec("UPDATE agent_session_records SET record_json=json_set(record_json,'$.schemaVersion',999) WHERE session_id=?", p.session); err != nil {
		t.Fatal(err)
	}
}

func replayRegistryWorkerFormat(t *testing.T, ctx context.Context, core *engine.Engine, p registryReplaySource, pending <-chan engine.SessionSighting) string {
	t.Helper()
	p.record(t, 94, "success")
	p.reconcile(t, ctx, core)
	item := replayAwaitSighting(t, ctx, pending, "")
	if started, err := core.StartRegistryRecovery(ctx, p.source.Identity, &item); err != nil || !started {
		t.Fatalf("format probe could not claim the source observation: %v %v", started, err)
	}
	if err := core.ReportRegistryRecoveryFormat(ctx, p.source.Identity, item); err != nil {
		t.Fatal(err)
	}
	waitReplayRecord(t, ctx, core, p, "attention", func(row replayVisibleRow) bool {
		return row.Revision == item.Revision && row.State == "format_error" && row.Reason == "format_changed" &&
			row.RecoveryStatus == "format_error"
	})
	return item.Revision
}

func (p registryReplaySource) replaceNative(t *testing.T) registryReplaySource {
	t.Helper()
	replaced := p
	replaced.file = strings.ReplaceAll(p.file, p.native, replayReplacement)
	replaced.native = replayReplacement
	if p.domain == nil {
		replaced.session = replayReplacement
	}
	replaced.record(t, 93, "success")
	return replaced
}

func (p registryReplaySource) recordPredecessor(t *testing.T, previous registryReplaySource) {
	t.Helper()
	if _, err := p.domain.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,
        '$.providerHandleChain',json_array(
            json_set(json_extract(record_json,'$.providerHandleChain[0]'),'$.handle.nativeId',?),
            json_extract(record_json,'$.providerHandleChain[0]')
        )) WHERE session_id=?`, previous.replayRegistryHandle(), p.session); err != nil {
		t.Fatal(err)
	}
}

func (p registryReplaySource) replayRegistryHandle() string {
	if p.agent == "pi" {
		return p.file
	}
	return p.native
}

func replayVerifyLockAndBinding(t *testing.T, ctx context.Context, pipe string, core *engine.Engine, db *sql.DB, p registryReplaySource, files replayTitleFiles, orcaTitle string) {
	t.Helper()
	native, scope, generation, err := core.RegistryBinding(ctx, p.source.Identity, p.session)
	if err != nil || native != p.native || generation != 1 {
		t.Fatalf("current binding %q generation %d: %v", native, generation, err)
	}
	const manual = "Manual fixture title"
	if err := os.WriteFile(files.native, []byte(manual), 0600); err != nil {
		t.Fatal(err)
	}
	claim := map[string]any{"agent": p.agent, "sessionId": native, "currentTitle": manual, "sourceScope": scope, "nativeWriteProtocol": 1}
	result := replayIPC[struct {
		Candidate json.RawMessage
		Status    string
	}](t, ctx, pipe, "title.claim", claim)
	if result.Status != "stale" || len(result.Candidate) > 0 && string(result.Candidate) != "null" {
		t.Fatalf("manual title unexpectedly authorized a write: %+v", result)
	}
	original := waitReplayRecord(t, ctx, core, p, "locked", func(row replayVisibleRow) bool {
		return row.Locked && row.Title == manual && row.Generation == 1
	})
	if p.domain != nil {
		if _, err := p.domain.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,
            '$.conversationNameSource','user') WHERE session_id=?`, p.session); err != nil {
			t.Fatal(err)
		}
		p.reconcile(t, ctx, core)
		waitReplayRecord(t, ctx, core, p, "locked", func(row replayVisibleRow) bool {
			return row.SessionKey == original.SessionKey && row.State == "protected" && row.Reason == "manual_lock"
		})
	}
	next := p.replaceNative(t)
	p.reconcile(t, ctx, core)
	if next.domain == nil {
		waitReplayRecord(t, ctx, core, p, "all", func(row replayVisibleRow) bool {
			return row.SessionID == replayReplacement && row.Generation == 1 && !row.Locked
		})
		waitReplayRecord(t, ctx, core, p, "locked", func(row replayVisibleRow) bool {
			return row.SessionKey == original.SessionKey && row.SessionID == native && row.Locked
		})
	} else {
		waitReplayRecord(t, ctx, core, p, "attention", func(row replayVisibleRow) bool {
			return row.SessionKey == original.SessionKey && row.State == "identity_unverified" &&
				row.Reason == "identity_conflict" && row.Generation == 1
		})
		next.recordPredecessor(t, p)
		p.reconcile(t, ctx, core)
		waitReplayRecord(t, ctx, core, p, "locked", func(row replayVisibleRow) bool {
			return row.SessionKey == original.SessionKey && row.State == "ready" && row.Generation == 2 && row.Locked
		})
		verifyReplayRetiredBinding(t, ctx, core, original.SessionKey, native, scope, original.Revision)
	}
	replayAssertTitle(t, files.native, manual)
	replayAssertTitle(t, files.orca, orcaTitle)
	if n := replayCount(db, "SELECT count(*) FROM event_inbox"); n != 2 {
		t.Fatalf("manual or replacement probe created extra intake: %d", n)
	}
}

func verifyReplayRetiredBinding(t *testing.T, ctx context.Context, core *engine.Engine, key, oldID, scope, revision string) {
	t.Helper()
	value, err := core.Handle(ctx, "records.sessions.detail", replayJSON(map[string]string{"sessionKey": key}))
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Bindings []struct {
			Generation int64
			NativeID   string
			EndedAt    *int64
		}
	}
	if err := json.Unmarshal(replayJSON(value), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Bindings) != 2 || detail.Bindings[0].NativeID != replayReplacement || detail.Bindings[0].Generation != 2 ||
		detail.Bindings[0].EndedAt != nil || detail.Bindings[1].NativeID != oldID || detail.Bindings[1].EndedAt == nil {
		t.Fatalf("rebind history %+v", detail.Bindings)
	}
	if err := core.CheckSessionBinding(ctx, key, 1, 0, scope, oldID, revision); err != engine.ErrRegistrationStale {
		t.Fatalf("retired binding was not fenced: %v", err)
	}
}
