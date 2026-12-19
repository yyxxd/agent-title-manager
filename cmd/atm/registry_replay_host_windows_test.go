package main

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

type replayTitleFiles struct {
	native, orca string
	orcaWrites   *atomic.Int32
}

func (f replayTitleFiles) writeOrca(ctx context.Context, id, expected, title string) error {
	native, err := os.ReadFile(f.native)
	if err != nil {
		return err
	}
	dest, ok := engine.SyncTargetFromContext(ctx)
	if !ok || dest.ExpectedTitle != string(native) || id != replayOrca {
		return engine.ErrSyncStale
	}
	before, err := os.ReadFile(f.orca)
	if err != nil {
		return err
	}
	if string(before) != expected {
		return engine.ErrSyncSkipped
	}
	if err := engine.InspectSyncEndpoint(ctx, f.orca, string(before), "auto"); err != nil {
		return err
	}
	if err := engine.BeginSyncWrite(ctx, f.orca); err != nil {
		return err
	}
	if err := os.WriteFile(f.orca, []byte(title), 0600); err != nil {
		return err
	}
	f.orcaWrites.Add(1)
	if err := engine.RecordSyncReceipt(ctx, f.orca); err != nil {
		return err
	}
	after, err := os.ReadFile(f.orca)
	if err != nil {
		return err
	}
	return engine.InspectSyncEndpoint(ctx, f.orca, string(after), "auto")
}

func replayIPC[T any](t *testing.T, ctx context.Context, scope, method string, params map[string]any) T {
	t.Helper()
	var result T
	trace, _ := ctx.Value(piTraceKey{}).(*piTrace)
	response, err := trace.call(ctx, scope, ipc.Request{V: 1, Method: method, Params: replayJSON(params)})
	if err != nil || !response.OK {
		t.Fatalf("%s: %v %s", method, err, response.Error)
	}
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func replayOffer(t *testing.T, ctx context.Context, pipe string, core *engine.Engine, p registryReplaySource, item engine.SessionSighting, files replayTitleFiles, round int) {
	t.Helper()
	started, err := core.StartRegistryRecovery(ctx, p.source.Identity, &item)
	if err != nil || !started {
		t.Fatalf("source recovery claim: %v %v", started, err)
	}
	token, err := core.RegistryRecoveryToken(ctx, p.source.Identity, item)
	if err != nil || token == "" {
		t.Fatalf("recovery token: %v", err)
	}
	params := map[string]any{"agent": p.agent, "sessionId": item.NativeID, "revision": item.Revision, "sourceScope": item.NativeScope}
	eligible := replayIPC[struct {
		Epoch              int64
		ObservationVersion string
	}](t, ctx, pipe, "event.eligibility", params)
	native, err := os.ReadFile(files.native)
	if err != nil {
		t.Fatal(err)
	}
	params["currentTitle"], params["titleOrigin"] = string(native), "auto"
	params["observation"] = map[string]string{"version": eligible.ObservationVersion, "scope": item.NativeScope}
	params["recoveryToken"], params["protectionEpoch"], params["turnCount"] = token, eligible.Epoch, round
	params["turns"] = []map[string]string{{"role": "user", "text": "修复本地夹具中的构建路径"}, {"role": "assistant", "text": "构建路径已经验证"}}
	if p.entry != "native" {
		handle := item.NativeID
		if p.agent == "pi" {
			handle = p.file
		}
		params["hostSessionHint"], params["nativeHandle"] = item.SessionID, handle
	}
	type receipt struct{ Accepted, Duplicate bool }
	if r := replayIPC[receipt](t, ctx, pipe, "event.submit", params); !r.Accepted || r.Duplicate {
		t.Fatalf("incoming receipt %+v", r)
	}
	if r := replayIPC[receipt](t, ctx, pipe, "event.submit", params); !r.Accepted || !r.Duplicate {
		t.Fatalf("duplicate receipt %+v", r)
	}
	if err := core.FinishRegistryRecovery(ctx, p.source.Identity, item, true); err != nil {
		t.Fatal(err)
	}
}

func replayNativeWrite(t *testing.T, ctx context.Context, pipe string, core *engine.Engine, p registryReplaySource, item engine.SessionSighting, files replayTitleFiles) {
	t.Helper()
	claim := map[string]any{"agent": p.agent, "sessionId": item.NativeID, "revision": item.Revision,
		"sourceScope": item.NativeScope, "currentTitle": "", "nativeWriteProtocol": 1}
	type permit struct {
		Candidate *struct{ ID, Title, WriteToken string }
		Status    string
	}
	trace, _ := ctx.Value(piTraceKey{}).(*piTrace)
	defer trace.load(ctx, pipe, claim)()
	var result permit
	waitRegistryReplay(t, ctx, func() bool {
		result = replayIPC[permit](t, ctx, pipe, "title.claim", claim)
		return result.Candidate != nil
	}, "native candidate")
	candidate := result.Candidate
	claim["id"], claim["writeToken"] = candidate.ID, candidate.WriteToken
	if permit := replayIPC[permit](t, ctx, pipe, "title.claim", claim); permit.Status != "authorized" {
		t.Fatalf("write permit %+v", permit)
	}
	if err := os.WriteFile(files.native, []byte(candidate.Title), 0600); err != nil {
		t.Fatal(err)
	}
	confirmed, err := os.ReadFile(files.native)
	if err != nil {
		t.Fatal(err)
	}
	// Recover a lost native receipt without authorizing a second physical write.
	recheck := map[string]any{"agent": p.agent, "sessionId": item.NativeID, "revision": item.Revision,
		"sourceScope": item.NativeScope, "currentTitle": string(confirmed), "nativeWriteProtocol": 1}
	if pending := replayIPC[permit](t, ctx, pipe, "title.claim", recheck); pending.Status != "readback_pending" || pending.Candidate != nil {
		t.Fatalf("missing native receipt authorized another write: %+v", pending)
	}
	waitReplayRecord(t, ctx, core, p, "all", func(row replayVisibleRow) bool {
		return row.Revision == item.Revision && row.RecoveryStatus == "native_readback_pending"
	})
	replayAssertTitle(t, files.orca, "Fixture Orca baseline")
	claim["observedTitle"] = string(confirmed)
	for range 2 {
		if ack := replayIPC[struct{ Accepted bool }](t, ctx, pipe, "title.ack", claim); !ack.Accepted {
			t.Fatal("readback rejected")
		}
	}
}
