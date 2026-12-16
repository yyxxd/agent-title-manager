package engine

import "context"

// OrcaIngressEvidence comes from the in-process desktop resolver. It is
// deliberately outside the submission and durable inbox JSON contracts.
type OrcaIngressEvidence struct {
	Agent, SessionID, Revision, Scope                       string
	OrcaID, NativeHandle, Surface, TargetIdentity, Instance string
	Bot                                                     bool
}

type orcaIngressKey struct{}

func WithOrcaIngressBinding(ctx context.Context, evidence OrcaIngressEvidence) context.Context {
	return context.WithValue(ctx, orcaIngressKey{}, evidence)
}

func OrcaIngressBinding(ctx context.Context) (OrcaIngressEvidence, bool) {
	binding, ok := ctx.Value(orcaIngressKey{}).(OrcaIngressEvidence)
	return binding, ok
}

func RequiresOrcaWriterProof(agent string) bool {
	switch agent {
	case "codex", "claude", "antigravity":
		return true
	}
	return false
}

const orcaWriterUnverified = "conditional_write_unavailable"

func unverifiedOrcaWriter(ctx context.Context, p submission, scope string) bool {
	binding, checked := OrcaIngressBinding(ctx)
	if !checked || !RequiresOrcaWriterProof(p.Agent) {
		return false
	}
	if binding.Agent != p.Agent || binding.SessionID != p.SessionID ||
		!p.NativeOnly && binding.Revision != p.Revision || binding.Scope != scope ||
		binding.OrcaID == "" || binding.OrcaID != p.OrcaID || binding.NativeHandle != p.OrcaNativeHandle ||
		binding.TargetIdentity == "" {
		return true
	}
	// The desktop resolver proves the existing Bot/Terminal location. A Chat
	// needs a separately verified writer and can never fall back to native.
	return !binding.Bot && binding.Surface != "terminal"
}
