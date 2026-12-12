package orcasync

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestTerminalTitleRequiresOneReadableExactTab(t *testing.T) {
	pane := `"panes":{"type":"terminal","handle":"term-fixture","leafId":"leaf"}`
	tab := `{"tabId":"tab","title":"",` + pane + `}`
	for _, tc := range []struct {
		tabs string
		want bool
	}{
		{tab, true},
		{`{"tabId":"tab",` + pane + `}`, false},
		{`{"tabId":"tab","title":null,` + pane + `}`, false},
		{fmt.Sprintf("%s,%s", tab, tab), false},
	} {
		title, _, ok := findVisualTab(json.RawMessage(`{"tabs":[`+tc.tabs+`]}`), "tab", "leaf", "term-fixture")
		if ok != tc.want || ok && title != "" {
			t.Errorf("layout %s returned %q, readable=%t", tc.tabs, title, ok)
		}
	}
}

func TestAntigravityTerminalOriginDefaults(t *testing.T) {
	for _, c := range []struct{ tab, pane, want string }{
		{"", "pwsh.exe", titleAuto},
		{`C:\Users\yy\AppData\Local\Microsoft\PowerShell\7\pwsh.exe`, `C:\Users\yy\AppData\Local\Microsoft\PowerShell\7\pwsh.exe`, titleAuto},
		{"Terminal", "pwsh.exe", titleAuto},
		{"agy", "agy.exe", titleAuto},
		{"我的工作会话", "pwsh.exe", titleUnknown},
	} {
		t.Run(c.tab, func(t *testing.T) {
			title := c.tab
			if c.tab == "" {
				title = ""
			}
			got := terminalOrigin(place{Title: &title, PaneTitle: c.pane}, "antigravity")
			if got != c.want {
				t.Fatalf("origin=%q want %q", got, c.want)
			}
		})
	}
}

func TestAntigravityDefaultChatTitleOrigin(t *testing.T) {
	if got := defaultTitles["antigravity"]; got != "Antigravity Chat" {
		t.Fatal(got)
	}
}
