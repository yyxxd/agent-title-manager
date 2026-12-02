package engine

import (
	"context"
	"testing"
	"time"
)

const unboundFixtureSQL = `
INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES
 ('codex','eligible','r','规范标题',0,''),
 ('codex','manual','r','规范标题',1,''),
 ('codex','newer-terminal','r','规范标题',0,''),
 ('codex','mismatch','r','旧标题',0,''),
 ('codex','review','r','规范标题',0,''),
 ('codex','newer-applied','r','规范标题',0,''),
 ('codex','unknown-origin','r','规范标题',0,''),
 ('codex','manual-origin','r','规范标题',0,'');
INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,review_only,created,updated) VALUES
 ('eligible','codex','eligible','r','','规范标题','applied','','','unbound',0,10,11),
 ('manual','codex','manual','r','','规范标题','applied','','','unbound',0,10,11),
 ('newer-terminal','codex','newer-terminal','r','','规范标题','applied','','','unbound',0,10,11),
 ('newer-terminal-later','codex','newer-terminal','r2','','规范标题','native','','','synced',0,12,13),
 ('mismatch','codex','mismatch','r','','规范标题','applied','','','unbound',0,10,11),
 ('review','codex','review','r','','规范标题','applied','','','unbound',1,10,11),
 ('newer-applied','codex','newer-applied','r','','规范标题','applied','','','unbound',0,10,11),
 ('newer-applied-later','codex','newer-applied','r2','','规范标题','applied','','','',0,12,13),
 ('unknown-origin','codex','unknown-origin','r','','规范标题','applied','','','unbound',0,10,11),
 ('manual-origin','codex','manual-origin','r','','规范标题','applied','','','unbound',0,10,11);`

func TestSyncCallTimeoutCoversNativeBudget(t *testing.T) {
	reported := make(chan time.Duration, 1)
	e := engineAt(t, t.TempDir(), func(ctx context.Context, _, _, _ string) error {
		deadline, ok := ctx.Deadline()
		if !ok {
			reported <- 0
			return nil
		}
		select {
		case reported <- time.Until(deadline):
		default:
		}
		return nil
	})
	_, err := e.db.Exec(`
		INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('codex','timeout','r','规范标题',0,'orca');
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated)
			VALUES('pending','codex','timeout','r','','规范标题','applied','orca','旧标题','auto','pending',1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	signal(e.syncWake)
	select {
	case remaining := <-reported:
		if remaining < 18*time.Second || remaining > syncCallTimeout {
			t.Fatalf("同步调用预算不足: %v", remaining)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("同步调用未被触发")
	}
	eventually(t, func() bool {
		var status string
		return e.db.QueryRow("SELECT sync_status FROM events WHERE id='pending'").Scan(&status) == nil && status == "synced"
	})
}

func TestUnboundRetryTargetGuards(t *testing.T) {
	e := engineAt(t, t.TempDir(), func(context.Context, string, string, string) error { return nil })
	e.cancel()
	if _, err := e.db.Exec(unboundFixtureSQL); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	target, err := e.UnboundRetryTarget(ctx, "eligible")
	if err != nil || target.ID != "eligible" || target.Title != "规范标题" || target.SessionRevision != "r" || target.OrcaID != "" {
		t.Fatalf("eligible target: %+v, %v", target, err)
	}
	for _, id := range []string{"manual", "newer-terminal", "mismatch", "review", "newer-applied", "synced"} {
		if _, err := e.UnboundRetryTarget(ctx, id); err == nil {
			t.Fatalf("%s 不应允许补同步", id)
		}
	}
	for _, grouped := range []bool{false, true} {
		page := call[recordList](t, e, "records.list", listRequest{Grouped: grouped, Filter: "all", Limit: 50})
		found := map[string]bool{}
		for _, item := range page.Items {
			found[item.ID] = item.CanRebind
		}
		for _, id := range []string{"eligible", "unknown-origin", "manual-origin"} {
			if !found[id] {
				t.Fatalf("grouped=%v: %s 应显示补同步", grouped, id)
			}
		}
		for _, id := range []string{"manual", "newer-terminal", "mismatch", "review", "newer-applied"} {
			if found[id] {
				t.Fatalf("grouped=%v: %s 不应显示补同步", grouped, id)
			}
		}
	}
}

func TestRetryUnboundQueuesOnlyAfterPolicyCheck(t *testing.T) {
	e := engineAt(t, t.TempDir(), func(context.Context, string, string, string) error { return nil })
	e.cancel()
	if _, err := e.db.Exec(unboundFixtureSQL); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	bind := func(id, origin string) ConfirmedBinding {
		return ConfirmedBinding{
			ID: id, Agent: "codex", SessionID: id, Revision: "r", NativeTitle: "规范标题", SessionRevision: "r",
			OrcaID: "orca-1", OrcaTitle: "旧标题", Origin: origin, NativeHandle: "native",
		}
	}
	for _, origin := range []string{"manual", "unknown"} {
		id := origin + "-origin"
		status, err := e.RetryUnbound(ctx, bind(id, origin))
		if err != nil || status != "protected" {
			t.Fatalf("%s: status=%q err=%v", id, status, err)
		}
	}
	var protected int
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE sync_status='protected' AND orca_id='orca-1'`).Scan(&protected); err != nil || protected != 2 {
		t.Fatalf("受保护记录不应排队: %d, %v", protected, err)
	}
	if _, err := e.RetryUnbound(ctx, bind("manual", "auto")); err != nil {
		t.Fatal(err)
	}
	status, err := e.RetryUnbound(ctx, bind("eligible", "auto"))
	if err != nil || status != "pending" {
		t.Fatalf("eligible: status=%q err=%v", status, err)
	}
	var orcaID, orcaBase, origin, syncStatus, sessionOrca string
	err = e.db.QueryRowContext(ctx, `SELECT e.orca_id,e.orca_base,e.orca_origin,e.sync_status,s.orca_id
		FROM events e JOIN sessions s USING(agent,session_id) WHERE e.id='eligible'`).
		Scan(&orcaID, &orcaBase, &origin, &syncStatus, &sessionOrca)
	if err != nil || orcaID != "orca-1" || orcaBase != "旧标题" || origin != "auto" || syncStatus != "pending" || sessionOrca != "orca-1" {
		t.Fatalf("补绑结果错误: %q %q %q %q %q, %v", orcaID, orcaBase, origin, syncStatus, sessionOrca, err)
	}
	if _, err := e.UnboundRetryTarget(ctx, "eligible"); err == nil {
		t.Fatal("已补绑记录仍可重复补同步")
	}
}
