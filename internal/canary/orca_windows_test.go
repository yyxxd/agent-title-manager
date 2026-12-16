package canary

import "testing"

func TestCanaryOrcaReadOnlyCommands(t *testing.T) {
	for _, args := range [][]string{
		{"status", "--environment", "local", "--json"},
		{"bot", "list", "--environment", "local", "--json"},
	} {
		if !orcaReadOnlyCommand(args) {
			t.Fatalf("expected read-only command: %q", args)
		}
	}
	for _, args := range [][]string{
		{"status", "--environment", "remote", "--json"},
		{"bot", "list", "--environment", "local", "--json", "--pairing-code", "unused"},
		{"chat", "rename", "--session", "test", "--name", "refused"},
	} {
		if orcaReadOnlyCommand(args) {
			t.Fatalf("observer permitted command: %q", args)
		}
	}
}

func TestCanaryOrcaRosterMustBeEmptyAndComplete(t *testing.T) {
	if !emptyOrcaRoster([]byte(`{"ok":true,"result":{"bots":[],"unreachable":[]}}`)) {
		t.Fatal("complete empty roster was rejected")
	}
	for _, wire := range []string{
		`{"ok":true,"result":{"bots":[]}}`,
		`{"ok":true,"result":{"bots":null,"unreachable":[]}}`,
		`{"ok":true,"result":{"bots":[],"unreachable":[{}]}}`,
		`{"ok":true,"result":{"bots":[{}],"unreachable":[]}}`,
		`{"ok":false,"result":{"bots":[],"unreachable":[]}}`,
	} {
		if emptyOrcaRoster([]byte(wire)) {
			t.Fatalf("ambiguous or populated roster accepted: %s", wire)
		}
	}
}
