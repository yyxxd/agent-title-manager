package orcasync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestCanaryEndpointChatFencesManualTitleAndRuntime(t *testing.T) {
	profile := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(profile, "agent-session-domain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE agent_session_records (session_id TEXT PRIMARY KEY, record_json TEXT);
		INSERT INTO agent_session_records VALUES ('trial', '{"schemaVersion":2,"provider":"pi","sessionId":"trial"}')`); err != nil {
		t.Fatal(err)
	}
	runtime, workspace, title := "runtime-fixture", "temporary-workspace", "Pi Chat"
	writes := 0
	c := CanaryEndpoint{
		Agent: "pi", NativeID: nativeFixture, NativeHandle: "fixture.jsonl", OrcaID: "trial",
		Surface: "chat", Workspace: workspace, RuntimeID: runtime, Profile: profile, PID: 21,
		Validate: func(_ context.Context, agent, id, handle string) bool {
			return agent == "pi" && id == nativeFixture && handle == "fixture.jsonl"
		},
		Run: func(_ context.Context, args ...string) ([]byte, error) {
			switch {
			case args[0] == "status":
				return fmt.Appendf(nil, `{"ok":true,"result":{"app":{"pid":21},"runtime":{"reachable":true,"runtimeId":%q}}}`, runtime), nil
			case slices.Equal(args[:3], []string{"agent", "show", "fixture.jsonl"}):
				return []byte(`{"ok":false,"error":{"code":"agent_provider_id","message":"Address it as orca_session_id:trial."}}`), errors.New("provider locator")
			case slices.Equal(args[:3], []string{"agent", "show", "orca_session_id:trial"}):
				return fmt.Appendf(nil, `{"ok":true,"result":{"orcaSessionId":"trial","kind":"chat","places":[{"kind":"chat","agent":"pi","hostId":"local","orcaSessionId":"orca_session_id:trial","workspace":%q,"title":%q}]}}`, workspace, title), nil
			case slices.Equal(args, []string{"chat", "rename", "--session", "trial", "--name", "Checked title", "--environment", "local", "--json"}):
				writes++
				title = "Checked title"
				return []byte(`{"ok":true,"result":{"changed":false}}`), nil
			default:
				t.Fatalf("unexpected command: %q", args)
				return nil, nil
			}
		},
	}
	w := c.Writer()
	for _, wrong := range []struct {
		got   *string
		value string
	}{{&runtime, "other-runtime"}, {&workspace, "other-workspace"}} {
		good := *wrong.got
		*wrong.got = wrong.value
		if err := w.Rename(t.Context(), title, "Checked title"); err == nil {
			t.Fatal("mismatched identity was writable")
		}
		*wrong.got = good
	}
	if b, ok := c.Binding(t.Context()); !ok || b.Title != title || b.Kind != "project" || b.Surface != "chat" {
		t.Fatalf("checked binding unavailable: %+v", b)
	}
	if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.conversationName','Pi Chat','$.conversationNameSource','user')`); err != nil {
		t.Fatal(err)
	}
	if err := w.Rename(t.Context(), title, "Checked title"); err == nil || writes != 0 {
		t.Fatal("manual name was writable")
	}
	if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_remove(record_json,'$.conversationName','$.conversationNameSource')`); err != nil {
		t.Fatal(err)
	}
	if err := w.Rename(t.Context(), title, "Checked title"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Read(t.Context()); got != "Checked title" || err != nil || writes != 1 {
		t.Fatalf("readback %q, writes %d, error %v", got, writes, err)
	}
}

func TestCanaryFreshClaudeOriginRequiresCreatedExactNativeSession(t *testing.T) {
	profile := t.TempDir()
	path := filepath.Join(profile, "agent-session-domain.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const title = "Inventory count"
	record := fmt.Sprintf(`{"schemaVersion":2,"sessionId":"trial","provider":"claude","createdAt":20,
		"location":{"executionHostId":"local"},"conversationName":%q,
		"providerHandleChain":[{"origin":"created","handle":{"provider":"claude","sessionId":%q}}]}`, title, nativeFixture)
	if _, err := db.Exec(`CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY, record_json TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO agent_session_records VALUES('trial',?)`, record); err != nil {
		t.Fatal(err)
	}
	at := place{Kind: "chat", Title: new(string)}
	*at.Title = title
	endpoint := CanaryEndpoint{Profile: profile, Agent: "claude", OrcaID: "trial", NativeID: nativeFixture, CreatedAfter: 20}
	if got := endpoint.approvedOrigin(t.Context(), at); got != titleAuto {
		t.Fatalf("fresh generated title origin is %q", got)
	}
	tooLate := endpoint
	tooLate.CreatedAfter++
	alreadyNamed := endpoint
	alreadyNamed.NativeBeforeTitle = "Existing native title"
	rebound := endpoint
	rebound.NativeID = "aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa"
	for _, candidate := range []CanaryEndpoint{tooLate, alreadyNamed, rebound} {
		if got := candidate.approvedOrigin(t.Context(), at); got != titleUnknown {
			t.Fatalf("unproven origin is %q", got)
		}
	}
	if _, err := db.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.conversationNameSource','user')`); err != nil {
		t.Fatal(err)
	}
	if got := endpoint.approvedOrigin(t.Context(), at); got != titleManual {
		t.Fatalf("manual title origin is %q", got)
	}
}

