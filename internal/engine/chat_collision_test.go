package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func fixedChatTitle(t *testing.T, e *Engine, title string) {
	t.Helper()
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: title}}
	}
}

func waitChatDecision(t *testing.T, e *Engine, p submission) record {
	t.Helper()
	var got record
	eventually(t, func() bool {
		got = revisionRecord(t, e, p.Revision)
		return got.Status != "queued" && got.Status != "running"
	})
	return got
}

func TestChatCollisionLengthContract(t *testing.T) {
	for _, tc := range []struct {
		preset, length int
		title, want    string
	}{
		{15, 13, "💬 光合作用｜简述反应原理", "💬 光合作用｜简述反应原理 2"},
		{15, 14, "💬 光合作用｜解释能量的来源", "💬 光合作用｜解释能量的来源 2"},
		{15, 15, "💬 光合作用｜解释能量转化过程", "💬 光合作用｜解释能量转化过程 2"},
		{15, 18, "💬 光合作用｜解释能量转化的基本原理", "💬 光合作用｜解释能量转化的基本原理 2"},
		{15, 19, "⚙️ Git｜Fix SSH keys", "⚙️ Git｜Fix SSH keys②"},
		{15, 20, "🧩 Image API｜Fix CORS", "🧩②Image API｜Fix CORS"},
		{15, 20, "💬 植物的生命活动｜解释树根如何吸收水分", "💬②植物的生命活动｜解释树根如何吸收水分"},
		{15, 20, "💬 植物的生命活动｜解释秋叶为何转为红色", "💬②植物的生命活动｜解释秋叶为何转为红色"},
		{30, 28, "🧩 Image API｜Fix upload retry", "🧩 Image API｜Fix upload retry 2"},
		{30, 29, "⚙️ Image API｜Fix upload retry", "⚙️ Image API｜Fix upload retry②"},
		{30, 30, "⚙️ Image API｜Fix upload errors", "⚙️②Image API｜Fix upload errors"},
	} {
		t.Run(fmt.Sprintf("%d/%d/%s", tc.preset, tc.length, tc.title), func(t *testing.T) {
			if utf8.RuneCountInString(tc.title) != tc.length {
				t.Fatal("wrong fixture length")
			}
			e, _ := chatTestEngine(t)
			call[Settings](t, e, "settings.save", map[string]int{"maxTitleLength": tc.preset})
			fixedChatTitle(t, e, tc.title)
			for i, want := range []string{tc.title, tc.want} {
				p, b := chatFixture(t, e, "codex", fmt.Sprint(i), "A")
				submitProven(t, e, p, b)
				got := waitChatDecision(t, e, p)
				if got.Status != "orca_candidate" || got.Title != want || len(got.Attempts) != 1 {
					t.Fatalf("got %q (%s, %s), want %q", got.Title, got.Status, got.Reason, want)
				}
				if ok, err := e.processSync(); !ok || err != nil {
					t.Fatal(ok, err)
				}
				got = revisionRecord(t, e, p.Revision)
				if got.SyncStatus != "synced" || got.Title != want || utf8.RuneCountInString(got.Title) > acceptedTitleLength(tc.preset) {
					t.Fatalf("sync %s, title %q", got.SyncStatus, got.Title)
				}
			}
			if got := call[Settings](t, e, "settings.get", nil); got.MaxTitleLength != tc.preset {
				t.Fatal("collision changed preset")
			}
		})
	}
}

