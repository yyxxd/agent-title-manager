package engine

import (
	"context"
	"encoding/json"
	"testing"
)

func TestEventSubmitTurnIDCompatibility(t *testing.T) {
	e, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	for _, tc := range []struct {
		name, value string
		valid       bool
	}{
		{"uuid", `"019D2E30-DCA9-7425-A382-84A0CA3B1694"`, true},
		{"integer", "27", true},
		{"zero", "0", true},
		{"signed legacy integer", "-1", true},
		{"omitted", "", true},
		{"null", "null", true},
		{"fraction", "1.5", false},
		{"exponent", "1e2", false},
		{"overflow", "9223372036854775808", false},
		{"boolean", "true", false},
		{"object", "{}", false},
		{"array", "[]", false},
		{"empty string", `""`, false},
		{"numeric string", `"27"`, false},
		{"malformed uuid", `"019d2e30-dca9-7425-a382-84a0ca3b169z"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const revision = "codex-turn-revision"
			fields := map[string]any{"agent": "codex", "sessionId": tc.name, "revision": revision,
				"currentTitle": "", "turns": []turn{}}
			if tc.value != "" {
				fields["turnId"] = json.RawMessage(tc.value)
			}
			request, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			result, err := e.Handle(ctx, "event.submit", request)
			if tc.valid {
				if err != nil || !result.(accepted).Accepted {
					t.Fatalf("submit = %v, %v", result, err)
				}
				// turnId is metadata. Duplicate submissions still use revision.
				fields["turnId"] = 42
				repeat, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := e.Handle(ctx, "event.submit", repeat); err != nil {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("invalid turnId accepted")
			}

			var stored []byte
			var rows int
			key := InboxKey("codex", tc.name, revision, false)
			if err := e.db.QueryRow(`SELECT count(*), payload_json FROM event_inbox WHERE idempotency_key=?`, key).
				Scan(&rows, &stored); err != nil {
				t.Fatal(err)
			}
			var events int
			if err := e.db.QueryRow(`SELECT count(*) FROM events WHERE agent='codex' AND session_id=? AND revision=?`, tc.name, revision).
				Scan(&events); err != nil {
				t.Fatal(err)
			}
			if !tc.valid {
				if rows != 0 || events != 0 {
					t.Fatalf("invalid request persisted: inbox=%d events=%d", rows, events)
				}
				return
			}
			var payload map[string]json.RawMessage
			if err := json.Unmarshal(stored, &payload); err != nil {
				t.Fatal(err)
			}
			want := tc.value
			if want == "" {
				want = "null"
			}
			if rows != 1 || events != 1 || string(payload["turnId"]) != want {
				t.Fatalf("inbox=%d events=%d stored turnId=%s, want %s", rows, events, payload["turnId"], want)
			}
		})
	}
}
