package engine

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestReasoningProtocolPayload(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, model, base, effort string
		mode                                ReasoningMode
		want                                string
	}{
		{"chat relay", protocolChat, "gpt-5", "https://relay.test", "high", reasoningEffort, `{"model":"gpt-5","messages":[{"role":"system","content":"p"},{"role":"user","content":"i"}],"max_tokens":8192,"reasoning_effort":"high"}`},
		{"chat official", protocolChat, "gpt-5", "https://api.openai.com/v1", "high", reasoningEffort, `{"model":"gpt-5","messages":[{"role":"system","content":"p"},{"role":"user","content":"i"}],"max_completion_tokens":8192,"reasoning_effort":"high"}`},
		{"chat off", protocolChat, "gpt-5.2", "https://relay.test", "off", reasoningToggle, `{"model":"gpt-5.2","messages":[{"role":"system","content":"p"},{"role":"user","content":"i"}],"max_tokens":8192,"reasoning_effort":"none"}`},
		{"responses", protocolResponses, "gpt-5", "", "xhigh", reasoningEffort, `{"model":"gpt-5","instructions":"p","input":"i","max_output_tokens":2048,"store":false,"reasoning":{"effort":"xhigh"}}`},
		{"anthropic", protocolAnthropic, "claude-opus-4-6", "", "high", reasoningEffort, `{"model":"claude-opus-4-6","system":"p","messages":[{"role":"user","content":"i"}],"max_tokens":512,"output_config":{"effort":"high"}}`},
		{"anthropic adaptive", protocolAnthropic, "claude-opus-4-6", "", "on", reasoningToggle, `{"model":"claude-opus-4-6","system":"p","messages":[{"role":"user","content":"i"}],"max_tokens":512,"thinking":{"type":"adaptive"}}`},
		{"anthropic off", protocolAnthropic, "claude-opus-4-6", "", "off", reasoningToggle, `{"model":"claude-opus-4-6","system":"p","messages":[{"role":"user","content":"i"}],"max_tokens":512,"thinking":{"type":"disabled"}}`},
		{"gemini", protocolGemini, "gemini-3-pro-preview", "", "low", reasoningEffort, `{"systemInstruction":{"parts":[{"text":"p"}]},"contents":[{"role":"user","parts":[{"text":"i"}]}],"generationConfig":{"responseMimeType":"application/json","maxOutputTokens":2048,"thinkingConfig":{"thinkingLevel":"LOW"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, sent := reasoningPayload(tc.protocol, tc.model, tc.base, "p", "i", tc.effort, ReasoningCapability{Mode: tc.mode, Efforts: []string{tc.effort}})
			raw, err := json.Marshal(payload)
			var got, want any
			if err != nil || json.Unmarshal(raw, &got) != nil || json.Unmarshal([]byte(tc.want), &want) != nil || !sent || !reflect.DeepEqual(got, want) {
				t.Fatalf("sent=%v payload=%s err=%v", sent, raw, err)
			}
		})
	}
}

func TestReasoningDefaultPayloadUnchanged(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses, protocolAnthropic, protocolGemini} {
		for _, tc := range []struct {
			model, effort string
			mode          ReasoningMode
			efforts       []string
		}{
			{"gpt-5", "", reasoningEffort, []string{"high"}},
			{"unknown", "high", reasoningNone, nil},
			{"gemini-2.5-pro", "high", reasoningBudget, []string{"high"}},
			{"gpt-5", "xhigh", reasoningEffort, []string{"high"}},
			{"claude-sonnet-4-5", "on", reasoningToggle, []string{"on"}},
			{"unknown", "bad input", reasoningEffort, []string{"bad input"}},
		} {
			payload, sent := reasoningPayload(protocol, tc.model, "", "p", "i", tc.effort, ReasoningCapability{Mode: tc.mode, Efforts: tc.efforts})
			got, _ := json.Marshal(payload)
			want, _ := json.Marshal(generationPayload(protocol, tc.model, "p", "i"))
			if sent || string(got) != string(want) {
				t.Fatalf("%s %+v: %s != %s", protocol, tc, got, want)
			}
		}
	}
}
