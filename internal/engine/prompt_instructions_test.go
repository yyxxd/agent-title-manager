package engine

import (
	"encoding/json"
	"testing"
)

func TestAutomaticTitleExplanationInput(t *testing.T) {
	const placeholder = "Solar Eclipse Explanation Without Tools"
	const request = "请用一句话解释为什么会发生日食，不用工具。"
	for _, tc := range []struct{ name, ask, title, want string }{
		{"observed", request, placeholder, "请解释为什么会发生日食。"},
		{"other-subject", "只用一句话说明什么是潮汐，不要使用任何工具。", "潮汐的无工具说明", "说明什么是潮汐。"},
		{"leading", "不要联网，简述冰川的成因。", "Glaciers Offline", "简述冰川的成因。"},
		{"tool-subject", "请用一句话解释什么是开发工具，不用工具。", "Developer Tools", "请解释什么是开发工具。"},
		{"method", "怎样不用工具拆下表带？", "Removing a Strap Without Tools", ""},
		{"ambiguous", "请用一句话说明如何拆卸表带，不用工具。", "徒手拆表带", ""},
		{"tool-use", "请说明如何使用扭矩扳手。", "扭矩扳手", ""},
		{"condition", "不联网能否查看车票？", "离线查看车票", ""},
		{"deliverable", "为新展览写一句话简介。", "新展览", ""},
		{"quotation", "翻译这句话：请用一句话解释什么是云，不用工具。", "翻译", ""},
		{"materials", "请用一句话解释为什么会下雨。\n文案必须包含“不用工具”。", "文案", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := submission{Agent: "antigravity", CurrentTitle: tc.title, TitleOrigin: "unknown",
				OrcaOrigin: "auto", OrcaTitle: &tc.title, OriginalGoal: tc.ask, TurnCount: 1,
				Turns: []turn{{"user", tc.ask}, {"assistant", "保留回复原文。"}}}
			payload, err := makePrompt(p)
			if err != nil || p.Turns[0].Text != tc.ask || p.CurrentTitle != tc.title {
				t.Fatal("original input changed", err)
			}
			want, title := tc.want, ""
			if want == "" {
				want, title = tc.ask, tc.title
			}
			for _, limit := range []int{shortTitleLength, detailedTitleLength} {
				_, input, err := providerPrompt(payload, limit, nil)
				var data struct {
					Turns []turn `json:"recent_turns"`
					Goal  string `json:"original_goal"`
					Title string `json:"current_title"`
				}
				if err != nil || json.Unmarshal(input, &data) != nil || data.Goal != want || data.Title != title ||
					len(data.Turns) != 2 || data.Turns[0] != (turn{"user", want}) || data.Turns[1] != p.Turns[1] {
					t.Errorf("unexpected model evidence for %d: %s", limit, input)
				}
			}
		})
	}
}
