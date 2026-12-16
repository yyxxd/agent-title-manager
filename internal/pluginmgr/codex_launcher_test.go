package pluginmgr

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCodexBundledUpdateChecksStableLauncherAndRegistration(t *testing.T) {
	const customGroup = `[{"matcher":"custom","hooks":[{"type":"command","command":"custom-hook-one"},{"type":"command","command":"custom-hook-two"},{"type":"command","command":"custom-hook-three"},{"type":"command","command":"custom-hook-four"},{"type":"command","command":"custom-hook-five"}]}]`
	const userHooks = `{"hooks":{"SessionStart":` + customGroup + `,"Stop":` + customGroup + `}}`
	original := codexLauncher
	lf := strings.ReplaceAll(string(original), "\r\n", "\n")
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	for _, tc := range []struct {
		name, embedded, onDisk string
		missingStop, wantOK    bool
	}{
		{name: "LF in both", embedded: lf, onDisk: lf, wantOK: true},
		{name: "CRLF launcher on LF build", embedded: lf, onDisk: crlf, wantOK: true},
		{name: "LF launcher on CRLF build", embedded: crlf, onDisk: lf, wantOK: true},
		{name: "CRLF in both", embedded: crlf, onDisk: crlf, wantOK: true},
		{name: "different script", embedded: lf, onDisk: strings.Replace(lf, "node:fs", "node:os", 1)},
		{name: "mixed line endings", embedded: lf, onDisk: strings.Replace(lf, "\n", "\r\n", 1)},
		{name: "BOM", embedded: lf, onDisk: "\uFEFF" + lf},
		{name: "missing Stop hook", embedded: lf, onDisk: crlf, missingStop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codexLauncher = []byte(tc.embedded)
			t.Cleanup(func() { codexLauncher = original })
			m, homes := testManager(t)
			settings := filepath.Join(homes["codex"], "hooks.json")
			writeFixture(t, settings, userHooks)
			bundle := filepath.Join(m.bundled, "codex")
			stageCodexLauncherRelease(t, bundle, "0.2.5", "export const prior = true;\n")
			mustInvoke(t, m, "enable", request{ID: "codex"})
			before := readFixture(t, settings)
			if strings.Count(before, "codex-hook.mjs") != 2 || strings.Count(before, "custom-hook-") != 10 {
				t.Fatal("expected two managed hooks and ten user hooks")
			}
			if tc.missingStop {
				before = removeManagedCodexStop(t, before)
				writeFixture(t, settings, before)
			}
			state, err := m.load()
			if err != nil {
				t.Fatal(err)
			}
			prior := state.Items["codex"]
			launcher := filepath.Join(m.root, "codex-hook.mjs")
			writeFixture(t, launcher, tc.onDisk)
			const nextScript = "export const next = true;\n"
			stageCodexLauncherRelease(t, bundle, "0.2.8", nextScript)
			result, err := m.AutoUpdateBuiltins(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if readFixture(t, settings) != before || readFixture(t, launcher) != tc.onDisk {
				t.Fatal("update changed hook commands, user settings, or the existing launcher")
			}
			state, err = m.load()
			if err != nil || state.Pending != nil {
				t.Fatalf("update left an incomplete registry: %v", err)
			}
			got := state.Items["codex"]
			if !tc.wantOK {
				if len(result.Upgraded) != 0 || len(result.Failed) != 1 || result.Failed[0].ID != "codex" ||
					!reflect.DeepEqual(got, prior) {
					t.Fatalf("invalid launcher or registration was not rejected: %+v", result)
				}
				return
			}
			if len(result.Failed) != 0 || len(result.Upgraded) != 1 ||
				result.Upgraded[0].FromVersion != "0.2.5" || result.Upgraded[0].ToVersion != "0.2.8" ||
				got.Manifest.Version != "0.2.8" || got.Dir == prior.Dir || !got.Enabled || got.Entry != prior.Entry {
				t.Fatalf("expected a staged 0.2.8 package with the original registration: %+v", result)
			}
			if readFixture(t, filepath.Join(m.packageDir(got.release), "index.mjs")) != nextScript ||
				readFixture(t, filepath.Join(m.packageDir(prior.release), "index.mjs")) != "export const prior = true;\n" {
				t.Fatal("expected the new package to be active and the prior package to be unchanged")
			}
		})
	}
}

func stageCodexLauncherRelease(t *testing.T, dir, version, script string) {
	t.Helper()
	packageFixture(t, dir, "codex", "codex", version)
	manifest := filepath.Join(dir, manifestName)
	writeFixture(t, manifest, strings.ReplaceAll(readFixture(t, manifest), "test-entry.mjs", "index.mjs"))
	writeFixture(t, filepath.Join(dir, "index.mjs"), script)
}

func removeManagedCodexStop(t *testing.T, settings string) string {
	t.Helper()
	var root map[string]map[string][]json.RawMessage
	if err := json.Unmarshal([]byte(settings), &root); err != nil {
		t.Fatal(err)
	}
	groups := root["hooks"]["Stop"]
	if len(groups) != 2 || !strings.Contains(string(groups[1]), "codex-hook.mjs") {
		t.Fatal("missing the managed Stop group to remove")
	}
	root["hooks"]["Stop"] = groups[:1]
	data, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
