package engine

import (
	"context"
	"time"
)

// CanaryOrcaWriter delegates a rename to the exact checked Orca endpoint. A
// terminal label is independent of the provider's title.
type CanaryOrcaWriter struct {
	Read          func(context.Context) (string, error)
	Rename        func(context.Context, string, string) error
	TerminalLabel bool
}

func (e *Engine) SetCanaryOrcaWriter(writer CanaryOrcaWriter) error {
	if e.canary == nil || e.canary.target.OrcaID == "" || writer.Read == nil || writer.Rename == nil || e.canary.model != nil {
		return ErrCanaryWriteBlocked
	}
	e.canary.orca = &writer
	return nil
}

func (e *Engine) runCanaryOrca() {
	timer := time.NewTicker(300 * time.Millisecond)
	defer timer.Stop()
	for e.canary.live() {
		select {
		case <-e.ctx.Done():
			return
		case <-timer.C:
			if e.dispatchCanaryOrca(e.ctx) {
				return
			}
		}
	}
}

func (e *Engine) dispatchCanaryOrca(ctx context.Context) bool {
	c := e.canary
	t := c.target
	p := scopedClaimRequest{claimRequest: claimRequest{Agent: t.Agent, SessionID: t.NativeID,
		CurrentTitle: t.BeforeTitle, Revision: t.Revision}, SourceScope: t.NativeScope, NativeWriteProtocol: 2}
	result, err := e.claimWithWriter(ctx, p)
	if err != nil || result.Candidate == nil {
		return false
	}
	candidate := result.Candidate
	before, err := c.orca.Read(ctx)
	if err != nil || before != t.OrcaBeforeTitle {
		return true
	}
	p.ID, p.WriteToken = candidate.ID, candidate.WriteToken
	permit, err := e.claimWithWriter(ctx, p)
	if err != nil || permit.Status != "authorized" || !c.live() {
		return true
	}
	// Once authorized, a timed-out send can still reach Orca. Never dispatch
	// again. The remaining operations are independent reads.
	_ = c.orca.Rename(ctx, before, candidate.Title)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for c.live() {
		current, err := c.orca.Read(ctx)
		if err == nil && current == candidate.Title {
			receipt := ackRequest{Agent: p.Agent, SessionID: p.SessionID, ID: p.ID, ObservedTitle: candidate.Title}
			if ack, err := e.ackWriter(ctx, receipt, p.SourceScope, p.WriteToken); err == nil && ack.Accepted {
				return true
			}
		} else if err == nil && current != before {
			return true
		}
		select {
		case <-ctx.Done():
			return true
		case <-ticker.C:
		}
	}
	return true
}
