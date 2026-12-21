package engine

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChatAlreadyNumberedTitle(t *testing.T) {
	for _, title := range []string{
		"💬 海水盐度｜重复检查 2", "💬 月相更替｜解释月亮为什么有阴晴圆缺②",
		"🧩 API｜升级到 v2.1", "📝 年报｜核算 2026", "⚙️ 路由器｜配置 AX3000",
		"📝 讲义｜检查章节 2", "📝 数学｜核对选项②", "🧩 Image API｜Fix SSH2",
	} {
		t.Run(title, func(t *testing.T) {
			e, _ := chatTestEngine(t)
			fixedChatTitle(t, e, title)
			for i, marker := range []string{" ", "Ⓑ", "Ⓒ"} {
				p, b := chatFixture(t, e, "codex", string(rune('a'+i)), "A")
				submitProven(t, e, p, b)
				want := strings.Replace(title, " ", marker, 1)
				got := waitChatDecision(t, e, p)
				if got.Title != want || got.Status != "orca_candidate" || utf8.RuneCountInString(got.Title) > 20 {
					t.Fatalf("got %q (%s), want %q", got.Title, got.Status, want)
				}
				if ok, err := e.processSync(); !ok || err != nil {
					t.Fatal(ok, err)
				}
				if item := revisionRecord(t, e, p.Revision); item.Title != want || item.SyncStatus != "synced" || len(item.Attempts) != 1 {
					t.Fatal("unexpected commit", item.Title, item.SyncStatus)
				}
			}
		})
	}
	if got := numberedChatTitle("🧩 API｜Fix nav", 2, 20); got != "🧩 API｜Fix nav 2" {
		t.Fatalf("unnumbered title %q", got)
	}
	if got := numberedChatTitle("📝 数学｜核对第②题", 2, 20); got != "📝 数学｜核对第②题 2" {
		t.Fatal("interior number changed", got)
	}
}
