package orcasync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func locateACPRecord(database, native string, requireTranscript bool, record orcaRegistryRecord) (acpLocator, error) {
	account := record.AccountHome
	if launched := record.LaunchedAccount.AccountHome; launched != nil {
		if account != (registryAccount{}) && (account.Variable != "GEMINI_HOME" ||
			!localAccountPath(account.Path) || !samePath(account.Path, launched.Path)) {
			return acpLocator{}, ErrNativePending
		}
		account = *launched
	}
	if account.Variable != "GEMINI_HOME" {
		return acpLocator{}, ErrNativePending
	}
	return locateACPDomain(database, account.Path, native, record.SessionID, requireTranscript, record.LaunchedAccount.AccountHome != nil)
}

func locateACPDomain(database, account, native, orcaID string, requireTranscript, launched bool) (acpLocator, error) {
	if !nativeID.MatchString(native) || !localAccountPath(account) || !validACPDomainID(orcaID) {
		return acpLocator{}, ErrNativePending
	}
	if err := validateAccountDirectory(account); err != nil {
		return acpLocator{}, err
	}
	slots := filepath.Join(filepath.Dir(database), "agy-sessions")
	sum := sha256.Sum256([]byte(orcaID))
	slot := hex.EncodeToString(sum[:16])
	if rel, err := filepath.Rel(slots, account); err == nil && filepath.IsLocal(rel) && rel != "." {
		accountSlot, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if !samePath(filepath.Join(slots, accountSlot), filepath.Join(slots, slot)) {
			return acpLocator{}, ErrNativePending
		}
	}
	modern := acpSlotDirectory(slots, account, slot)
	err := validateACPDirectory(modern)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return acpLocator{}, err
	}
	result := acpLocator{}
	legacy := acpLegacyRoots(account)
	legacyOnly := false
	if err != nil && !launched {
		legacyErr := validateACPDirectory(legacy[0])
		if legacyErr != nil && !errors.Is(legacyErr, os.ErrNotExist) {
			return acpLocator{}, legacyErr
		}
		if legacyErr == nil {
			result.TitleRoot, result.Scope = legacy[0], nativeScopeDigest(legacy[0])
			legacyOnly = true
		}
	}
	if !legacyOnly {
		accountScope, slotScope := nativeScopeDigest(account), nativeScopeDigest(modern)
		if accountScope == "" || slotScope == "" {
			return acpLocator{}, ErrNativePending
		}
		proof := sha256.Sum256([]byte(accountScope + "\x00" + slotScope))
		result.Scope = hex.EncodeToString(proof[:])
		if err == nil {
			result.TitleRoot = modern
		}
	}
	result.TranscriptRoot = result.TitleRoot
	if !requireTranscript {
		return result, nil
	}
	return findACPTranscript(result, append([]string{modern}, legacy...), native, legacyOnly)
}

func validACPDomainID(id string) bool {
	return len(id) >= 8 && sessionID.MatchString(id)
}

func acpSlotDirectory(slots, account, slot string) string {
	dir := filepath.Join(slots, slot)
	if _, err := filepath.Rel(account, dir); err != nil {
		return filepath.Join(account, "sessions", slot)
	}
	return dir
}

func acpLegacyRoots(account string) []string {
	cli, acp := filepath.Join(account, "antigravity-cli"), filepath.Join(account, "antigravity-acp")
	if base := filepath.Base(account); base == "antigravity-chat" || base == "antigravity-agy-chat" {
		return []string{acp, cli}
	}
	return []string{cli, acp}
}
