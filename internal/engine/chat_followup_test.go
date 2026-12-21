package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
)

// 使用真实收件、操作台账和提交事务。只有模型和两端读写使用夹具。
type followUpFixture struct {
	e                             *Engine
	p                             submission
	b                             OrcaIngressEvidence
	host, native, candidate, race string
	calls, sends                  atomic.Int32
}

func newFollowUpFixture(t *testing.T, agent string) *followUpFixture {
	f := &followUpFixture{e: engineAt(t, t.TempDir(), nil), candidate: goodTitle}
	f.p, f.b = chatFixture(t, f.e, agent, "one", "A")
	f.b.TargetIdentity = DigestTitle("process") + "." + DigestTitle("physical")
	f.host = *f.p.OrcaTitle
	if agent == "antigravity" {
		f.native = "原生自动摘要"
	}
	f.attach(t)
	f.run(t, "", goodTitle)
	return f
}

func (f *followUpFixture) attach(t *testing.T) {
	f.e.syncer = func(ctx context.Context, hostID, before, desired string) error {
		intent, _ := OrcaChatSync(ctx)
		target, ok := SyncTargetFromContext(ctx)
		if !ok || target.Agent != f.p.Agent || target.SessionID != f.p.SessionID || target.NativeHandle != f.p.OrcaNativeHandle ||
			hostID != f.p.OrcaID || before != f.host || desired != f.candidate {
			t.Fatal("wrong destination, baseline or candidate", target, hostID, before, desired)
		}
		if f.race != "" {
			f.host = f.race
		}
		sent, err := SendOrcaChatWrite(ctx, intent.Target, f.host, f.p.OrcaOrigin, f.native, false, func() error {
			f.sends.Add(1)
			f.host = desired
			if intent.Writer == OrcaChatForward {
				f.native = desired
			}
			return nil
		})
		if err != nil || !sent {
			return err
		}
		return ConfirmOrcaChatReply(ctx, intent.Target, desired, "manual", f.native, false)
	}
	f.e.generate = func(_ context.Context, req attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		var data struct {
			Current string `json:"current_title"`
		}
		if json.Unmarshal(req.payload, &data) != nil || f.calls.Add(1) > 1 && data.Current != f.host {
			t.Errorf("model current title = %q, want %q", data.Current, f.host)
		}
		d := decision{Action: "rename", Title: f.candidate}
		if f.candidate == "" {
			d = decision{Action: "keep", Title: f.host, Reason: "延续原标题目标。"}
		}
		return modelResult{status: "completed", decision: d}
	}
}

func (f *followUpFixture) prepare(t *testing.T, ask string) {
	t.Helper()
	p, b := &f.p, &f.b
	if ask != "" {
		p.Turns = append(p.Turns, turn{"user", ask}, turn{"assistant", "回答"})
		p.Revision = fmt.Sprintf("next-%d", len(p.Turns))
		b.Revision, b.HostRevision = p.Revision, "host-"+p.Revision
		source := SessionSource{p.Agent, "orca", b.RegistryScope}
		if err := f.e.ObserveSessions(t.Context(), source, []SessionSighting{{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: b.Scope, Revision: b.HostRevision, State: "ready", Verified: true}}, nil); err != nil {
			t.Fatal(err)
		}
		state := call[titleEligibility](t, f.e, "event.eligibility", sessionRequest{p.Agent, p.SessionID, p.Revision, b.Scope})
		p.Observation.Version, p.ProtectionEpoch = *state.ObservationVersion, &state.Epoch
		title := f.host
		p.OrcaOrigin, p.OrcaTitle = "manual", &title
	}
	p.TurnCount = len(p.Turns) / 2
	p.TitleOrigin, p.CurrentTitle, b.NativeBaseline = "unknown", f.native, f.native
}

