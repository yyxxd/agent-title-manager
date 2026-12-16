package orcasync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOrdinaryOrcaArtifactRejectsReplacementAtSamePath(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.asar")
	reviewed := []byte("reviewed fixture")
	if err := os.WriteFile(file, reviewed, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(reviewed)
	check := func() error {
		_, err := hashOrcaArtifact(file, hex.EncodeToString(digest[:]), time.Now())
		return err
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("changed fixture!"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := check(); !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatalf("artifact replacement was accepted: %v", err)
	}
}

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
	desktop := filepath.Join(root, "Orca.exe")
	otherNode := filepath.Join(root, "runtimes", "node-unverified", "node.exe")
	for _, tc := range []struct {
		image string
		args  []string
		want  string
	}{
		{image, []string{image, script, "--json"}, script},
		{image, []string{image, "--require", "injected.cjs", script}, ""},
		{image, []string{image, filepath.Join(root, "other", "orcad.js")}, ""},
		{image, []string{"other.exe", script}, ""},
		{image, []string{image, filepath.Base(script)}, ""},
		{desktop, []string{desktop, "--updated"}, ""},
		{desktop, []string{desktop, script}, ""},
		{otherNode, []string{otherNode, script}, ""},
	} {
		if got := ordinaryOrcaEntrypoint(tc.image, tc.args); got != tc.want {
			t.Fatalf("expected %t, got %t", tc.want != "", got != "")
		}
	}
}