func TestChatCollisionConcurrentReservations(t *testing.T) {
	const title = "⚙️ Image API｜Fix upload errors"
	e, _ := chatTestEngine(t)
	call[Settings](t, e, "settings.save", map[string]int{"maxTitleLength": 30})
	fixedChatTitle(t, e, title)
	generate := e.generate
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	e.generate = func(ctx context.Context, req attemptRequest, start func() error) modelResult {
		result := generate(ctx, req, start)
		select {
		case started <- struct{}{}:
		case <-release:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return result
	}
	var pending []submission
	for i := range 10 {
		p, b := chatFixture(t, e, "antigravity", fmt.Sprint(i), "A")
		submitProven(t, e, p, b)
		submitProven(t, e, p, b)
		pending = append(pending, p)
	}
	other, b := chatFixture(t, e, "antigravity", "other", "B")
	submitProven(t, e, other, b)
	eventually(t, func() bool { return len(started) == 2 })
	close(release)
	names := map[string]bool{}
	for _, p := range pending {
		got := waitChatDecision(t, e, p)
		if got.Status != "orca_candidate" || len(got.Attempts) != 1 || names[got.Title] {
			t.Fatalf("got %q (%s, %s)", got.Title, got.Status, got.Reason)
		}
		names[got.Title] = true
	}
	for _, gap := range " ②③④⑤⑥⑦⑧⑨⑩" {
		want := strings.Replace(title, " ", string(gap), 1)
		if !names[want] {
			t.Fatalf("missing %q", want)
		}
	}
	if got := waitChatDecision(t, e, other); got.Title != title || len(got.Attempts) != 1 {
		t.Fatal("cross-account reservation", got.Title)
	}
	for range len(pending) + 1 {
		if ok, err := e.processSync(); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	var committed int
	if err := e.db.QueryRow(`SELECT count(*) FROM title_operations WHERE claim_state='committed'
		AND write_started=1 AND write_receipt=3 AND readback_confirmed=1 AND attempts=1`).Scan(&committed); err != nil || committed != 11 {
		t.Fatal(committed, err)
	}
}

func TestChatCollisionSafety(t *testing.T) {
	const title = "🧩 Image API｜Fix CORS"
	for _, mode := range []string{"same manual title", "rebound", "unknown result"} {
		t.Run(mode, func(t *testing.T) {
			e, _ := chatTestEngine(t)
			fixedChatTitle(t, e, title)
			locked, a := chatFixture(t, e, "codex", "locked", "A")
			locked.CurrentTitle, locked.TitleOrigin = title, "manual"
			submitProven(t, e, locked, a)
			if got := waitChatDecision(t, e, locked); len(got.Attempts) != 0 || got.Status != "kept" {
				t.Fatal("manual owner was scheduled")
			}
			p, b := chatFixture(t, e, "codex", "new", "A")
			submitProven(t, e, p, b)
			got := waitChatDecision(t, e, p)
			if got.Title != "🧩②Image API｜Fix CORS" || got.Status != "orca_candidate" {
				t.Fatal(got.Title, got.Status)
			}
			writes := 0
			e.syncer = func(ctx context.Context, orca, before, desired string) error {
				if orca != p.OrcaID || desired != got.Title {
					t.Fatalf("wrong target or title %s %q", orca, desired)
				}
				origin := "auto"
				switch mode {
				case "same manual title":
					before, origin = desired, "manual"
				case "rebound":
					if _, err := e.db.Exec("UPDATE session_registry SET generation=generation+1 WHERE source_session=?", orca); err != nil {
						t.Fatal(err)
					}
				}
				_, err := SendOrcaChatWrite(ctx, b.TargetIdentity, before, origin, "", false, func() error {
					writes++
					return ErrSyncReadPending
				})
				return err
			}
			if ok, err := e.processSync(); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if mode == "unknown result" {
				if writes != 1 || revisionRecord(t, e, p.Revision).SyncStatus != "readback_required" ||
					call[accepted](t, e, "sync.retry", idRequest{ID: got.ID}).Accepted {
					t.Fatal("unconfirmed send became retryable")
				}
			} else if writes != 0 {
				t.Fatal("protected target received a frame")
			}
			if ok, err := e.processSync(); ok || err != nil {
				t.Fatal("unexpected retry", ok, err)
			}
			if owner, err := loadSession(t.Context(), e.db, locked.Agent, locked.SessionID); err != nil || !owner.manual || owner.title != title {
				t.Fatal("manual owner changed", err)
			}
		})
	}
}

func TestChatCollisionNumberFormat(t *testing.T) {
	const title = "🧩 Image API｜Fix CORS"
	for n, marker := range map[int]string{10: "⑩", 20: "⑳", 21: "㉑", 35: "㉟", 36: "㊱", 50: "㊿"} {
		if got := numberedChatTitle(title, n, 20); got != "🧩"+marker+"Image API｜Fix CORS" {
			t.Fatal(n, got)
		}
	}
	if numberedChatTitle(title, 51, 20) != "" || numberedChatTitle(title, 2, 19) != "" ||
		numberedChatTitle(title, 10, 22) != title+"⑩" || numberedChatTitle(title, 10, 23) != title+" 10" ||
		numberedChatTitle(title, 999, 24) != title+" 999" {
		t.Fatal("wrong length boundary")
	}
	for _, invalid := range []string{"🧩②Image API｜Fix CORS", "🧩 Image API｜Fix CORS!", "🧩 Image API｜Fix｜CORS"} {
		r := modelResult{status: "completed", decision: decision{Action: "rename", Title: invalid}}
		if _, status, _, _ := modelOutcome("", true, r, 15, 0); status != "failed" || correctionFeedback(r, "", 15) == nil {
			t.Fatal("model bypassed validation", invalid)
		}
	}
}

func TestVerifiedACPWorkspaceCollision(t *testing.T) {
	e, _ := chatTestEngine(t)
	project := DigestTitle("profile/account/folder")
	other := DigestTitle("profile/other/folder")
	for _, tc := range []struct{ label, proof, want string }{
		{"first", project, goodTitle},
		{"second", project, goodTitle + " 2"},
		{"otherAccount", other, goodTitle},
		{"noEvidence", "", goodTitle},
		{"alsoUnknown", "", goodTitle},
		{"malformed", "not a proof", goodTitle},
		{"rebound", project, goodTitle},
	} {
		if tc.label == "rebound" {
			if _, err := e.db.Exec("UPDATE session_registration_bindings SET ended_at=1 WHERE ended_at IS NULL"); err != nil {
				t.Fatal(err)
			}
		}
		p, b := chatFixture(t, e, "antigravity", tc.label, "slot-"+tc.label)
		p.Project, b.ChatProject = "", tc.proof
		submitProven(t, e, p, b)
		if got := waitChatDecision(t, e, p); got.Title != tc.want || got.Status != "orca_candidate" {
			t.Errorf("%s got %q %s, want %q", tc.label, got.Title, got.Status, tc.want)
		}
		if ok, err := e.processSync(); !ok || err != nil {
			t.Fatal(ok, err)
		}
		var scope string
		if err := e.db.QueryRow("SELECT source_scope FROM title_operations WHERE session_id=?", p.SessionID).Scan(&scope); err != nil || scope != p.SourceScope {
			t.Fatal("changed native write scope", scope, err)
		}
	}
}
