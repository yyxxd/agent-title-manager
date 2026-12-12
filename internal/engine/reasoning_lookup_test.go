package engine

import (
	"slices"
	"testing"
)

// The cases follow Magpie's TestMakerLevelsBeforeResellers,
// TestNewModelTakesItsFamilysLevels and TestRenameNeverTakesAModelForAnother.
func TestReasoningBorrowingGolden(t *testing.T) {
	index, err := trimModelsDev([]byte(`{
	 "xiaomi":{"models":{"mimo-v2.6-flash":{"reasoning":true,"reasoning_options":[{"type":"toggle"}]}}},
	 "deepseek":{"api":"https://api.deepseek.test/v1","npm":"@ai-sdk/openai-compatible","models":{
	  "deepseek-v4.1-flash":{"reasoning":true,"family":"ds-flash","release_date":"2026-09-01","reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","high"]}]},
	  "deepseek-v4.2-flash":{"reasoning":true,"family":"ds-flash","release_date":"2026-10-01"},
	  "deepseek-v4.3-flash":{"reasoning":true,"family":"ds-flash","release_date":"2026-11-01","reasoning_options":[{"type":"effort","values":["high","max"]}]}}},
	 "relay-a":{"models":{
	  "tencent/hy4-flash":{"reasoning_options":[{"type":"effort","values":["none","high"]}]},
	  "region/hy4-flash":{"reasoning_options":[{"type":"effort","values":["none","high"]}]},
	  "mimo-v2.6-flash":{"reasoning_options":[{"type":"effort","values":["high","max"]}]},
	  "nym-ds41":{"canonical_model_id":"alias/canonical-4","reasoning_options":[{"type":"effort","values":["max"]}]},
	  "relay-canonical-4":{"reasoning_options":[{"type":"effort","values":["low"]}]}}},
	 "relay-b":{"models":{"hy4-flash":{"reasoning_options":[{"type":"effort","values":["none","high"]}]}}},
	 "relay-c":{"models":{"hy4-flash":{"reasoning_options":[{"type":"effort","values":["none","low","high","max"]}]}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	lookup := newReasoningLookup(index)
	for _, test := range []struct {
		model, base string
		wants       []string
		source      ReasoningConfidence
	}{
		{"group/hy4-flash", "", []string{"none", "high"}, confidenceInferred},
		{"mimo-v2.6-flash", "", nil, confidenceInferred},
		{"deepseek-v4.1-flash", "https://api.deepseek.test/v1", []string{"none", "low", "high"}, confidenceExact},
		{"relay/deepseek-v4.1-flash", "", []string{"low", "high"}, confidenceInferred},
		{"claude-deepseek-v4.1-flash", "", []string{"low", "high"}, confidenceInferred},
		{"OddRelay-deepseek-v4.1-flash", "", []string{"low", "high"}, confidenceInferred},
		{"accounts/vendor/models/DeepSeek_V4p1_Flash-260910", "", []string{"low", "high"}, confidenceInferred},
		{"[WB] deepseek-v4.1-flash", "", []string{"low", "high"}, confidenceInferred},
		{"deepseek-v4.1-flash[1m]", "", []string{"low", "high"}, confidenceInferred},
		{"deepseek-v4.1-flash[fast]", "", nil, confidenceNone},
		{"deepseek-v4.1-flash-0905", "", nil, confidenceNone},
		{"deepseek-v4.1-flash-mini", "", nil, confidenceNone},
		{"deepseek-v4.1-flash-high", "", []string{"low", "high"}, confidenceInferred},
		{"deepseek-v4.1-flash-2026-09-01", "", []string{"low", "high"}, confidenceInferred},
		{"deepseek-v4.2-flash", "", []string{"low", "high"}, confidenceInferred},
		{"deepseek-v4.4-flash", "", []string{"high", "max"}, confidenceInferred},
		{"canonical-4", "", []string{"max"}, confidenceInferred},
		{"relay-canonical-4", "", []string{"low"}, confidenceInferred},
		{"claude-auto", "", nil, confidenceNone},
		{"group/private-model", "", nil, confidenceNone},
	} {
		t.Run(test.model+" "+test.base, func(t *testing.T) {
			got := lookup.resolve(protocolChat, test.base, test.model)
			if !slices.Equal(got.Efforts, test.wants) || got.Confidence != test.source {
				t.Fatalf("got %+v, want %v (%s)", got, test.wants, test.source)
			}
		})
	}
}

func TestLiveReasoningParsingGolden(t *testing.T) {
	for _, test := range []struct {
		json string
		want []string
	}{
		{`[{"effort":"high"},{"effort":"none"},{"effort":"high"}]`, []string{"high", "none"}},
		{`["high","none","high"]`, []string{"high", "none"}},
		{`["HIGH","high"]`, []string{"HIGH", "high"}},
		{`[null,{"effort":7},{"effort":"high"},true,"-bad"]`, []string{"high"}},
		{`{"effort":"high"}`, nil},
		{`[]`, nil},
		{`null`, nil},
		{"", nil},
	} {
		if got := parseLiveReasoning([]byte(test.json)); !slices.Equal(got.Levels, test.want) {
			t.Errorf("%s: got %v, want %v", test.json, got.Levels, test.want)
		}
	}
}
