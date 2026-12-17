package orcasync

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// A writer is supplied only after verifying the running implementation and
// its provider-specific write contract. Local status is never such proof.
type openOrcaChatWriter func(context.Context, string, string, string, string, string) (*verifiedOrcaChatWriter, error)

type orcaChatTitle struct {
	ID, Scope, Revision, Title, Origin string
	NativeRevision, RoundContent       string
	ProviderBaseline                   string
	StartedAt, CompletedAt             int64
	Locked                             bool
}

type verifiedOrcaChatWriter struct {
	pipe       *authenticatedOrcaPipe
	mode       engine.OrcaChatWriter
	readOrca   func(context.Context) (orcaChatTitle, error)
	readNative func(context.Context) (orcaChatTitle, error)
	// Optional evidence issued by a trusted host contract for this request.
	// The ordinary rename reply does not attest an actual change.
	changed func(context.Context, string) (bool, error)
	// Enable matching replies only for a verified ordinary write contract.
	acceptMatchingReply bool
	physical            string
	registryScope       string
	chatProject         string
}

func (w *verifiedOrcaChatWriter) identity(agent, orca, native, handle, scope string) string {
	source := w.pipe.source
	fields := []string{source.SourceID, source.RuntimeID, w.pipe.incarnation, agent, orca, native, handle, scope, string(w.mode)}
	if w.physical != "" {
		fields = append(fields, w.physical)
	}
	return engine.DigestTitle(strings.Join(fields, "\x00"))
}

func (w *verifiedOrcaChatWriter) snapshot(ctx context.Context, orca, native, scope string) (orcaChatTitle, orcaChatTitle, error) {
	if w.pipe.incarnation == "" || !w.pipe.current() || scope == "" || w.readOrca == nil || w.readNative == nil {
		return orcaChatTitle{}, orcaChatTitle{}, ErrUnverifiedOrcaPeer
	}
	o, err := w.readOrca(ctx)
	if err != nil {
		return orcaChatTitle{}, orcaChatTitle{}, ErrUnavailable
	}
	n, err := w.readNative(ctx)
	if err != nil {
		return orcaChatTitle{}, orcaChatTitle{}, ErrNativePending
	}
	if !w.pipe.current() || o.ID != orca || n.ID != native || o.Scope != scope || n.Scope != scope ||
		o.Revision == "" || n.Revision == "" || w.physical != "" && !sameOrdinarySettledRound(o, n) {
		return orcaChatTitle{}, orcaChatTitle{}, ErrNativeStale
	}
	return o, n, nil
}

func sameOrdinarySettledRound(host, native orcaChatTitle) bool {
	if host.NativeRevision != "" {
		return host.NativeRevision == native.Revision
	}
	if host.StartedAt > 0 {
		return host.RoundContent != "" && host.RoundContent == native.RoundContent &&
			host.StartedAt/1000 <= native.StartedAt/1000 && native.StartedAt <= native.CompletedAt && native.CompletedAt <= host.CompletedAt
	}
	delta := host.CompletedAt - native.CompletedAt
	return host.RoundContent != "" && host.RoundContent == native.RoundContent && host.CompletedAt > 0 && native.CompletedAt > 0 &&
		delta >= -5000 && delta <= 5000
}

func (i *Integration) bindVerifiedChat(ctx context.Context, b *Binding, agent, native, scope string) {
	if b.unnamedBot {
		ctx = context.WithValue(ctx, botWriterKey{}, b.TargetIdentity)
	}
	w, err := i.chat(ctx, agent, b.ID, native, b.Handle, scope)
	if err != nil || w == nil || w.pipe == nil {
		return
	}
	defer w.pipe.close()
	observedAt := time.Now().UnixMilli()
	o, n, err := w.snapshot(ctx, b.ID, native, scope)
	nativeEligible := w.physical == "" || n.Title == "" ||
		w.mode == engine.OrcaChatOnly && n.Title == o.ProviderBaseline
	if err == nil && !o.Locked && !n.Locked && w.mode.Covers(agent) && o.Title == b.Title && o.Origin == titleAuto &&
		(b.Origin == titleAuto || w.physical != "" && b.Origin == titleUnknown) && nativeEligible {
		if i.RegisterChat != nil && w.physical != "" {
			entry := "orca"
			if b.unnamedBot {
				entry = "bot"
			}
			source := engine.SessionSource{Agent: agent, Entry: entry, Scope: w.registryScope}
			sighting := engine.SessionSighting{SessionID: b.ID, NativeID: native, NativeScope: scope, State: "ready", Revision: o.Revision, Verified: true, ObservedAt: observedAt}
			if i.RegisterChat(ctx, source, sighting, o.CompletedAt) != nil {
				return
			}
		}
		b.Origin = titleAuto
		b.RuntimeIdentity = w.pipe.source.RuntimeID
		b.TargetIdentity = w.identity(agent, b.ID, native, b.Handle, scope)
		b.ChatWriter = w.mode
		b.NativeRevision, b.HostRevision = n.Revision, o.Revision
		if w.mode == engine.OrcaChatOnly {
			b.NativeBaseline = n.Title
		}
		b.RegistryScope = w.registryScope
		b.chatProject = w.chatProject
	}
}

