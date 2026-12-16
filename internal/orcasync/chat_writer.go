package orcasync

import (
	"context"
	"errors"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// A writer is supplied only after verifying the running implementation and
// its provider-specific write contract. Local status is never such proof.
type openOrcaChatWriter func(context.Context, string, string, string, string, string) (*verifiedOrcaChatWriter, error)

type orcaChatTitle struct {
	ID, Scope, Revision, Title, Origin string
	Locked                             bool
}

type verifiedOrcaChatWriter struct {
	pipe       *authenticatedOrcaPipe
	mode       engine.OrcaChatWriter
	readOrca   func(context.Context) (orcaChatTitle, error)
	readNative func(context.Context) (orcaChatTitle, error)
}

func (w *verifiedOrcaChatWriter) identity(agent, orca, native, handle, scope string) string {
	source := w.pipe.source
	return engine.DigestTitle(strings.Join([]string{source.SourceID, source.RuntimeID, w.pipe.incarnation,
		agent, orca, native, handle, scope, string(w.mode)}, "\x00"))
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
		o.Revision == "" || o.Revision != n.Revision {
		return orcaChatTitle{}, orcaChatTitle{}, ErrNativeStale
	}
	return o, n, nil
}

func (i *Integration) bindVerifiedChat(ctx context.Context, b *Binding, agent, native, scope string) {
	w, err := i.chat(ctx, agent, b.ID, native, b.Handle, scope)
	if err != nil || w == nil || w.pipe == nil {
		return
	}
	defer w.pipe.close()
	o, n, err := w.snapshot(ctx, b.ID, native, scope)
	if err == nil && !o.Locked && !n.Locked && w.mode.Covers(agent) && o.Title == b.Title && o.Origin == b.Origin {
		b.RuntimeIdentity = w.pipe.source.RuntimeID
		b.TargetIdentity = w.identity(agent, b.ID, native, b.Handle, scope)
		b.ChatWriter = w.mode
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
	inspect := func(check func(context.Context, string, string, string, string, bool) (bool, error)) (bool, error) {
		o, n, err := w.snapshot(ctx, id, native, intent.Scope)
		if err != nil {
			return false, err
		}
		if o.Revision != intent.Revision {
			return false, engine.ErrSyncStale
		}
		return check(ctx, target, o.Title, o.Origin, n.Title, o.Locked || n.Locked)
	}
	ready, err := inspect(engine.BeginOrcaChatWrite)
	if err != nil || !ready {
		return err
	}
	if !i.Active(ctx, agent) {
		return engine.ErrSyncReadPending
	}
	if err := w.pipe.renameChat(ctx, id, expected, title); err != nil {
		return errors.Join(engine.ErrSyncReadPending, err)
	}
	if err := engine.RecordSyncReceipt(ctx, target); err != nil {
		return err
	}
	_, err = inspect(engine.InspectOrcaChatEndpoint)
	return err
}

func (p *authenticatedOrcaPipe) renameChat(ctx context.Context, id, before, title string) error {
	if !sessionID.MatchString(id) || !validTitle(title) {
		return ErrSkipped
	}
	var expected *string
	if before != "" {
		expected = &before
	}
	var reply struct {
		Applied bool
		Name    string
	}
	err := p.call(ctx, "agentSession.rename", map[string]any{
		"sessionId": id, "name": title, "expectedName": expected, "expectedNameSource": nil,
	}, true, &reply)
	if err != nil || !reply.Applied || reply.Name != title {
		return ErrUnconfirmed
	}
	return nil
}
