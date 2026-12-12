package engine

import (
	"regexp"
	"slices"
	"strings"
)

type ReasoningMode string

const (
	reasoningNone   ReasoningMode = "none"
	reasoningEffort ReasoningMode = "effort"
	reasoningToggle ReasoningMode = "toggle"
	reasoningBudget ReasoningMode = "budget"
)

type ReasoningConfidence string

const (
	confidenceExact    ReasoningConfidence = "exact"
	confidenceLive     ReasoningConfidence = "upstream"
	confidenceInferred ReasoningConfidence = "inferred"
	confidenceBuiltin  ReasoningConfidence = "fallback_builtin"
	confidenceNone     ReasoningConfidence = "none"
)

type ReasoningCapability struct {
	Mode          ReasoningMode       `json:"mode"`
	Efforts       []string            `json:"efforts"`
	DefaultEffort string              `json:"defaultEffort"`
	Confidence    ReasoningConfidence `json:"confidence"`
	Sources       []string            `json:"sources"`
	Conflict      bool                `json:"conflict"`
}

type EffortSource string

const (
	effortDefault  EffortSource = "default"
	effortCatalog  EffortSource = "catalog"
	effortFallback EffortSource = "fallback"
	effortNative   EffortSource = "native"
)

var effortToken = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
var apiEffortToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

func validEffort(value string) bool { return value == "" || apiEffortToken.MatchString(value) }

func (c ReasoningCapability) allows(value string) bool {
	return value != "" && validEffort(value) && (c.Mode == reasoningEffort || c.Mode == reasoningToggle) && slices.Contains(c.Efforts, value)
}

type attemptEffort struct {
	ActualEffort *string       `json:"actualEffort"`
	EffortSource *EffortSource `json:"effortSource"`
}

func effortOutcome(actual string, source EffortSource) attemptEffort {
	return attemptEffort{ActualEffort: &actual, EffortSource: &source}
}

// 切换协议、地址或模型时，不沿用上一个模型的设置。
func (s *Settings) applyAPIEffort(saved Settings, value *string) {
	if value == nil && (s.APIProtocol != saved.APIProtocol || !saved.sameAPIAddress(s.APIBaseURL) || strings.TrimSpace(s.APIModel) != saved.APIModel) {
		s.APIEffort = ""
	}
	patch(&s.APIEffort, value)
}

func requestedEffort(provider string, s Settings) string {
	if provider == "api" {
		return s.APIEffort
	}
	_, effort := s.nativeChoice(provider)
	return effort
}

func initialEffort(provider string, s Settings) attemptEffort {
	if effort := requestedEffort(provider, s); provider != "api" && effort != "" {
		return effortOutcome(effort, effortNative)
	}
	return effortOutcome("", effortDefault)
}
