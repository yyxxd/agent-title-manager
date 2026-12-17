package engine

import "context"

// OrcaIngressEvidence comes from the in-process desktop resolver. It is
// deliberately outside the submission and durable inbox JSON contracts.
type OrcaIngressEvidence struct {
	Agent, SessionID, Revision, Scope                       string
	HostRevision, RegistryScope                             string
	ChatProject                                             string
	NativeBaseline                                          string
	OrcaID, NativeHandle, Surface, TargetIdentity, Instance string
	Bot, UnnamedBot                                         bool
	Writer                                                  OrcaChatWriter
}

type OrcaChatWriter string

const (
	OrcaChatForward OrcaChatWriter = "orca_chat_forward"
	OrcaChatOnly    OrcaChatWriter = "orca_chat_only"
)

func (writer OrcaChatWriter) Covers(agent string) bool {
	return writer == OrcaChatForward && (agent == "codex" || agent == "claude") ||
		writer == OrcaChatOnly && agent == "antigravity"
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
	if binding.UnnamedBot {
		return !verifiedOrcaChat(binding, p)
	}
	return !binding.Bot && binding.Surface != "terminal" && !verifiedOrcaChat(binding, p)
}

func verifiedOrcaChat(b OrcaIngressEvidence, p submission) bool {
	if b.Bot != b.UnnamedBot || b.Bot != (p.SessionKind == "bot") || b.Bot && (p.OrcaTitle == nil || *p.OrcaTitle != "" || p.OrcaOrigin != "auto") {
		return false
	}
	return b.Writer.Covers(p.Agent) && b.Surface == "chat" && b.Instance != "" &&
		b.Scope != "" && b.HostRevision != "" && b.RegistryScope != "" && !p.NativeOnly && p.OrcaTitle != nil &&
		(b.Writer != OrcaChatOnly || b.NativeBaseline == p.CurrentTitle) &&
		(p.OrcaOrigin == "auto" || *p.OrcaTitle == "" && p.OrcaOrigin != "manual" ||
			p.OrcaOrigin == "manual" && !b.Bot && b.NativeHandle == p.SessionID && p.TitleOrigin != "manual" &&
				p.Observation != nil && p.ProtectionEpoch != nil && b.NativeBaseline == p.CurrentTitle)
}
