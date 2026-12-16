package engine

import (
	"context"
	"testing"
	"time"
)

type namingBurstProgress struct {
	Total, Queued, Running, Kept int
	Slow, Rebound                string
	ReboundStarts                int
}

func waitNamingBurst(t *testing.T, e *Engine, released bool) {
	t.Helper()
	const want = 99
	const stall = 6 * time.Second
	const limit = 90 * time.Second
	started := time.Now()
	end := started.Add(limit)
	ctx, cancel := context.WithDeadline(t.Context(), end)
	defer cancel()
	lastProgress := started
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var prior namingBurstProgress
	for {
		deadline := lastProgress.Add(stall)
		if now := time.Now(); !now.Before(end) || !now.Before(deadline) {
			t.Fatalf("naming burst timed out: released=%t elapsed=%v idle=%v progress=%+v",
				released, now.Sub(started), now.Sub(lastProgress), prior)
		}
		readCtx, cancelRead := context.WithDeadline(ctx, deadline)
		var p namingBurstProgress
		err := e.readDB.QueryRowContext(readCtx, `SELECT count(*),count(*) FILTER (WHERE status='queued'),
			count(*) FILTER (WHERE status='running'),count(*) FILTER (WHERE status='kept'),
			(SELECT status FROM events WHERE revision='slow'),
			(SELECT status FROM events WHERE revision='rebound'),
			(SELECT count(*) FROM attempts a JOIN events e ON e.id=a.event_id WHERE e.revision='rebound')
			FROM events WHERE revision GLOB 'round-*'`).
			Scan(&p.Total, &p.Queued, &p.Running, &p.Kept, &p.Slow, &p.Rebound, &p.ReboundStarts)
		cancelRead()
		if err != nil {
			t.Fatalf("read naming burst progress: released=%t last=%+v: %v", released, prior, err)
		}
		if p.Total != want || p.Total != p.Queued+p.Running+p.Kept || p.Kept < prior.Kept || p.Slow != "stale" {
			t.Fatalf("unexpected naming burst state: released=%t progress=%+v", released, p)
		}
		if !released && (p.Rebound != "queued" || p.ReboundStarts != 0) {
			t.Fatalf("same session started before the late response was released: %+v", p)
		}
		if released && (p.ReboundStarts > 1 || p.Rebound != "queued" && p.Rebound != "running" && p.Rebound != "kept") {
			t.Fatalf("unexpected rebound state after the late response: %+v", p)
		}
		if p.Kept == want && (!released || p.Rebound == "kept" && p.ReboundStarts == 1) {
			t.Logf("naming burst progressed: released=%t elapsed=%v progress=%+v", released, time.Since(started), p)
			return
		}
		// 只有已提交的完成记录或首次回绑调用才重置停滞计时。
		if p.Kept > prior.Kept || p.ReboundStarts > prior.ReboundStarts {
			lastProgress = time.Now()
		}
		prior = p
		<-tick.C
	}
}