func (f *followUpFixture) run(t *testing.T, ask, candidate string) {
	t.Helper()
	f.candidate = candidate
	f.prepare(t, ask)
	before := f.sends.Load()
	if res, err := f.e.submit(WithOrcaIngressBinding(t.Context(), f.b), f.p); err != nil || !res.Accepted || res.Status == InboxSkippedProtected {
		t.Fatal("follow-up rejected", res, err)
	}
	got := waitChatDecision(t, f.e, f.p)
	if candidate == "" {
		if got.Status != "kept" || got.Reason != decisionKeepGoal || f.sends.Load() != before {
			t.Fatal(got)
		}
		return
	}
	if got.Status != "orca_candidate" || got.Title != candidate {
		t.Fatal(got.Status, got.Title, got.Reason)
	}
	if ok, err := f.e.processSync(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if f.race != "" {
		return
	}
	if got := revisionRecord(t, f.e, f.p.Revision); got.SyncStatus != "synced" || !f.confirmed(t, candidate) || f.host != candidate || f.sends.Load() != before+1 {
		t.Fatal(got.SyncStatus, f.host, f.sends.Load())
	}
}

func TestChatFollowUpUsesLastConfirmedTitle(t *testing.T) {
	for _, agent := range []string{"codex", "antigravity", "claude"} {
		t.Run(agent, func(t *testing.T) {
			f := newFollowUpFixture(t, agent)
			f.run(t, "构建路径还需要哪些权限？", "")
			f.run(t, "换个话题，请解释月食的成因。", "💬 月食｜成因说明")
			dir := f.e.dir
			if err := f.e.Close(); err != nil {
				t.Fatal(err)
			}
			f.e = engineAt(t, dir, nil)
			f.b.TargetIdentity = DigestTitle("new process") + "." + DigestTitle("physical")
			f.attach(t)
			f.run(t, "现在请说明光纤怎样传输信号。", "💬 光纤｜信号传输")
			if f.sends.Load() != 3 || f.calls.Load() != 4 || agent == "antigravity" && f.native != "原生自动摘要" {
				t.Fatal(f.sends.Load(), f.calls.Load(), f.native)
			}
			submitProven(t, f.e, f.p, f.b)
			if f.calls.Load() != 4 || f.sends.Load() != 3 {
				t.Fatal("duplicate follow-up")
			}
		})
	}
}

func TestChatFollowUpConcurrentRecovery(t *testing.T) {
	for _, agent := range []string{"codex", "antigravity", "claude"} {
		t.Run(agent, func(t *testing.T) {
			f := newFollowUpFixture(t, agent)
			f.prepare(t, "换个话题，请解释光纤如何传输信号。")
			f.candidate = "💬 光纤｜信号传输"
			submitProven(t, f.e, f.p, f.b)
			if got := waitChatDecision(t, f.e, f.p); got.Status != "orca_candidate" {
				t.Fatal(got.Status)
			}
			// 独立补采恰在模型完成与发帧之间拿到同一轮的新观察版本。
			state := call[titleEligibility](t, f.e, "event.eligibility", sessionRequest{agent, f.p.SessionID, f.p.Revision, f.b.Scope})
			f.p.Observation.Version = *state.ObservationVersion
			submitProven(t, f.e, f.p, f.b)
			if ok, err := f.e.processSync(); !ok || err != nil {
				t.Fatal(ok, err)
			}
			got := revisionRecord(t, f.e, f.p.Revision)
			if got.SyncStatus != "synced" || f.calls.Load() != 2 || f.sends.Load() != 2 || f.host != f.candidate {
				t.Fatal(got.SyncStatus, f.calls.Load(), f.sends.Load(), f.host)
			}
		})
	}
}

func (f *followUpFixture) expectProtected(t *testing.T) {
	t.Helper()
	n, w := f.calls.Load(), f.sends.Load()
	got, err := f.e.submit(WithOrcaIngressBinding(t.Context(), f.b), f.p)
	if err != nil || got.Status != InboxSkippedProtected || f.calls.Load() != n || f.sends.Load() != w {
		t.Fatal(got, err, f.calls.Load(), f.sends.Load())
	}
}

func TestChatFollowUpProtectsObservableUserChange(t *testing.T) {
	const desired = "💬 光纤｜信号传输"
	for _, agent := range []string{"codex", "antigravity", "claude"} {
		for _, manual := range []string{"人工固定", desired} {
			t.Run(agent+"/"+manual, func(t *testing.T) {
				f := newFollowUpFixture(t, agent)
				f.race = manual
				f.run(t, "换题，请解释光纤如何传输信号。", desired)
				var started, receipt, readback int
				err := f.e.db.QueryRow("SELECT write_started,write_receipt,readback_confirmed FROM title_operations WHERE source_revision=?", f.p.Revision).Scan(&started, &receipt, &readback)
				if err != nil || started != 0 || receipt != 0 || readback != 0 || f.sends.Load() != 1 || f.host != manual {
					t.Fatal(err, started, receipt, readback, f.sends.Load(), f.host)
				}
				f.host = goodTitle
				f.prepare(t, "改回原名也不解锁，请介绍恒星。")
				f.expectProtected(t)
				state := call[titleEligibility](t, f.e, "event.eligibility", sessionRequest{agent, f.p.SessionID, f.p.Revision, f.b.Scope})
				if !state.Locked || state.Epoch != 1 {
					t.Fatal("lost manual lock", state)
				}
			})
		}
	}
}

func TestChatFollowUpNeedsExactReceipt(t *testing.T) {
	for _, tc := range []struct{ name, statement string }{
		{"no-receipt", "UPDATE title_operations SET write_receipt=0"},
		{"pending", "UPDATE title_operations SET readback_confirmed=0,claim_state='claimed',write_receipt=0"},
		{"no-op", "DELETE FROM title_operations"},
		{"account", "UPDATE title_operations SET source_scope='other'"},
		{"generation", "UPDATE title_operations SET write_token='old'"},
		{"host", "UPDATE events SET orca_id='other'"},
		{"native", "UPDATE events SET native_handle='other'"},
		{"epoch", "UPDATE sessions SET protection_epoch=protection_epoch+1"},
		{"lock", "UPDATE sessions SET manual=1,protection_reason='manual_locked'"},
		{"restarted-legacy", "UPDATE title_operations SET host_target=substr(host_target,1,64)"},
		{"workspace", ""},
		{"source-regressed", ""},
		{"native-changed", ""},
	} {
		for _, agent := range []string{"antigravity", "claude"} {
			t.Run(agent+"/"+tc.name, func(t *testing.T) {
				f := newFollowUpFixture(t, agent)
				if tc.statement != "" {
					if _, err := f.e.db.Exec(tc.statement); err != nil {
						t.Fatal(err)
					}
				}
				f.prepare(t, "现在改问月球。")
				switch tc.name {
				case "workspace":
					f.b.TargetIdentity = DigestTitle("process") + "." + DigestTitle("recreated")
				case "restarted-legacy":
					f.b.TargetIdentity = DigestTitle("restarted") + "." + DigestTitle("physical")
				case "source-regressed":
					f.p.OrcaOrigin = "auto"
				case "native-changed":
					f.b.NativeBaseline, f.p.CurrentTitle = "手工改名", "手工改名"
				}
				f.expectProtected(t)
			})
		}
	}
}
func TestChatFollowUpKeepSurvivesRestartEcho(t *testing.T) {
	f := newFollowUpFixture(t, "antigravity")
	f.run(t, "继续原题，简短复述。", "")
	f.p.Observation.Version = *call[titleEligibility](t, f.e, "event.eligibility", sessionRequest{f.p.Agent, f.p.SessionID, f.p.Revision, f.b.Scope}).ObservationVersion
	f.b.Writer = ""
	f.expectProtected(t)
	list := func() registryRecord {
		return call[registryList](t, f.e, "records.sessions.list", registryListRequest{View: "conversations"}).Items[0]
	}
	row := list()
	if row.NamingReason != decisionKeepGoal || row.OrcaStatus == "synced" || row.Locked || row.InboxReason != "" || row.OrcaTitle != goodTitle {
		t.Fatalf("same-round echo replaced a real keep decision: %+v", row)
	}
	if _, err := f.e.db.Exec("UPDATE event_inbox SET status='terminal_failed',error_code='external_forward_failed' WHERE status='skipped_protected'"); err != nil {
		t.Fatal(err)
	}
	if row := list(); row.InboxReason != "external_forward_failed" {
		t.Fatal("real delivery failure lost", row)
	}
}

func TestChatFollowUpCannotReclaimEarlierTitle(t *testing.T) {
	for _, agent := range []string{"codex", "antigravity", "claude"} {
		t.Run(agent, func(t *testing.T) {
			f := newFollowUpFixture(t, agent)
			f.run(t, "改问月球的起源。", "💬 月球｜起源")
			source := SessionSource{agent, "orca", f.b.RegistryScope}
			p := SessionSighting{SessionID: f.b.OrcaID, NativeID: f.b.SessionID, NativeScope: f.b.Scope,
				State: "protected", Reason: "manual_lock", ManualTitle: goodTitle, Verified: true, Authoritative: true, ObservedAt: f.e.now().UnixMilli() + 1}
			observe := func(p SessionSighting, wantLocked bool) {
				t.Helper()
				if err := f.e.ProtectChatTitle(t.Context(), source, p); err != nil {
					t.Fatal(err)
				}
				state := call[titleEligibility](t, f.e, "event.eligibility", sessionRequest{agent, f.p.SessionID, f.p.Revision, f.b.Scope})
				if state.Locked != wantLocked {
					t.Fatal(state)
				}
			}
			other := p
			other.NativeScope = DigestTitle("other")
			observe(other, false)
			same := p
			same.ManualTitle = f.host
			observe(same, false)
			observe(p, true)
			observe(same, true)
			f.prepare(t, "再改问光纤。")
			f.expectProtected(t)
		})
	}
}
