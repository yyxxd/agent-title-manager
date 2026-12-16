package engine

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestCanaryOrcaIsOnlyWriterAndWaitsForBothEndpoints(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		terminal bool
	}{
		{"chat", false}, {"terminal-label", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			seed := engineAt(t, dir, nil)
			httpProvider(t, seed, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(usageReply))
			})
			settings, _, err := loadSettings(t.Context(), seed.db)
			if err != nil {
				t.Fatal(err)
			}
			if err := seed.Close(); err != nil {
				t.Fatal(err)
			}
			target := canaryTargetFixture()
			target.Title = ""
			target.ProjectDir = filepath.Join(dir, "project")
			core, err := OpenCanary(dir, target, func() bool { return true }, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			p := canaryRegisterFixture(t, core, target)
			var nativeTitle, orcaTitle atomic.Value
			var puts atomic.Int32
			nativeTitle.Store("")
			orcaTitle.Store("")
			core.SetCanaryNativeReadback(func(context.Context) (string, error) { return nativeTitle.Load().(string), nil })
			err = core.SetCanaryOrcaWriter(CanaryOrcaWriter{
				Read: func(context.Context) (string, error) { return orcaTitle.Load().(string), nil },
				Rename: func(_ context.Context, expected, title string) error {
					puts.Add(1)
					if expected != "" || title != goodTitle {
						t.Error("wrong Orca precondition or candidate")
					}
					orcaTitle.Store(title)
					return errors.New("response lost after send")
				},
				TerminalLabel: scenario.terminal,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := core.StartCanaryModel(CanaryModel{"api", settings.APIBaseURL}); err != nil {
				t.Fatal(err)
			}
			in := event(target.Revision, "")
			in.Agent, in.SessionID, in.Project = target.Agent, target.NativeID, target.ProjectDir
			in.TitleOrigin, in.OrcaOrigin = "auto", "auto"
			in.OrcaID, in.OrcaTitle = target.OrcaID, &target.OrcaBeforeTitle
			epoch := int64(0)
			in.ProtectionEpoch = &epoch
			in.Observation = &eventObservation{Scope: target.NativeScope}
			entry, _, err := core.EnqueueInbox(t.Context(), "only-round", in.Agent, in.SessionID, in)
			if err != nil {
				t.Fatal(err)
			}
			in.IngressKey = entry.IdempotencyKey
			if !call[accepted](t, core, "event.submit", in).Accepted {
				t.Fatal("canary input rejected")
			}
			eventually(t, func() bool { return puts.Load() == 1 })
			if got := call[claimResponse](t, core, "title.claim", p); got.Status != "disabled" {
				t.Fatal("native writer was also given a permit")
			}
			if !scenario.terminal {
				s, err := loadSession(t.Context(), core.db, in.Agent, in.SessionID)
				if err != nil || s.title != "" {
					t.Fatalf("Orca-only readback confirmed a native title: %q %v", s.title, err)
				}
				nativeTitle.Store(goodTitle)
			}
			eventually(t, func() bool {
				var status string
				err := core.db.QueryRow("SELECT sync_status FROM events WHERE id=?", core.canary.eventID).Scan(&status)
				return err == nil && status == "synced"
			})
			var surface string
			var attempts int
			if err := core.db.QueryRow("SELECT surface,attempts FROM title_operations WHERE op_id=?", "event:"+core.canary.eventID).Scan(&surface, &attempts); err != nil || surface != "orca" || attempts != 1 || puts.Load() != 1 {
				t.Fatalf("Orca send was repeated or misclassified: %s %d %d %v", surface, attempts, puts.Load(), err)
			}
			if scenario.terminal {
				s, err := loadSession(t.Context(), core.db, in.Agent, in.SessionID)
				if err != nil || s.title != "" {
					t.Fatalf("terminal label became provider title: %q %v", s.title, err)
				}
			}
		})
	}
}
