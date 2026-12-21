package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

type piTraceKey struct{}
type piTrace struct {
	mode      string
	db        *sql.DB
	t         *testing.T
	started   time.Time
	dropped   atomic.Bool
	recovered atomic.Bool
	calls     atomic.Int32
}

func TestPiClaimTransport(t *testing.T) {
	if os.Getenv("ATM_TEST_ISOLATION_ROOT") == "" {
		t.Skip("isolated replay only")
	}
	for _, mode := range []string{"cold", "load", "late-candidate", "lost-ack"} {
		t.Run(mode, func(t *testing.T) {
			trace := &piTrace{mode: mode, t: t, started: time.Now()}
			replayRegistryCase(t, "pi", "orca", trace)
			if (mode == "late-candidate" || mode == "lost-ack") && !trace.recovered.Load() {
				t.Fatal("missing injected timeout recovery")
			}
			t.Logf("mode=%s elapsed=%v rpc=%d native=1 orca=1 confirmed", mode, time.Since(trace.started), trace.calls.Load())
		})
	}
}
func (p *piTrace) setup(ctx context.Context, data string) context.Context {
	if p == nil {
		return ctx
	}
	db, err := sql.Open("sqlite", filepath.Join(data, "engine.sqlite3"))
	if err != nil {
		p.t.Fatal(err)
	}
	p.db = db
	p.t.Cleanup(func() { db.Close() })
	return context.WithValue(ctx, piTraceKey{}, p)
}

func (p *piTrace) pending(core *engine.Engine) func(context.Context, string, string, string) (bool, error) {
	if p == nil {
		return core.InboxPending
	}
	return func(ctx context.Context, agent, session, rev string) (bool, error) {
		start := time.Now()
		pending, err := core.InboxPending(ctx, agent, session, rev)
		p.t.Logf("pending=%v db=%v err=%v", pending, time.Since(start), err)
		return pending, err
	}
}

func (p *piTrace) handle(ctx context.Context, core *engine.Engine, method string, raw json.RawMessage) (any, error) {
	if p == nil || method != "title.claim" && method != "title.ack" {
		return core.Handle(ctx, method, raw)
	}
	start := time.Now()
	result, err := core.Handle(ctx, method, raw)
	var state struct {
		Status   string
		Accepted bool
	}
	_ = json.Unmarshal(replayJSON(result), &state)
	p.t.Logf("engine=%s elapsed=%v status=%s accepted=%t err=%v", method, time.Since(start), state.Status, state.Accepted, err)
	if err == nil && (p.mode == "late-candidate" && state.Status == "claimed" || p.mode == "lost-ack" && method == "title.ack" && state.Accepted) && p.dropped.CompareAndSwap(false, true) {
		// Commit in the engine, then hold its reply beyond the real pipe deadline.
		time.Sleep(1100 * time.Millisecond)
	}
	return result, err
}

func (p *piTrace) call(ctx context.Context, pipe string, req ipc.Request) (ipc.Response, error) {
	if p == nil || req.Method != "title.claim" && req.Method != "title.ack" {
		return ipc.Call(ctx, pipe, req)
	}
	p.calls.Add(1)
	start := time.Now()
	response, err := ipc.Call(ctx, pipe, req)
	var state struct{ Status string }
	_ = json.Unmarshal(response.Result, &state)
	if err != nil || state.Status != "pending" {
		p.t.Logf("client=%s total=%v status=%s err=%v", req.Method, time.Since(start), state.Status, err)
	}
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() || !p.dropped.Load() || !p.recovered.CompareAndSwap(false, true) {
		return response, err
	}
	var fields struct{ ID, WriteToken string }
	if json.Unmarshal(req.Params, &fields) != nil {
		p.t.Fatal("invalid request")
	}
	var started, confirmed int
	var token string
	if err := p.db.QueryRow("SELECT write_started,readback_confirmed,write_token FROM title_operations WHERE surface='native'").Scan(&started, &confirmed, &token); err != nil {
		p.t.Fatal(err)
	}
	p.t.Logf("timeout persisted started=%d confirmed=%d", started, confirmed)
	if req.Method == "title.claim" && fields.ID == "" && fields.WriteToken == "" && started == 0 && confirmed == 0 {
		again, err := ipc.Call(ctx, pipe, req)
		var reply struct{ Candidate *struct{ WriteToken string } }
		if err != nil || !again.OK || json.Unmarshal(again.Result, &reply) != nil || reply.Candidate == nil || reply.Candidate.WriteToken != token {
			p.t.Fatal("reservation not recovered", err)
		}
		return again, nil
	}
	if req.Method == "title.ack" && started == 1 && confirmed == 1 && fields.WriteToken == token {
		return ipc.Call(ctx, pipe, req)
	}
	return response, err
}

func (p *piTrace) load(ctx context.Context, pipe string, params map[string]any) func() {
	if p == nil || p.mode != "load" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	var count atomic.Int32
	req := ipc.Request{V: 1, Method: "event.eligibility", Params: replayJSON(map[string]any{"agent": "pi", "sessionId": params["sessionId"], "revision": params["revision"], "sourceScope": params["sourceScope"]})}
	for range 4 {
		workers.Go(func() {
			for ctx.Err() == nil {
				reply, err := ipc.Call(ctx, pipe, req)
				if err == nil && reply.OK {
					count.Add(1)
				}
				time.Sleep(4 * time.Millisecond)
			}
		})
	}
	return func() {
		cancel()
		workers.Wait()
		p.t.Logf("load eligibility calls=%d", count.Load())
		if count.Load() == 0 {
			p.t.Error("load not exercised")
		}
	}
}
