package orcasync

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unicode/utf16"
)

func TestReviewedDesktopLaunchRejectsAlternativeEntrypoints(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("reviewed release is x64")
	}
	official := filepath.Join(t.TempDir(), "Orca.exe")
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{nil, false},
		{[]string{official}, true},
		{[]string{official, "--updated"}, true},
		{[]string{official, "--serve"}, false},
		{[]string{official, "--user-data-dir=profile"}, false},
		{[]string{official, "--updated", "app.js"}, false},
		{[]string{"Orca.exe"}, false},
	} {
		if got := desktopOrcaEntrypoint(official, tc.args, official); got != tc.ok {
			t.Errorf("unexpected launch result for %d arguments: %t", len(tc.args), got)
		}
	}
	substitute := filepath.Join(t.TempDir(), "Orca.exe")
	if desktopOrcaEntrypoint(substitute, []string{substitute, "--updated"}, official) {
		t.Fatal("same filename at an unrelated path passed")
	}
}

func TestReviewedDesktopEnvironmentRequiresProfileAndRejectsAlternateLoading(t *testing.T) {
	profile := t.TempDir()
	valid := "ORCA_USER_DATA_PATH=" + profile
	for _, tc := range []struct {
		fields string
		ok     bool
	}{
		{valid, true},
		{"ORCA_USER_DATA_PATH=" + t.TempDir(), false},
		{valid + "\x00" + valid, false},
		{valid + "\x00node_options=--require fixture.cjs", false},
		{valid + "\x00ELECTRON_NO_ASAR=1", false},
		{valid + "\x00NODE_PATH=fixture", false},
		{valid + "\x00NODE_COMPILE_CACHE=fixture", false},
		{"PATH=fixture", false},
	} {
		block := utf16.Encode([]rune(tc.fields + "\x00\x00"))
		if got := desktopEnvironmentMatches(block, profile); got != tc.ok {
			t.Errorf("unexpected environment result: got %t, want %t", got, tc.ok)
		}
	}
}

func TestReviewedDesktopTreeDetectsChangedDependency(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "service.js")
	body := []byte("reviewed fixture")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	expected := desktopTreePin{1, desktopTreeDigest(map[string]string{"service.js": hex.EncodeToString(digest[:])})}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().After(past.Add(time.Minute)) || desktopFileExisted(info, past.Add(time.Minute)) {
		t.Fatal("a dependency created after launch passed with an old modification timestamp")
	}
	proof := &desktopArtifacts{dirs: make(map[string]os.FileInfo)}
	defer proof.close()
	if !proof.watch(root, true) || !desktopTreeMatches(t.Context(), root, time.Now(), expected) || !proof.current() {
		t.Fatal("reviewed fixture rejected")
	}
	if err := os.WriteFile(path, []byte("changed fixture!"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for proof.current() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if proof.current() || desktopTreeMatches(t.Context(), root, time.Now(), expected) {
		t.Fatal("changed dependency retained a live proof or matched the pinned digest")
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	if proof.current() {
		t.Fatal("restoring the original bytes resurrected an invalidated proof")
	}
}
