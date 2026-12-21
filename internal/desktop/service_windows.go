package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

type Backend struct {
	Engine                     ipc.Handler
	Plugins                    ipc.Handler
	ObserveCodexHook           func(context.Context, json.RawMessage) (any, error)
	AutoUpdateBuiltins         func(context.Context) (any, error)
	Enabled                    func(context.Context, string) (bool, error)
	OrcaEnabled                func(context.Context, string) bool
	ResolveTitleOrigin         func(context.Context, string, string, string, string) (orcasync.Binding, bool)
	RetryBinding               func(context.Context, string, string, string, string) (orcasync.Binding, bool)
	BindingMatchesScope        func(context.Context, string, string, orcasync.Binding, string) bool
	NativeTitleMatches         func(context.Context, string, string, string, string) (bool, error)
	ReadProtectionTitles       func(context.Context, string, string, string, string) (string, *string, error)
	ReadScopedProtectionTitles func(context.Context, string, string, string, string, string) (string, *string, error)
	RecordNames                engine.RecordNameReader
	RecordNameCache            *orcasync.RecordNameCache
	OnChange                   func(func(engine.ChangeEvent)) func()
	AttachBinding              func(context.Context, engine.ConfirmedBinding) error
	UnboundRetryTarget         func(context.Context, string) (engine.UnboundRetryTarget, error)
	VerifyRebind               func(context.Context, engine.UnboundRetryTarget) (engine.RebindEvidence, error)
	QueueRebind                func(context.Context, engine.UnboundRetryTarget, engine.RebindEvidence) (string, error)
	Observe                    func(context.Context)
	Close                      func() error
	InboxEnqueue               func(context.Context, string, string, string, any) (engine.InboxEntry, bool, error)
	InboxRecover               func(context.Context) error
	InboxClaimDue              func(context.Context, int) ([]engine.InboxEntry, error)
	InboxPending               func(context.Context, string, string, string) (bool, error)
	RegistryNeedsBinding       func(context.Context, string) (bool, error)
	InboxUpdate                func(context.Context, string, string, string, bool) error
	InboxRetry                 func(context.Context, string, string, string, string, string) (string, error)
}

type Service struct {
	proofs            claimProofs
	scope             string
	open              func() (Backend, error)
	backend           Backend
	listener          net.Listener
	done              chan struct{}
	ingress           *eventIngress
	quit              func()
	appearance        *appearance
	appearanceChanged func()
	emit              func(string, any)
	pendingAutoUpdate any
	updater           *updateController
	stopObserver      func()
	recordNamesStop   func()
	changeInput       chan engine.ChangeEvent
	changeStop        chan struct{}
	changeDone        chan struct{}
	changeUnsubscribe func()
	pendingChange     any
	pendingNames      any
}

func (s *Service) bindEmitter(emit func(string, any)) {
	s.emit = emit
	if s.pendingAutoUpdate != nil {
		emit("plugins:auto-update", s.pendingAutoUpdate)
		s.pendingAutoUpdate = nil
	}
	if s.pendingChange != nil {
		emit("records:changed", s.pendingChange)
		s.pendingChange = nil
	}
	if s.pendingNames != nil {
		emit("records:names-updated", s.pendingNames)
		s.pendingNames = nil
	}
}

func NewService(scope string, open func() (Backend, error)) *Service {
	return &Service{scope: scope, open: open}
}

// SetUpdater attaches the in-app update controller to the service.
func (s *Service) SetUpdater(c *updateController) {
	s.updater = c
	if c != nil {
		// Late-bound: Service.emit is assigned when the Wails app starts.
		c.bind(func(name string, data any) {
			if s.emit != nil {
				s.emit(name, data)
			}
		})
	}
}

func (s *Service) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	listener, err := ipc.Listen(s.scope)
	if err != nil {
		return err
	}
	backend, err := s.open()
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	s.backend, s.listener, s.done = backend, listener, make(chan struct{})
	if backend.RecordNameCache != nil {
		backend.RecordNameCache.SetOnChange(func(changed map[string]engine.RecordName) {
			if s.emit != nil {
				s.emit("records:names-updated", changed)
			} else {
				s.pendingNames = changed
			}
		})
		s.recordNamesStop = backend.RecordNameCache.Close
	}
	s.startChangeEmitter()
	if backend.AutoUpdateBuiltins != nil {
		if result, err := backend.AutoUpdateBuiltins(ctx); err == nil && s.emit != nil {
			if summary, ok := result.(pluginmgr.AutoUpdateResult); ok && (len(summary.Upgraded) > 0 || len(summary.Failed) > 0) {
				s.emit("plugins:auto-update", result)
			}
		} else if err == nil {
			if summary, ok := result.(pluginmgr.AutoUpdateResult); ok && (len(summary.Upgraded) > 0 || len(summary.Failed) > 0) {
				s.pendingAutoUpdate = result
			}
		} else if err != nil {
			log.Printf("plugin auto-update: %T", err)
		}
	}
	s.ingress = startIngress(ctx, backend)
	if backend.InboxRecover != nil {
		if err := backend.InboxRecover(ctx); err != nil {
			if s.recordNamesStop != nil {
				s.recordNamesStop()
			}
			return errors.Join(err, listener.Close(), backend.Close())
		}
	}
	if s.updater != nil {
		s.updater.start(ctx)
	}
	go func() {
		defer close(s.done)
		if err := ipc.Serve(ctx, listener, s.pluginEvent); err != nil {
			log.Printf("bridge: %T", err)
		}
	}()
	if backend.Observe != nil {
		observerCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			backend.Observe(observerCtx)
		}()
		s.stopObserver = func() { cancel(); <-done }
	}
	return nil
}

