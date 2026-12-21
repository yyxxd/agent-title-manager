package engine

import (
	"context"
	"time"
)

type ChangeEvent struct {
	Source SessionSource `json:"-"`
	Unread int           `json:"unread"`
	Reason string        `json:"reason"`
	At     string        `json:"at"`
}

// OnChange subscribes to committed state changes and returns an unsubscribe function.
func (e *Engine) OnChange(callback func(ChangeEvent)) func() {
	e.changeMu.Lock()
	e.onChange = append(e.onChange, callback)
	index := len(e.onChange) - 1
	e.changeMu.Unlock()
	return func() {
		e.changeMu.Lock()
		if index < len(e.onChange) {
			e.onChange[index] = nil
		}
		e.changeMu.Unlock()
	}
}

func (e *Engine) notifyChange(reason string) {
	e.notifySourceChange(reason, SessionSource{})
}

func (e *Engine) notifySourceChange(reason string, source SessionSource) {
	switch reason {
	case "event.submit", "model.finished", "sync.finished", "title.ack", "title.defer", "binding.attached", "sync.retry", "records.releaseProtection":
		signal(e.receiptWake)
	}
	e.changeMu.RLock()
	callbacks := append([]func(ChangeEvent){}, e.onChange...)
	e.changeMu.RUnlock()
	if len(callbacks) == 0 || e.ctx.Err() != nil {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		var unread int
		if err := e.reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM events e WHERE "+recordUnread).Scan(&unread); err != nil || ctx.Err() != nil {
			return
		}
		event := ChangeEvent{Source: source, Unread: unread, Reason: reason, At: e.now().UTC().Format(time.RFC3339Nano)}
		for _, callback := range callbacks {
			if callback != nil {
				callback(event)
			}
		}
	}()
}
