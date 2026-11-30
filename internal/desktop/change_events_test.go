package desktop

import (
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestChangeEmitterCoalescesAndStops(t *testing.T) {
	events := make(chan any, 10)
	s := &Service{emit: func(name string, data any) { events <- map[string]any{"name": name, "data": data} }, backend: Backend{
		OnChange: func(callback func(engine.ChangeEvent)) func() {
			go func() {
				for i := 0; i < 10; i++ {
					callback(engine.ChangeEvent{Unread: 7, Reason: "test"})
				}
			}()
			return func() {}
		},
	}}
	s.startChangeEmitter()
	defer func() { close(s.changeStop); <-s.changeDone }()
	select {
	case event := <-events:
		if event == nil {
			t.Fatal("empty event")
		}
	case <-time.After(time.Second):
		t.Fatal("coalesced event missing")
	}
	select {
	case extra := <-events:
		t.Fatalf("unexpected duplicate event: %+v", extra)
	case <-time.After(250 * time.Millisecond):
	}
}
