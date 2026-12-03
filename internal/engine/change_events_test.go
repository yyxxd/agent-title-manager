package engine

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func changeTestEngine(t *testing.T, status string) (*Engine, func() []ChangeEvent) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{db: db, ctx: ctx, cancel: cancel, now: time.Now}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('antigravity','s','r','原名',0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated)
		VALUES('evt','antigravity','s','r','原名','新名',?,'','',1,1)`, status); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var changes []ChangeEvent
	t.Cleanup(e.OnChange(func(change ChangeEvent) {
		mu.Lock()
		defer mu.Unlock()
		changes = append(changes, change)
	}))
	return e, func() []ChangeEvent {
		e.wg.Wait()
		result := changes
		changes = nil
		return result
	}
}

func TestClaimNotifiesOnlyOnCommittedChanges(t *testing.T) {
	for _, tc := range []struct {
		status, currentTitle, first, repeated string
		changes                               int
		collision                             bool
	}{
		{"running", "原名", "running", "running", 0, false},
		{"queued", "原名", "queued", "queued", 0, false},
		{"candidate", "原名", "claimed", "claimed", 1, false},
		{"candidate", "原名", "kept", "kept", 1, true},
		{"claimed", "新名", "claimed", "claimed", 0, false},
		{"running", "手动改名", "stale", "stale", 1, false},
	} {
		t.Run(tc.status+"/"+tc.first, func(t *testing.T) {
			e, drain := changeTestEngine(t, tc.status)
			if tc.collision {
				if _, err := e.db.Exec(`UPDATE sessions SET project_key='project';
					INSERT INTO sessions(agent,session_id,revision,title,manual,project_key) VALUES('pi','peer','r','新名',0,'project')`); err != nil {
					t.Fatal(err)
				}
			}
			p := claimRequest{Agent: "antigravity", SessionID: "s", Revision: "r", CurrentTitle: tc.currentTitle}
			if got := call[claimResponse](t, e, "title.claim", p); got.Status != tc.first {
				t.Fatalf("first claim status = %q, want %q", got.Status, tc.first)
			}
			for range 10 {
				if got := call[claimResponse](t, e, "title.claim", p); got.Status != tc.repeated {
					t.Fatalf("repeated claim status = %q, want %q", got.Status, tc.repeated)
				}
			}
			changes := drain()
			if len(changes) != tc.changes || (tc.changes == 1 && changes[0].Reason != "title.claim") {
				t.Fatalf("claim changes = %+v, want %d title.claim notifications", changes, tc.changes)
			}
		})
	}
}

func TestMarkReadNotifiesOnlyWhenUnreadChanges(t *testing.T) {
	t.Run("nothing unread", func(t *testing.T) {
		e, drain := changeTestEngine(t, "running")
		if !call[accepted](t, e, "records.markRead", struct{}{}).Accepted {
			t.Fatal("markRead was not accepted")
		}
		if changes := drain(); len(changes) != 0 {
			t.Fatalf("unexpected changes: %+v", changes)
		}
	})
	t.Run("already marked", func(t *testing.T) {
		e, drain := changeTestEngine(t, "failed")
		for range 2 {
			if !call[accepted](t, e, "records.markRead", struct{}{}).Accepted {
				t.Fatal("markRead was not accepted")
			}
		}
		changes := drain()
		if len(changes) != 1 || changes[0].Reason != "records.markRead" || changes[0].Unread != 0 {
			t.Fatalf("changes = %+v, want one records.markRead notification with unread = 0", changes)
		}
	})
}

func TestModelStartedNotifiesAfterAttemptIsRecorded(t *testing.T) {
	e, drain := changeTestEngine(t, "queued")
	job, err := e.nextModel()
	if err != nil || job == nil {
		t.Fatalf("nextModel = %v, %v", job, err)
	}
	if changes := drain(); len(changes) != 0 {
		t.Fatalf("notification sent before attempt was recorded: %+v", changes)
	}
	if _, err := e.startAttempt(e.ctx, attemptRequest{eventID: &job.id, agent: job.agent, provider: job.settings.Provider, settings: job.settings}); err != nil {
		t.Fatal(err)
	}
	changes := drain()
	if len(changes) != 1 || changes[0].Reason != "model.started" {
		t.Fatalf("model changes = %+v, want one model.started notification", changes)
	}
	got := latest(t, e)
	if got.Status != "running" || len(got.Attempts) != 1 || got.Attempts[0].Status != "running" {
		t.Fatalf("event or attempt not running: %+v", got)
	}
}
