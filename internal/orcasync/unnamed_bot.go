package orcasync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// Only the settlement observer, explicit rebind verification and the pinned Bot intent inspect null.
type botObservationKey struct{}

func strictRoster(ctx context.Context) bool { return inspectingBot(ctx) || engine.IsManualRetry(ctx) }

func inspectingBot(ctx context.Context) bool {
	return ctx.Value(botObservationKey{}) != nil || engine.IsUnnamedBotSync(ctx)
}

// Reject ambiguous JSON before encoding/json can collapse duplicate keys or
// match a different case of "title". Truncated results cannot prove uniqueness.
func completeRosterCLI(run runCLI) runCLI {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		raw, err := run(ctx, args...)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(raw) || !uniqueFields(json.NewDecoder(bytes.NewReader(raw)), 0) {
			return nil, errors.New("Bot 名册不完整")
		}
		return raw, nil
	}
}

func uniqueFields(d *json.Decoder, depth int) bool {
	if depth > 64 {
		return false
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			lower := strings.ToLower(key)
			if err != nil || !ok || seen[lower] {
				return false
			}
			seen[lower] = true
			switch lower {
			case "id", "title", "bots", "chats", "name", "result", "ok", "truncated":
				if key != lower {
					return false
				}
			}
			if key == "truncated" {
				value, err := d.Token()
				if err != nil || value != false {
					return false
				}
			} else if !uniqueFields(d, depth+1) {
				return false
			}
		}
	case json.Delim('['):
		for d.More() {
			if !uniqueFields(d, depth+1) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}

// The orchestration ledger records delegation (acts_for), not Bot ownership.
// Require a readable ledger, but only the complete Bot roster can identify the owner.
func unnamedFolder(ctx context.Context, id, agent string) bool {
	ctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	path := orcaDatabase()
	db, err := openOrcaDatabase(path)
	if err != nil {
		return false
	}
	defer db.Close()
	if !folderSessionWithDB(ctx, db, id, agent) {
		return false
	}
	record, ok := readNameRecord(ctx, db, id)
	if !ok || record.nameType.Valid || record.sourceType.Valid {
		return false
	}
	ledger, err := openOrcaDatabase(filepath.Join(filepath.Dir(path), "orchestration.db"))
	if err != nil {
		return false
	}
	defer ledger.Close()
	var count int
	if err := ledger.QueryRowContext(ctx, "SELECT count(*) FROM bot_conversation_acts_for WHERE session_id IN (?,?)", id, idPrefix+id).Scan(&count); err != nil {
		return false
	}
	return count <= 1
}
