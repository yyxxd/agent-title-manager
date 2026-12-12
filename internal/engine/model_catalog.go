package engine

import (
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

type reasoningModel struct {
	Mode    ReasoningMode `json:"mode"`
	Efforts []string      `json:"efforts,omitempty"`
	Default string        `json:"default,omitempty"`
	Alias   string        `json:"alias,omitempty"`
	Thinks  bool          `json:"thinks,omitempty"`
	Family  string        `json:"family,omitempty"`
	Release string        `json:"release,omitempty"`
	Toggle  bool          `json:"toggle,omitempty"`
}

type reasoningProvider struct {
	Base      string                    `json:"base,omitempty"`
	Protocols []string                  `json:"protocols"`
	Models    map[string]reasoningModel `json:"models"`
}

type reasoningIndex map[string]reasoningProvider

type modelsDevModel struct {
	ID        string `json:"id"`
	Canonical string `json:"canonical_model_id"`
	Family    string `json:"family"`
	Release   string `json:"release_date"`
	Reasoning bool   `json:"reasoning"`
	Options   []struct {
		Type    string   `json:"type"`
		Values  []string `json:"values"`
		Default string   `json:"default"`
	} `json:"reasoning_options"`
}

func trimModelsDev(raw []byte) (reasoningIndex, error) {
	var source map[string]struct {
		API    string                    `json:"api"`
		NPM    string                    `json:"npm"`
		Models map[string]modelsDevModel `json:"models"`
	}
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, err
	}
	index := reasoningIndex{}
	for id, provider := range source {
		protocols := providerProtocols(provider.NPM)
		if !effortToken.MatchString(id) || len(provider.Models) == 0 {
			continue
		}
		base := catalogBase(provider.API)
		if base == "" {
			base = officialBases[id]
		}
		models := make(map[string]reasoningModel, len(provider.Models))
		for key, model := range provider.Models {
			if model.ID == "" {
				model.ID = key
			}
			if model.ID == "" || !validString(model.ID, 256) {
				continue
			}
			if validString(model.Canonical, 256) && strings.Contains(model.Canonical, "/") {
				model.Canonical = strings.ToLower(model.Canonical)
			} else {
				model.Canonical = ""
			}
			modelID := strings.ToLower(model.ID)
			entry := model.reasoningModel()
			if previous, ok := models[modelID]; ok {
				// 大小写碰撞时使用共同能力，避免依赖 map 迭代顺序。
				entry = intersectModels(previous, entry)
			}
			models[modelID] = entry
		}
		if len(models) > 0 {
			index[id] = reasoningProvider{base, protocols, models}
		}
	}
	return index, nil
}

func (model modelsDevModel) reasoningModel() reasoningModel {
	entry := reasoningModel{Mode: reasoningNone, Alias: model.Canonical, Thinks: model.Reasoning, Family: model.Family, Release: model.Release}
	for _, option := range model.Options {
		switch option.Type {
		case "effort":
			entry.Efforts, entry.Default = nil, ""
			for _, effort := range option.Values {
				if effortToken.MatchString(effort) && !slices.Contains(entry.Efforts, effort) {
					entry.Efforts = append(entry.Efforts, effort)
				}
			}
			if slices.Contains(entry.Efforts, option.Default) {
				entry.Default = option.Default
			}
		case "toggle":
			entry.Toggle = true
		case "budget", "budget_tokens":
			entry.Mode = reasoningBudget
		}
	}
	if len(entry.Efforts) > 0 {
		entry.Mode = reasoningEffort
	} else if entry.Toggle && entry.Mode != reasoningBudget {
		entry.Mode = reasoningToggle
	}
	return entry
}

