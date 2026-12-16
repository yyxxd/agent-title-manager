package pluginmgr

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNativeRegistryFourFormatsAndLateBody(t *testing.T) {
	const id = "b68b5391-bfed-45ae-948e-259bb4abf012"
	for _, tc := range []struct{ agent, directory, file, start, end string }{
		{"codex", ".", "sessions/2026/12/15/rollout-" + id + ".jsonl",
			`{"type":"session_meta","payload":{"id":"` + id + `"}}`, `{"type":"event_msg","payload":{"type":"task_complete"}}`},
		{"claude", "projects", "project/" + id + ".jsonl",
			`{"type":"user","sessionId":"` + id + `"}`, `{"type":"assistant","sessionId":"` + id + `","message":{"stop_reason":"end_turn"}}`},
		{"pi", "sessions", "project/created_" + id + ".jsonl",
			`{"type":"session","id":"` + id + `"}`, `{"type":"message","message":{"role":"assistant","stopReason":"stop"}}`},
		{"antigravity", "brain", id + "/.system_generated/logs/transcript.jsonl",
			`{"type":"USER_INPUT","source":"USER_EXPLICIT"}`, `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE"}`},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			home := t.TempDir()
			root := NativeRegistryRoot{tc.agent, home, filepath.Join(home, tc.directory)}
			file := filepath.Join(root.Path, filepath.FromSlash(tc.file))
			started := time.Now().Add(-time.Minute).UnixMilli()
			writeFixture(t, file, tc.start+"\n")
			first, next, err := root.ReadPage(t.Context(), "", started)
			if err != nil || next != "" || len(first) != 1 || first[0].State != "awaiting_content" {
				t.Fatalf("initial discovery: %+v %q %v", first, next, err)
			}
			writeFixture(t, file, tc.start+"\n"+tc.end+"\n")
			late, _, err := root.ReadPage(t.Context(), "", started)
			if err != nil || len(late) != 1 || late[0].State != "ready" || late[0].Historical || !late[0].Verified {
				t.Fatalf("late settled row: %+v %v", late, err)
			}
			history, _, err := root.ReadPage(t.Context(), "", time.Now().Add(time.Minute).UnixMilli())
			if err != nil || !history[0].Historical {
				t.Fatalf("historical metadata was promoted: %+v %v", history, err)
			}
			writeFixture(t, file, tc.start+"\n{{broken}}\n"+tc.end+"\n")
			bad, _, err := root.ReadPage(t.Context(), "", started)
			if err != nil || bad[0].State != "format_error" {
				t.Fatalf("invalid data was silently skipped: %+v %v", bad, err)
			}
		})
	}
}
