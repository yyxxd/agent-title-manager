package orcasync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOrdinaryOrcaRejectsSameUserProcessWithoutTrustedEntrypoint(t *testing.T) {
	_, _, _, err := pinnedOrcaProcess(uint32(os.Getpid()))
	if !errors.Is(err, ErrUnsupportedOrcaEntrypoint) || !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatalf("expected unsupported entrypoint for the test process, got %v", err)
	}
}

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
