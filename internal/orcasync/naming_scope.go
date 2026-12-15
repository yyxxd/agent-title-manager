package orcasync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func nativeScopeDigest(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	path = filepath.Clean(path)
	path = canonicalScopePath(path)
	if path == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

// Preserve the same scope when a slot first appears under a Windows 8.3
// alias. Canonicalize the existing ancestor even while the leaf is missing.
func canonicalScopePath(path string) string {
	canonical, err := filepath.EvalSymlinks(path)
	if err == nil {
		return canonical
	}
	parent := filepath.Dir(path)
	if !os.IsNotExist(err) || parent == path {
		return ""
	}
	root := canonicalScopePath(parent)
	if root == "" {
		return ""
	}
	return filepath.Join(root, filepath.Base(path))
}

func (i *Integration) BindingMatchesScope(ctx context.Context, agent, session string, binding Binding, scope string) bool {
	if scope == "" {
		return true
	}
	if agent == "pi" {
		return nativeScopeDigest(binding.Handle) == scope
	}
	if binding.Surface == "terminal" {
		_, err := i.readScopedTerminal(ctx, agent, session, binding.Handle, scope)
		return err == nil
	}
	if agent == "antigravity" {
		locator, err := acpLocation(ctx, binding.ID, session)
		return err == nil && locator.Scope == scope
	}
	account, err := NativeNamingScope(ctx, agent, session, binding)
	return err == nil && nativeScopeDigest(account) == scope
}

func (i *Integration) readScopedTerminal(ctx context.Context, agent, session, handle, scope string) (string, error) {
	if i.ReadNativeInScope == nil || !nativeID.MatchString(session) || scope == "" ||
		!validLocator(ctx, i.Validate, agent, session, handle) {
		return "", ErrNativePending
	}
	title, err := i.ReadNativeInScope(ctx, agent, session, handle, scope)
	if err != nil || !validObservedTitle(title) {
		return "", ErrNativePending
	}
	return title, nil
}

// NativeNamingScope returns the local account for an independently verified
// chat binding. A terminal uses the configured adapter's own native locator.
func NativeNamingScope(ctx context.Context, agent, session string, binding Binding) (string, error) {
	if binding.Surface == "terminal" {
		return "", nil
	}
	if binding.Surface != "chat" || !nativeID.MatchString(session) {
		return "", ErrNativePending
	}
	if agent == "antigravity" {
		return acpRoot(ctx, binding.ID, session)
	}
	if !nativeID.MatchString(binding.ID) {
		return "", ErrNativePending
	}
	var variable, field, transport string
	switch agent {
	case "codex":
		variable, field, transport = "CODEX_HOME", "threadId", "codex-app-server"
	case "claude":
		variable, field, transport = "CLAUDE_CONFIG_DIR", "sessionId", "claude-sdk"
	case "pi":
		// The verified Pi handle is already scoped to the adapter's session root.
		return "", nil
	default:
		return "", ErrNativePending
	}
	db, err := openOrcaDatabase(orcaDatabase())
	if err != nil {
		return "", err
	}
	defer db.Close()
	var account string
	err = db.QueryRowContext(ctx, `SELECT json_extract(record_json,'$.accountHome.path')
		FROM agent_session_records
		WHERE session_id=? AND json_extract(record_json,'$.sessionId')=session_id
		AND json_extract(record_json,'$.schemaVersion')=2 AND json_extract(record_json,'$.provider')=?
		AND json_extract(record_json,'$.location.executionHostId')='local'
		AND json_extract(record_json,'$.accountHome.variable')=?
		AND ((json_extract(record_json,'$.providerHandleChain[#-1].handle.transport')=?
			AND json_extract(record_json,'$.providerHandleChain[#-1].handle.agent')=?
			AND json_extract(record_json,'$.providerHandleChain[#-1].handle.nativeId')=?)
		OR (json_extract(record_json,'$.providerHandleChain[#-1].handle.transport') IS NULL
			AND json_extract(record_json,'$.providerHandleChain[#-1].handle.provider')=?
			AND json_extract(record_json,?)=?))`, binding.ID, agent, variable, transport, agent, session,
		agent, "$.providerHandleChain[#-1].handle."+field, session).Scan(&account)
	if err != nil || !filepath.IsAbs(account) {
		return "", ErrNativePending
	}
	info, err := os.Lstat(account)
	if err != nil || !info.IsDir() || !unredirectedPath(account, info) {
		return "", ErrNativePending
	}
	return account, nil
}
