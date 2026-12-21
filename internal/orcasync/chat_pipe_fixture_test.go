package orcasync

import (
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type pausedChatDeadline struct {
	net.Conn
	ctx    context.Context
	paused chan struct{}
	resume chan struct{}
}

func (p *pausedChatDeadline) SetDeadline(deadline time.Time) error {
	close(p.paused)
	select {
	case <-p.resume:
	case <-p.ctx.Done():
		return p.ctx.Err()
	}
	return p.Conn.SetDeadline(deadline)
}

func fixtureChatPipe(ctx context.Context, t *testing.T, source orcaSource, sends *atomic.Int32, changed *atomic.Bool, peer string, beforeReply func(), attested *atomic.Pointer[string]) (*authenticatedOrcaPipe, error) {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		dec, enc := json.NewDecoder(server), json.NewEncoder(server)
		for {
			var req struct {
				ID, Method, AuthToken string
				ExpectedRuntimeSource *orcaSource
				Params                map[string]any
			}
			if dec.Decode(&req) != nil {
				return
			}
			result := map[string]any{"runtimeId": source.RuntimeID, "hostDescriptor": map[string]string{"installationId": source.SourceID}}
			switch req.Method {
			case "status.get":
			case "agentSession.rename":
				sourceCondition, present := req.Params["expectedNameSource"]
				var expected any = "Orca baseline"
				if peer == "ordinary-bot-null" {
					expected = nil
				}
				host := "host-chat"
				if peer == "acp-recovery" {
					host = acpChat
				}
				prior, hasExpected := req.Params["expectedName"]
				if !present || sourceCondition != nil || req.AuthToken != "fixture-auth" || req.ExpectedRuntimeSource == nil || *req.ExpectedRuntimeSource != source ||
					req.Params["sessionId"] != host || !hasExpected || prior != expected || req.Params["name"] != fixtureChatTitle {
					t.Error("rename was not addressed to the observed peer and baseline")
					return
				}
				sends.Add(1)
				if peer == "unattributed-same-name" || peer == "ordinary-user-picked-same-name" {
					// A user picked the candidate before the rename arrived.
					changed.Store(true)
				}
				if !changed.Swap(true) && peer != "unattributed-change" {
					attested.Store(&req.ID)
				}
				beforeReply()
				if peer == "lost-receipt" || peer == "ordinary-lost-reply" {
					return
				}
				result = map[string]any{"applied": true, "name": fixtureChatTitle}
				if peer == "ordinary-wrong-name" {
					result["name"] = "unrelated name"
				}
			default:
				t.Errorf("unexpected pipe method: %s", req.Method)
				return
			}
			if enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": result}) != nil {
				return
			}
		}
	}()
	return authenticateOrcaPipe(ctx, client, source, "fixture-auth", func() bool { return true })
}
