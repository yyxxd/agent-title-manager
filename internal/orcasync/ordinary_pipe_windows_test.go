package orcasync

import (
	"path/filepath"
	"testing"
)

func TestOrdinaryOrcaEntrypointIsBundledAndDirect(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "runtimes", "node-"+verifiedOrcaNode, "node.exe")
	script := filepath.Join(root, "server", "orcad.js")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{image, script, "--json"}, script},
		{[]string{image, "--require", "injected.cjs", script}, ""},
		{[]string{image, filepath.Join(root, "other", "orcad.js")}, ""},
		{[]string{"other.exe", script}, ""},
		{[]string{image, filepath.Base(script)}, ""},
	} {
		if got := ordinaryOrcaEntrypoint(image, tc.args); got != tc.want {
			t.Fatalf("expected %t, got %t", tc.want != "", got != "")
		}
	}
}
