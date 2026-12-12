package engine

import (
	"regexp"
	"strings"
)

// 目录中的 toggle 只描述能力，不能推导任何中转站的请求字段。
// Claude 的手动 thinking 依赖 budget_tokens < max_tokens；第 1 期不构造这类请求。
func supportedReasoning(protocol, model string, entry reasoningModel) reasoningModel {
	if entry.Mode != reasoningToggle {
		return entry
	}
	entry.Efforts, entry.Default = nil, ""
	disabled, enabled := reasoningToggleValues(protocol, model)
	if disabled {
		entry.Efforts = append(entry.Efforts, "off")
	}
	if enabled {
		entry.Efforts = append(entry.Efforts, "on")
	}
	if len(entry.Efforts) == 0 {
		entry.Mode = reasoningNone
	}
	return entry
}

var claudeAdaptive = regexp.MustCompile(`^claude-(?:opus-4-[678]|sonnet-4-6)(?:$|-[0-9]{8}$)`)

func reasoningToggleValues(protocol, model string) (off, on bool) {
	model = strings.ToLower(model)
	switch protocol {
	case protocolChat, protocolResponses:
		// OpenAI 的 none 仅用于明确支持它的模型，没有通用的 on 档。
		switch strings.TrimPrefix(model, "openai/") {
		case "gpt-5.1", "gpt-5.2", "gpt-5.4", "gpt-5.4-mini", "gpt-5.4-nano":
			return true, false
		}
	case protocolAnthropic:
		if claudeAdaptive.MatchString(strings.TrimPrefix(model, "anthropic/")) {
			return true, true
		}
	}
	return false, false
}

func reasoningPayload(protocol, model, base, policy, input, effort string, capability ReasoningCapability) (any, bool) {
	payload := generationPayload(protocol, model, policy, input)
	if !capability.allows(effort) {
		return payload, false
	}
	if capability.Mode == reasoningToggle {
		off, on := reasoningToggleValues(protocol, model)
		if !((effort == "off" && off) || (effort == "on" && on)) {
			return payload, false
		}
	}
	switch protocol {
	case protocolChat:
		return mapChatReasoning(payload.(chatRequest), base, effort, capability.Mode), true
	case protocolResponses:
		mapResponsesReasoning(payload.(map[string]any), effort, capability.Mode)
	case protocolAnthropic:
		mapAnthropicReasoning(payload.(map[string]any), effort, capability.Mode)
	case protocolGemini:
		mapGeminiReasoning(payload.(map[string]any), effort)
	default:
		return payload, false
	}
	return payload, true
}

func mapChatReasoning(payload chatRequest, base, effort string, mode ReasoningMode) any {
	// 官方 Chat Completions 推理请求用 max_completion_tokens；兼容站保留原有预算字段。
	if catalogBase(base) == officialBases["openai"] {
		return map[string]any{"model": payload.Model, "messages": payload.Messages,
			"max_completion_tokens": payload.MaxTokens, "reasoning_effort": openAIEffort(effort, mode)}
	}
	return map[string]any{"model": payload.Model, "messages": payload.Messages,
		"max_tokens": payload.MaxTokens, "reasoning_effort": openAIEffort(effort, mode)}
}

func openAIEffort(effort string, mode ReasoningMode) string {
	if mode == reasoningToggle && effort == "off" {
		return "none"
	}
	return effort
}

func mapResponsesReasoning(payload map[string]any, effort string, mode ReasoningMode) {
	payload["reasoning"] = map[string]any{"effort": openAIEffort(effort, mode)}
}

func mapAnthropicReasoning(payload map[string]any, effort string, mode ReasoningMode) {
	if mode == reasoningToggle || effort == "none" {
		kind := "disabled"
		if effort == "on" {
			kind = "adaptive"
		}
		payload["thinking"] = map[string]any{"type": kind}
		return
	}
	payload["output_config"] = map[string]any{"effort": effort}
}

func mapGeminiReasoning(payload map[string]any, effort string) {
	payload["generationConfig"].(map[string]any)["thinkingConfig"] = map[string]any{"thinkingLevel": strings.ToUpper(effort)}
}