func (i *Integration) syncVerifiedChat(ctx context.Context, id, expected, title, agent, native, handle string, intent engine.OrcaChatSyncIntent) error {
	if i.chat == nil || !intent.Writer.Covers(agent) || !validTitle(title) {
		return engine.ErrSyncSkipped
	}
	w, err := i.chat(ctx, agent, id, native, handle, intent.Scope)
	if errors.Is(err, ErrUnverifiedOrcaPeer) {
		return engine.ErrSyncSkipped
	}
	if err != nil {
		return err
	}
	if w == nil || w.pipe == nil {
		return engine.ErrSyncSkipped
	}
	defer w.pipe.close()
	target := w.identity(agent, id, native, handle, intent.Scope)
	if target != intent.Target || w.mode != intent.Writer {
		return engine.ErrSyncSkipped
	}
	snapshot := func() (orcaChatTitle, orcaChatTitle, error) {
		o, n, err := w.snapshot(ctx, id, native, intent.Scope)
		if err != nil {
			return o, n, err
		}
		if n.Revision != intent.Revision || o.Revision != intent.HostRevision {
			return o, n, engine.ErrSyncStale
		}
		if w.mode == engine.OrcaChatOnly && n.Title != intent.NativeBefore {
			return o, n, engine.ErrChatNativeChanged
		}
		if w.mode == engine.OrcaChatOnly && n.Title != "" && o.Origin == titleAuto && o.ProviderBaseline != n.Title {
			return o, n, engine.ErrSyncStale
		}
		return o, n, nil
	}
	o, n, err := snapshot()
	if err != nil {
		return err
	}
	ready, err := engine.InspectOrcaChatEndpoint(ctx, target, o.Title, o.Origin, n.Title, o.Locked || n.Locked)
	if err != nil || !ready {
		return err
	}
	if !i.Active(ctx, agent) {
		return engine.ErrSyncSkipped
	}
	request, err := w.pipe.renameChat(ctx, id, expected, title, func(frame func() error) error {
		if w.physical != "" {
			var err error
			o, n, err = snapshot()
			if err != nil {
				return err
			}
		}
		if !i.Active(ctx, agent) {
			return engine.ErrSyncSkipped
		}
		sent, err := engine.SendOrcaChatWrite(ctx, target, o.Title, o.Origin, n.Title, o.Locked || n.Locked, frame)
		if err == nil && !sent {
			return engine.ErrSyncReadPending
		}
		return err
	})
	if err != nil {
		return err
	}
	if w.acceptMatchingReply {
		return confirmOrcaChatReply(ctx, target, w.mode, snapshot)
	}
	if w.changed == nil {
		return engine.ErrSyncReadPending
	}
	changed, err := w.changed(ctx, request)
	if !changed || err != nil {
		return errors.Join(engine.ErrSyncReadPending, err)
	}
	if err := engine.RecordOrcaChatChange(ctx, target); err != nil {
		return err
	}
	o, n, err = snapshot()
	if err != nil {
		return err
	}
	_, err = engine.InspectOrcaChatEndpoint(ctx, target, o.Title, o.Origin, n.Title, o.Locked || n.Locked)
	return err
}

func confirmOrcaChatReply(ctx context.Context, target string, mode engine.OrcaChatWriter,
	snapshot func() (orcaChatTitle, orcaChatTitle, error)) error {
	// Forwarding may finish after the Orca reply. All further operations on this
	// connection are reads and still have to match the original target.
	// 保留已配对的本次回复，只补读快照，不再发改名帧。
	delays := []time.Duration{0, 200 * time.Millisecond, 400 * time.Millisecond}
	if mode == engine.OrcaChatForward {
		delays = []time.Duration{0, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond}
	}
	for _, delay := range delays {
		if delay != 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		o, n, err := snapshot()
		if err == nil {
			err = engine.ConfirmOrcaChatReply(ctx, target, o.Title, o.Origin, n.Title, o.Locked || n.Locked)
		}
		if !errors.Is(err, engine.ErrSyncReadPending) && !errors.Is(err, ErrNativePending) && !errors.Is(err, ErrUnavailable) {
			return err
		}
	}
	return engine.ErrSyncReadPending
}

func (p *authenticatedOrcaPipe) renameChat(ctx context.Context, id, before, title string, send func(func() error) error) (string, error) {
	if !sessionID.MatchString(id) || !validTitle(title) {
		return "", ErrSkipped
	}
	var expected *string
	if before != "" {
		expected = &before
	}
	var reply struct {
		Applied bool
		Name    string
	}
	request, err := p.callWithFrame(ctx, "agentSession.rename", map[string]any{
		"sessionId": id, "name": title, "expectedName": expected, "expectedNameSource": nil,
	}, true, &reply, send)
	if err != nil {
		return "", err
	}
	if !reply.Applied || reply.Name != title {
		return "", ErrUnconfirmed
	}
	return request, nil
}