func TestCanaryEndpointTerminalRenamesOnlyTheExactLabel(t *testing.T) {
	title, handle := "", "term-fixture"
	writes := 0
	c := CanaryEndpoint{
		Agent: "codex", NativeID: nativeFixture, NativeHandle: nativeFixture, OrcaID: "trial",
		Surface: "terminal", Workspace: "project", RuntimeID: "fixture", PID: 21, PaneKey: "tab:leaf", Handle: handle,
		Validate: func(context.Context, string, string, string) bool { return true },
		Run: func(_ context.Context, args ...string) ([]byte, error) {
			switch {
			case args[0] == "status":
				return []byte(`{"ok":true,"result":{"app":{"pid":21},"runtime":{"reachable":true,"runtimeId":"fixture"}}}`), nil
			case slices.Equal(args[:3], []string{"agent", "show", nativeFixture}):
				return []byte(`{"ok":false,"error":{"code":"agent_provider_id","message":"Address it as orca_session_id:trial."}}`), errors.New("provider locator")
			case slices.Equal(args[:3], []string{"agent", "show", "orca_session_id:trial"}):
				return []byte(`{"ok":true,"result":{"orcaSessionId":"trial","kind":"terminal","places":[{"kind":"terminal","agent":"codex","hostId":"local","orcaSessionId":"trial","workspace":"project","paneKey":"tab:leaf"}]}}`), nil
			case slices.Equal(args[:3], []string{"terminal", "list", "--include-visual-layouts"}):
				return fmt.Appendf(nil, `{"ok":true,"result":{"terminals":[{"handle":%q,"executionHostId":"local","tabId":"tab","leafId":"leaf","agentIdentity":"codex"}],"visualLayouts":{"tabs":[{"tabId":"tab","title":%q,"panes":{"type":"terminal","handle":%q,"leafId":"leaf"}}]}}}`, handle, title, handle), nil
			case slices.Equal(args, []string{"terminal", "rename", "--terminal", "term-fixture", "--title", "Checked title", "--environment", "local", "--json"}):
				writes++
				title = "Checked title"
				return envelope(nil), nil
			default:
				t.Fatalf("unexpected command: %q", args)
				return nil, nil
			}
		},
	}
	w := c.Writer()
	handle = "rebound-terminal"
	if err := w.Rename(t.Context(), "", "Checked title"); err == nil || writes != 0 {
		t.Fatal("replacement terminal was writable")
	}
	handle = c.Handle
	if !w.TerminalLabel {
		t.Fatal("terminal was not distinguished from chat")
	}
	if b, ok := c.Binding(t.Context()); !ok || b.Kind != "project" || b.Surface != "terminal" {
		t.Fatalf("checked terminal binding unavailable: %+v", b)
	}
	if err := w.Rename(t.Context(), "", "Checked title"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Read(t.Context()); got != "Checked title" || err != nil || writes != 1 {
		t.Fatalf("readback %q, writes %d, error %v", got, writes, err)
	}
}

func TestCanaryEndpointBotRequiresExactOwner(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", profile)
	const botSession = "77777777-7777-4777-8777-777777777777"
	db, err := sql.Open("sqlite", filepath.Join(profile, "agent-session-domain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE agent_session_records (session_id TEXT PRIMARY KEY, record_json TEXT);
		INSERT INTO agent_session_records VALUES (?, ?)`, botSession, fmt.Sprintf(`{"schemaVersion":2,"provider":"pi","sessionId":%q,"location":{"executionHostId":"local","workspaceKind":"folder"}}`, botSession)); err != nil {
		t.Fatal(err)
	}
	owner := "bot-owner"
	c := CanaryEndpoint{
		Agent: "pi", NativeID: nativeFixture, NativeHandle: "fixture.jsonl", OrcaID: botSession,
		Surface: "chat", Workspace: "private-folder", BotOwner: owner, RuntimeID: "fixture", PID: 21, Profile: profile,
		Validate: func(context.Context, string, string, string) bool { return true },
		Run: func(_ context.Context, args ...string) ([]byte, error) {
			switch {
			case args[0] == "status":
				return []byte(`{"ok":true,"result":{"app":{"pid":21},"runtime":{"reachable":true,"runtimeId":"fixture"}}}`), nil
			case slices.Equal(args[:3], []string{"agent", "show", "fixture.jsonl"}):
				return fmt.Appendf(nil, `{"ok":false,"error":{"code":"agent_provider_id","message":"Address it as orca_session_id:%s."}}`, botSession), errors.New("provider locator")
			case slices.Equal(args[:3], []string{"agent", "show", "orca_session_id:" + botSession}):
				return fmt.Appendf(nil, `{"ok":true,"result":{"orcaSessionId":%q,"kind":"chat","places":[{"kind":"chat","agent":"pi","hostId":"local","orcaSessionId":%q,"workspace":"private-folder","title":"private-folder"}]}}`, botSession, botSession), nil
			case args[0] == "bot" && args[1] == "list":
				return fmt.Appendf(nil, `{"ok":true,"result":{"bots":[{"id":%q,"name":"private-folder"}]}}`, owner), nil
			case args[0] == "bot" && args[1] == "chats":
				return fmt.Appendf(nil, `{"ok":true,"result":{"chats":[{"id":%q,"botId":%q,"title":"Pi Chat"}]}}`, botSession, owner), nil
			default:
				t.Fatalf("unexpected command: %q", args)
				return nil, nil
			}
		},
	}
	if b, ok := c.Binding(t.Context()); !ok || b.Kind != "bot" || b.Title != "Pi Chat" {
		t.Fatalf("checked Bot binding unavailable: %+v", b)
	}
	owner = "other-bot"
	if err := c.Writer().Rename(t.Context(), "Pi Chat", "Checked title"); err == nil {
		t.Fatal("wrong Bot owner was writable")
	}
}