func (s *Service) ServiceShutdown() error {
	if s.listener == nil {
		if s.recordNamesStop != nil {
			s.recordNamesStop()
		}
		return nil
	}
	if s.stopObserver != nil {
		s.stopObserver()
	}
	if s.changeUnsubscribe != nil {
		s.changeUnsubscribe()
	}
	if s.changeStop != nil {
		close(s.changeStop)
		<-s.changeDone
	}
	if s.recordNamesStop != nil {
		s.recordNamesStop()
	}
	if s.updater != nil {
		s.updater.stopWorker()
	}
	err := s.listener.Close()
	<-s.done
	s.proofs.workers.Wait()
	s.ingress.stop()
	return errors.Join(err, s.backend.Close())
}

func (s *Service) startChangeEmitter() {
	if s.backend.OnChange == nil {
		return
	}
	s.changeInput = make(chan engine.ChangeEvent, 16)
	s.changeStop = make(chan struct{})
	s.changeDone = make(chan struct{})
	s.changeUnsubscribe = s.backend.OnChange(func(change engine.ChangeEvent) {
		select {
		case s.changeInput <- change:
		default:
		}
	})
	go func() {
		defer close(s.changeDone)
		var timer *time.Timer
		var timerC <-chan time.Time
		var latest engine.ChangeEvent
		for {
			select {
			case <-s.changeStop:
				if timer != nil {
					timer.Stop()
				}
				return
			case latest = <-s.changeInput:
				if (latest.Reason == "records.source.alert" || latest.Reason == "records.source.recovered") && s.emit != nil {
					s.emit("records:sources-changed", latest)
				}
				if timer == nil {
					timer = time.NewTimer(150 * time.Millisecond)
				} else {
					timer.Reset(150 * time.Millisecond)
				}
				timerC = timer.C
			case <-timerC:
				payload := map[string]any{"unread": latest.Unread, "reason": latest.Reason, "at": latest.At}
				if s.emit != nil {
					s.emit("records:changed", payload)
				} else {
					s.pendingChange = payload
				}
				timerC = nil
			}
		}
	}()
}

var engineMethods = []string{"providers.test", "providers.models", "providers.reasoning", "providers.subscriptionModels", "providers.endpoints", "stats.daily", "stats.range", "records.list", "records.open", "records.counts", "records.markRead", "sync.retry", "sync.adopt"}
var pluginMethods = []string{"plugins.list", "plugins.install", "plugins.update", "plugins.enable", "plugins.disable"}
var registryMethods = []string{"records.sessions.list", "records.sessions.detail", "records.sources.health", "records.reconcile", "records.reconcile.status"}

func (s *Service) Call(ctx context.Context, method string, body string) (any, error) {
	if len(body) > 256*1024 || !json.Valid([]byte(body)) || !strings.HasPrefix(strings.TrimSpace(body), "{") {
		return nil, errors.New("设置请求无效")
	}
	switch {
	case method == "settings.get" || method == "settings.save":
		return s.publicSettings(ctx, method, json.RawMessage(body))
	case method == "records.unlock":
		return s.unlockRecord(ctx, json.RawMessage(body))
	case method == "sync.bind":
		return s.rebindSync(ctx, json.RawMessage(body))
	case method == "records.list" || method == "records.open" || method == "records.counts" || method == "records.markRead":
		value, err := s.backend.Engine(ctx, method, json.RawMessage(body))
		if err == nil && s.backend.RecordNameCache != nil && (method == "records.list" || method == "records.open") {
			keys := engine.RecordIdentities(value)
			value = engine.AttachCachedRecordNames(value, s.backend.RecordNameCache.CachedRecordNames(ctx, keys))
		}
		return value, err
	case method == "records.sessions.list" || method == "records.sessions.detail":
		value, err := s.backend.Engine(ctx, method, json.RawMessage(body))
		if err == nil && s.backend.RecordNameCache != nil {
			value = engine.AttachCachedRecordNames(value, s.backend.RecordNameCache.CachedRecordNames(ctx, engine.RecordIdentities(value)))
		}
		return value, err
	case slices.Contains(engineMethods, method) || slices.Contains(registryMethods, method):
		return s.backend.Engine(ctx, method, json.RawMessage(body))
	case slices.Contains(pluginMethods, method):
		return s.backend.Plugins(ctx, method, json.RawMessage(body))
	case method == "desktop.get":
		return s.preferences()
	case method == "desktop.startup":
		return s.setPreferences(json.RawMessage(body))
	case method == "desktop.appearance.get":
		return s.appearance.snapshot(), nil
	case method == "desktop.appearance.set":
		state, err := s.appearance.set(json.RawMessage(body))
		if err == nil {
			s.appearanceChanged()
		}
		return state, err
	case method == "desktop.quit":
		s.quit()
		return nil, nil
	case method == "desktop.update.get":
		return s.updater.snapshot()
	case method == "desktop.update.check":
		return s.updater.refresh(ctx)
	case method == "desktop.update.install":
		return s.updater.install(ctx, json.RawMessage(body))
	default:
		return nil, errors.New("桌面不支持此方法")
	}
}

func (s *Service) publicSettings(ctx context.Context, method string, body json.RawMessage) (any, error) {
	value, err := s.backend.Engine(ctx, method, body)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	return canonicalParams(fields, "provider", "codexModel", "codexEffort", "claudeModel", "claudeEffort", "fast", "apiProtocol", "apiBaseUrl", "apiModel", "apiEffort",
		"hasApiKey", "fallbackEnabled", "maxTitleLength")
}
