package orcasync

import (
	"context"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// RecordNameCache keeps host identity lookups off the records RPC hot path.
// A stale value is safe to display while one refresh runs in the background.
type RecordNameCache struct {
	read     engine.RecordNameReader
	ttl      time.Duration
	onChange func(map[string]engine.RecordName)
	mu       sync.Mutex
	values   map[string]entry
	active   map[string]struct{}
}

type entry struct {
	name engine.RecordName
	at   time.Time
}

func NewRecordNameCache(read engine.RecordNameReader, ttl time.Duration, onChange func(map[string]engine.RecordName)) *RecordNameCache {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &RecordNameCache{read: read, ttl: ttl, onChange: onChange, values: make(map[string]entry), active: make(map[string]struct{})}
}

// CachedRecordNames never waits for a host process. Missing names are loaded
// asynchronously and become visible on the next call after refresh completes.
func (c *RecordNameCache) CachedRecordNames(ctx context.Context, keys []engine.RecordIdentity) map[string]engine.RecordName {
	if c == nil || c.read == nil || len(keys) == 0 {
		return nil
	}
	now := time.Now()
	result := make(map[string]engine.RecordName)
	missing := make([]engine.RecordIdentity, 0, len(keys))
	c.mu.Lock()
	for _, key := range keys {
		item, ok := c.values[key.OrcaID]
		if ok {
			result[key.OrcaID] = item.name
		}
		if !ok || now.Sub(item.at) >= c.ttl {
			missing = append(missing, key)
		}
	}
	c.mu.Unlock()
	if len(missing) > 0 {
		c.refresh(ctx, missing)
	}
	return result
}

func (c *RecordNameCache) refresh(parent context.Context, keys []engine.RecordIdentity) {
	unique := make([]engine.RecordIdentity, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	c.mu.Lock()
	for _, key := range keys {
		if _, ok := seen[key.OrcaID]; ok {
			continue
		}
		seen[key.OrcaID] = struct{}{}
		if _, ok := c.active[key.OrcaID]; ok {
			continue
		}
		c.active[key.OrcaID] = struct{}{}
		unique = append(unique, key)
	}
	c.mu.Unlock()
	if len(unique) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		names := c.read(ctx, unique)
		changed := make(map[string]engine.RecordName)
		c.mu.Lock()
		for _, key := range unique {
			delete(c.active, key.OrcaID)
			if name, ok := names[key.OrcaID]; ok {
				old, existed := c.values[key.OrcaID]
				c.values[key.OrcaID] = entry{name: name, at: time.Now()}
				if !existed || old.name != name {
					changed[key.OrcaID] = name
				}
			}
		}
		c.mu.Unlock()
		if len(changed) > 0 && c.onChange != nil {
			c.onChange(changed)
		}
	}()
}
