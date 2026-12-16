package orcasync

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRegistryACPDomainCrossVolumeUsesLaunchAccountSlot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows volume path contract")
	}
	const slot = "f1d11edf5c5cbe84bc60d6c543d0d593"
	if dir := acpSlotDirectory(`X:\fixture\profile\agy-sessions`, `Y:\fixture\account`, slot); dir != `Y:\fixture\account\sessions\`+slot {
		t.Fatalf("cross-volume slot: %s", dir)
	}
	if dir := acpSlotDirectory(`X:\fixture\profile\agy-sessions`, `X:\fixture\account`, slot); dir != `X:\fixture\profile\agy-sessions\`+slot {
		t.Fatalf("same-volume slot: %s", dir)
	}
}

func TestRegistryACPDomainFallbackDoesNotAuthorizeOldTitleRoot(t *testing.T) {
	profile := t.TempDir()
	db := filepath.Join(profile, "agent-session-domain.db")
	account := filepath.Join(t.TempDir(), "antigravity-agy-chat")
	legacy, alternate := filepath.Join(account, "antigravity-acp"), filepath.Join(account, "antigravity-cli")
	slot := filepath.Join(profile, "agy-sessions", "f1d11edf5c5cbe84bc60d6c543d0d593")
	native := "aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa"
	var record orcaRegistryRecord
	record.SessionID = "44444444-4444-4444-8444-444444444444"
	record.AccountHome = registryAccount{Variable: "GEMINI_HOME", Path: account}
	launched := record.AccountHome
	record.LaunchedAccount.AccountHome = &launched
	body := func(root, name, contents string) string {
		file := filepath.Join(root, "brain", native, ".system_generated", "logs", name)
		putRegistryFixture(t, file, contents)
		return file
	}
	oldFull := body(legacy, "transcript_full.jsonl", "{}\n")
	body(alternate, "transcript_full.jsonl", "{}\n")
	old, err := locateACPRecord(db, native, true, record)
	if err != nil || old.TranscriptFile != oldFull || old.TitleRoot != "" || old.Scope == "" {
		t.Fatalf("legacy transcript became a write target: %+v %v", old, err)
	}
	if err := os.MkdirAll(slot, 0700); err != nil {
		t.Fatal(err)
	}
	fromLegacy, err := locateACPRecord(db, native, true, record)
	if err != nil || fromLegacy.TranscriptFile != oldFull || fromLegacy.TitleRoot != slot || fromLegacy.Scope != old.Scope {
		t.Fatalf("fallback changed account, slot or generation: %+v %v", fromLegacy, err)
	}
	body(slot, "transcript_full.jsonl", "{")
	if result, err := locateACPRecord(db, native, true, record); !errors.Is(err, errACPTranscriptFormat) || result.TranscriptFile != "" {
		t.Fatalf("partial higher-priority write silently fell back: %+v %v", result, err)
	}
	body(slot, "transcript_full.jsonl", "broken JSONL\n")
	if result, err := locateACPRecord(db, native, true, record); !errors.Is(err, errACPTranscriptFormat) || result.TranscriptFile != "" {
		t.Fatalf("malformed higher-priority write silently fell back: %+v %v", result, err)
	}
	newFull := body(slot, "transcript_full.jsonl", "{}\n")
	current, err := locateACPRecord(db, native, true, record)
	if err != nil || current.TranscriptFile != newFull || current.TitleRoot != slot || current.Scope != old.Scope {
		t.Fatalf("late transcript did not supersede fallback: %+v %v", current, err)
	}
	record.AccountHome.Path = t.TempDir()
	body(filepath.Join(record.AccountHome.Path, "antigravity-cli"), "transcript_full.jsonl", "{}\n")
	if _, err := locateACPRecord(db, native, true, record); !errors.Is(err, ErrNativePending) {
		t.Fatalf("disagreeing accounts accepted same native ID: %v", err)
	}
}
