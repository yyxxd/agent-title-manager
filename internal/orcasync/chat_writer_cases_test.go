package orcasync

import "testing"

const autoNativeTitle = "First-round provider title"
const fixtureChatTitle = "🧩 构建｜修复路径"

func TestOrdinaryChatQueueUsesOnePinnedSend(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "antigravity"} {
		cases := []string{"ordinary-bot-null", "ordinary-bot-rebound", "same", "ordinary-match", "ordinary-user-picked-same-name", "ordinary-already-equal", "wrong-runtime", "restarted"}
		if agent == "antigravity" {
			cases = append(cases, "ordinary-auto-drift", "ordinary-native-title-proven", "ordinary-native-title-unproven",
				"ordinary-native-title-moved", "ordinary-native-title-late")
		}
		if agent == "codex" {
			cases = append(cases, "ordinary-delayed-native", "ordinary-stale-native", "ordinary-lost-reply", "ordinary-wrong-name",
				"stale-native-readback", "lost-receipt", "unattributed-same-name", "unattributed-change",
				"lock-before-frame", "rebind-before-frame", "lock-before-reply")
		}
		for _, peer := range cases {
			t.Run(agent+"/"+peer, func(t *testing.T) { replayPinnedChat(t, agent, peer) })
		}
	}
}
