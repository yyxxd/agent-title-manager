package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
)

// liveReasoning keeps the provider's own words separate from catalog guesses.
type liveReasoning struct {
	Levels []string `json:"levels,omitempty"`
}

func parseLiveReasoning(raw json.RawMessage) liveReasoning {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return liveReasoning{}
	}
	var levels []string
	for _, entry := range entries {
		var value string
		if json.Unmarshal(entry, &value) != nil {
			var row struct {
				Effort string `json:"effort"`
			}
			if json.Unmarshal(entry, &row) == nil {
				value = row.Effort
			}
		}
		if value != "" && validEffort(value) && !slices.Contains(levels, value) {
			levels = append(levels, value)
		}
	}
	return liveReasoning{Levels: levels}
}

func (c reasoningLookup) resolveLive(protocol, base, model string, live liveReasoning) ReasoningCapability {
	if len(live.Levels) > 0 {
		return ReasoningCapability{Mode: reasoningEffort, Efforts: live.Levels, Confidence: confidenceLive, Sources: []string{"upstream"}}
	}
	return c.resolve(protocol, base, model)
}

// Draft discoveries are scoped to the actual list endpoint, protocol and
// credential. Only the saved model's facts, with no credential identifier,
// are persisted together with its settings.
type liveModelScope struct {
	protocol string
	endpoint string
	key      [sha256.Size]byte
}

func modelScope(protocol, base string, legacy bool, key []byte) (liveModelScope, bool) {
	endpoints, err := resolveEndpoints(protocol, base, "", legacy)
	if err != nil || endpoints.ModelsURL == "" {
		return liveModelScope{}, false
	}
	return liveModelScope{protocol, endpoints.ModelsURL, sha256.Sum256(key)}, true
}

type liveModelCache struct {
	mu       sync.Mutex
	sequence uint64
	lists    map[liveModelScope]liveModelList
}

type liveModelList struct {
	sequence uint64
	models   map[string]liveReasoning
}

func (c *liveModelCache) begin(scope liveModelScope) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lists == nil {
		c.lists = make(map[liveModelScope]liveModelList)
	}
	c.sequence++
	list, found := c.lists[scope]
	if !found && len(c.lists) >= 8 {
		var oldest liveModelScope
		seq := c.sequence
		for candidate, entry := range c.lists {
			if entry.sequence < seq {
				oldest, seq = candidate, entry.sequence
			}
		}
		delete(c.lists, oldest)
	}
	list.sequence = c.sequence
	c.lists[scope] = list
	return c.sequence
}

func (c *liveModelCache) get(scope liveModelScope, model string) (liveReasoning, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	models := c.lists[scope].models
	if models == nil {
		return liveReasoning{}, false
	}
	// A complete refresh can retract levels by omitting the row.
	return models[model], true
}

func (e *Engine) rememberLiveModels(ctx context.Context, seq uint64, scope liveModelScope, items []modelItem) error {
	c := &e.liveModels
	c.mu.Lock()
	defer c.mu.Unlock()
	if seq != c.lists[scope].sequence {
		return errors.New("模型列表已被更新，请重试")
	}
	models := make(map[string]liveReasoning)
	for _, item := range items {
		if item.live != nil {
			models[item.ID] = *item.live
		}
	}
	_, err := transact(ctx, e.db, func(tx *sql.Tx) (struct{}, error) {
		saved, secret, err := loadSettings(ctx, tx)
		if err != nil {
			return struct{}{}, err
		}
		if saved.APIProtocol != scope.protocol {
			return struct{}{}, nil
		}
		key, err := credential(secret, true)
		if err != nil {
			return struct{}{}, nil
		}
		defer clear(key)
		current, ok := modelScope(saved.APIProtocol, saved.APIBaseURL, saved.apiLegacy, key)
		if !ok || current != scope {
			return struct{}{}, nil
		}
		raw := encodeLiveReasoning(models[saved.APIModel])
		_, err = tx.ExecContext(ctx, "UPDATE settings SET api_model_levels=? WHERE id=1", raw)
		return struct{}{}, err
	})
	if err != nil {
		return err
	}
	c.lists[scope] = liveModelList{sequence: seq, models: models}
	return nil
}

func encodeLiveReasoning(live liveReasoning) string {
	if len(live.Levels) == 0 {
		return ""
	}
	raw, _ := json.Marshal(live.Levels)
	return string(raw)
}

func (e *Engine) reasoningForProfile(s Settings, key []byte) liveReasoning {
	scope, ok := modelScope(s.APIProtocol, s.APIBaseURL, s.apiLegacy, key)
	if ok {
		if live, found := e.liveModels.get(scope, strings.TrimSpace(s.APIModel)); found {
			return live
		}
	}
	return parseLiveReasoning(json.RawMessage(s.apiModelLevels))
}

func (s *Settings) setLiveDraft(saved Settings, keyChanged bool) {
	if keyChanged || !saved.sameAPIAddress(s.APIBaseURL) || s.APIProtocol != saved.APIProtocol || strings.TrimSpace(s.APIModel) != saved.APIModel {
		s.apiModelLevels = ""
	}
}