func providerProtocols(npm string) []string {
	switch npm {
	case "@ai-sdk/openai", "@ai-sdk/azure":
		return []string{protocolChat, protocolResponses}
	case "@ai-sdk/openai-compatible", "@openrouter/ai-sdk-provider", "@ai-sdk/groq", "@ai-sdk/deepinfra", "@ai-sdk/xai", "@ai-sdk/mistral", "@ai-sdk/cerebras", "@ai-sdk/togetherai":
		return []string{protocolChat}
	case "@ai-sdk/anthropic":
		return []string{protocolAnthropic}
	case "@ai-sdk/google":
		return []string{protocolGemini}
	default:
		return nil
	}
}

var officialBases = map[string]string{
	"openai": "api.openai.com", "anthropic": "api.anthropic.com", "google": "generativelanguage.googleapis.com",
	"groq": "api.groq.com/openai", "xai": "api.x.ai", "mistral": "api.mistral.ai", "deepinfra": "api.deepinfra.com/openai", "cerebras": "api.cerebras.ai",
}

var catalogVersionSuffix = regexp.MustCompile(`/v[0-9]+(?:[a-z]+[0-9]*)?$`)

func catalogBase(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if port := u.Port(); port != "" && !(port == "443" && u.Scheme == "https") && !(port == "80" && u.Scheme == "http") {
		host = net.JoinHostPort(host, port)
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if at := geminiGenerationMarker(path); at >= 0 && strings.HasSuffix(path, geminiGenerationSuffix) {
		path = path[:at]
	}
	for _, suffix := range []string{chatGenerationSuffix, responsesGenerationSuffix, anthropicGenerationSuffix, "/openai", "/models"} {
		if suffix == "/openai" && host != officialBases["google"] {
			continue
		}
		path = strings.TrimSuffix(path, suffix)
	}
	return host + catalogVersionSuffix.ReplaceAllString(path, "")
}

func intersectModels(a, b reasoningModel) reasoningModel {
	result := reasoningModel{Mode: a.Mode, Toggle: a.Toggle && b.Toggle}
	if a.Mode != b.Mode {
		result.Mode = reasoningNone
		return result
	}
	for _, effort := range a.Efforts {
		if slices.Contains(b.Efforts, effort) {
			result.Efforts = append(result.Efforts, effort)
		}
	}
	if a.Default == b.Default && slices.Contains(result.Efforts, a.Default) {
		result.Default = a.Default
	}
	return result
}

var builtinReasoning = reasoningIndex{
	"openai": {officialBases["openai"], providerProtocols("@ai-sdk/openai"), map[string]reasoningModel{
		"gpt-5":   {Mode: reasoningEffort, Efforts: []string{"minimal", "low", "medium", "high"}},
		"o3":      {Mode: reasoningEffort, Efforts: []string{"low", "medium", "high"}},
		"o4-mini": {Mode: reasoningEffort, Efforts: []string{"low", "medium", "high"}},
	}},
	"anthropic": {officialBases["anthropic"], providerProtocols("@ai-sdk/anthropic"), map[string]reasoningModel{
		"claude-sonnet-4-5": {Mode: reasoningBudget},
		"claude-opus-4-1":   {Mode: reasoningBudget},
		"claude-opus-4-5":   {Mode: reasoningEffort, Efforts: []string{"low", "medium", "high"}, Toggle: true},
		"claude-opus-4-6":   {Mode: reasoningEffort, Efforts: []string{"low", "medium", "high", "max"}, Toggle: true},
	}},
	"google": {officialBases["google"], providerProtocols("@ai-sdk/google"), map[string]reasoningModel{
		"gemini-2.5-pro": {Mode: reasoningBudget}, "gemini-2.5-flash": {Mode: reasoningBudget}, "gemini-2.5-flash-lite": {Mode: reasoningBudget},
		"gemini-3-pro-preview":   {Mode: reasoningEffort, Efforts: []string{"low", "high"}},
		"gemini-3-flash-preview": {Mode: reasoningEffort, Efforts: []string{"minimal", "low", "medium", "high"}},
		"gemini-3.1-pro-preview": {Mode: reasoningEffort, Efforts: []string{"low", "medium", "high"}},
	}},
}
