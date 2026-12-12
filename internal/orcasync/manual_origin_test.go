package orcasync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// The second preflight follows a successful endpoint inspection. Both reads
// can agree with one another while disagreeing with the pinned auto origin.
func TestManualRetryFinalOrigin(t *testing.T) {
	for _, mode := range []string{"unknown", "empty", "manual", "read error", "auto", "unknown after write"} {
		t.Run(mode, func(t *testing.T) {
			home, dir, account := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("ORCA_USER_DATA_PATH", home)
			records := makeACPDatabase(t, home)
			if _, err := records.Exec(`INSERT INTO agent_session_records VALUES(?,?)`, acpChat, fmt.Sprintf(`{"schemaVersion":2,"sessionId":%q,"provider":"codex","location":{"executionHostId":"local","workspaceKind":"git-worktree"}}`, acpChat)); err != nil {
				t.Fatal(err)
			}
			seedBotChat(t, records, account, "")
			scope := nativeScopeDigest(account)
			const base = "Codex Chat"
			cliTitle := base
			at := place{ID: acpChat, HostID: "local", Kind: "chat", Agent: "codex", Title: &cliTitle}
			writes, probes, finalReads := 0, 0, 0
			i := Integration{Enabled: alwaysEnabled, ReadNative: func(context.Context, string, string, string) (string, error) { return "", ErrNativePending },
				ReadNativeAt: func(context.Context, string, string, string) (string, error) { return "Native title", nil }}
			i.run = func(_ context.Context, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "agent show":
					if args[2] == acpNative {
						probes++
						if probes == 3 && (mode == "unknown" || mode == "manual") {
							// CLI still reports the old title while the name record changes.

							name := "edited"
							if mode == "manual" {
								name = base
							}
							if _, err := records.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.conversationName',?,'$.conversationNameSource','user')`, name); err != nil {
								return nil, err
							}
						}
						return providerMapping(acpChat)
					}
					return replyPlace(at)
				case "agent list":
					return envelope(map[string]any{"agents": []place{at}, "truncated": false}), nil
				case "chat rename":
					writes++
					cliTitle = args[5]
					return envelope(nil), nil
				}
				return nil, fmt.Errorf("unexpected command")
			}
			i.origin = func(ctx context.Context, agent, id, title string) string {
				if writes > 0 {
					if mode == "unknown after write" {
						return titleUnknown
					}
					return titleManual
				}
				if probes >= 3 {
					finalReads++
					switch mode {
					case "empty":
						return ""
					case "read error":
						return titleOrigin(ctx, filepath.Join(home, "absent.db"), agent, id, title)
					}
				}
				origin := databaseOrigin(ctx, agent, id, title)
				if probes >= 3 && mode == "unknown" && origin != titleUnknown {
					t.Errorf("expected unknown, got %q", origin)
				}
				return origin
			}
			core, err := engine.Open(dir, func(ctx context.Context, id, expected, next string) error {
				err := i.SyncVerified(ctx, id, expected, next, "codex", acpNative, acpNative)
				if errors.Is(err, ErrSkipped) {
					return engine.ErrSyncSkipped
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			done := watchOrcaSyncCompletion(t, core)
			db, err := sql.Open("sqlite", filepath.Join(dir, "engine.sqlite3"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err = db.Exec("PRAGMA busy_timeout=5000"); err != nil {
				t.Fatal(err)
			}
			seedBotEvents(t, db, scope)
			digest := endpointDigest(at, "codex", acpNative, acpNative, scope, scope)
			if _, err = db.Exec("UPDATE sessions SET orca_id=?", acpChat); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("UPDATE events SET orca_id=?,orca_base=?,orca_origin='auto',native_handle=session_id,sync_status='stale' WHERE id='ack'", acpChat, base); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,created_at,updated_at,source_scope,source_revision,source_version,host_target,before_title_digest,before_origin,attempts)
 VALUES('orca:ack','codex',?,'orca','orca_sync','atm_owned','Native title','invalidated',2,2,?,'turn','v',?,?,'auto',1)`, acpNative, scope, digest, engine.DigestTitle(base)); err != nil {
				t.Fatal(err)
			}
			target, err := core.UnboundRetryTarget(t.Context(), "ack")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = core.QueueRebind(t.Context(), target, engine.RebindEvidence{ID: acpChat, Title: base, Origin: titleAuto, Handle: acpNative, Endpoint: digest}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("sync timeout")
			}
			var status string
			var started, receipt, confirmed bool
			if err = db.QueryRow(`SELECT sync_status,write_started,write_receipt,readback_confirmed FROM events JOIN title_operations ON op_id='orca:'||id WHERE id='ack'`).Scan(&status, &started, &receipt, &confirmed); err != nil {
				t.Fatal(err)
			}
			want := mode == "auto" || mode == "unknown after write"
			if finalReads != 2 || started != want || receipt != want || confirmed != want || want && (writes != 1 || status != "synced") || !want && (writes != 0 || status != "skipped") {
				t.Fatalf("final reads=%d started=%v receipt=%v confirmed=%v writes=%d status=%s", finalReads, started, receipt, confirmed, writes, status)
			}
		})
	}
}
