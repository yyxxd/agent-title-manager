package engine

import (
	"context"
	"sync"
)

type chatSendKey struct {
	agent, id string
	orca      bool
}

type chatSendGate struct {
	mu     sync.Mutex
	active map[chatSendKey]chan struct{}
}

// Take all keys together. A registry page waiting for one target leaves its
// other targets available, and callers never wait here inside a transaction.
func (g *chatSendGate) lock(ctx context.Context, keys ...chatSendKey) (func(), error) {
	if len(keys) == 0 {
		return func() {}, ctx.Err()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		g.mu.Lock()
		var wait chan struct{}
		for _, key := range keys {
			if wait = g.active[key]; wait != nil {
				break
			}
		}
		if wait == nil {
			if g.active == nil {
				g.active = make(map[chatSendKey]chan struct{})
			}
			done := make(chan struct{})
			for _, key := range keys {
				g.active[key] = done
			}
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				for _, key := range keys {
					delete(g.active, key)
				}
				close(done)
				g.mu.Unlock()
			}, nil
		}
		g.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (e *Engine) chatTargetKeys(ctx context.Context, job syncJob) ([]chatSendKey, error) {
	keys := []chatSendKey{{agent: job.agent, id: job.orcaID, orca: true}, {agent: job.agent, id: job.sessionID}}
	// A lock on an older native binding also disqualifies this Chat.
	// The send transaction rechecks the generation after taking the keys.
	rows, err := e.reader().QueryContext(ctx, `SELECT DISTINCT b.native_id
		FROM session_registry r JOIN session_registration_bindings b ON b.registry_id=r.id
		WHERE r.agent=? AND r.entry IN ('orca','bot') AND r.source_session=? AND b.ended_at IS NOT NULL AND (b.scope=? OR r.agent='pi')`, job.agent, job.orcaID, job.scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		key := chatSendKey{agent: job.agent}
		if err := rows.Scan(&key.id); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}
