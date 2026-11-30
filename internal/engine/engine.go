// Package engine implements the shared title RPC and its durable background work.
package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"
)

type Engine struct {
	db                  *sql.DB
	readDB              *sql.DB
	dir                 string
	lock                *os.File
	ctx                 context.Context
	cancel              context.CancelFunc
	wg                  sync.WaitGroup
	closeOnce           sync.Once
	closeErr            error
	modelWake, syncWake chan struct{}
	generate            func(context.Context, attemptRequest, func() error) modelResult
	catalog             func(context.Context, string) (subscriptionCatalog, error)
	catalogMu           sync.Mutex
	catalogSequence     uint64
	catalogSnapshots    map[string]subscriptionSnapshot
	syncer              func(context.Context, string, string, string) error
	isEnabled           func(context.Context, string) bool
	now                 func() time.Time
	activeMu            sync.Mutex
	activeModel         *activeModel
	changeMu            sync.RWMutex
	onChange            []func(ChangeEvent)
}

type ChangeEvent struct {
	Unread int    `json:"unread"`
	Reason string `json:"reason"`
	At     string `json:"at"`
}

// OnChange subscribes to committed state changes. Callbacks run asynchronously
// after the write transaction has committed and must not perform writes.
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
	e.changeMu.RLock()
	callbacks := append([]func(ChangeEvent){}, e.onChange...)
	e.changeMu.RUnlock()
	if len(callbacks) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var unread int
		_ = e.reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM events e WHERE "+recordUnread).Scan(&unread)
		event := ChangeEvent{Unread: unread, Reason: reason, At: e.now().UTC().Format(time.RFC3339Nano)}
		for _, callback := range callbacks {
			if callback != nil {
				callback(event)
			}
		}
	}()
}

// Open starts one durable worker per queue. dataDir belongs to a single running engine.
func Open(dataDir string, syncer func(context.Context, string, string, string) error, enabled ...func(context.Context, string) bool) (*Engine, error) {
	if dataDir == "" {
		return nil, errors.New("缺少数据目录")
	}
	if len(enabled) > 1 {
		return nil, errors.New("只能提供一个启用判断")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	lock, err := lockDirectory(filepath.Join(dataDir, "engine.lock"))
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "engine.sqlite3"))
	if err != nil {
		lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initialize(db); err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	readPath := filepath.ToSlash(filepath.Join(dataDir, "engine.sqlite3"))
	readDB, err := sql.Open("sqlite", "file:"+readPath+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2500)")
	if err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	readDB.SetMaxOpenConns(4)
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{db: db, readDB: readDB, dir: dataDir, lock: lock, ctx: ctx, cancel: cancel, now: time.Now,
		modelWake: make(chan struct{}, 1), syncWake: make(chan struct{}, 1), syncer: syncer,
		catalogSnapshots: loadCatalogCache(dataDir)}
	e.generate = e.runProvider
	e.catalog = e.subscriptionModels
	if len(enabled) == 1 {
		e.isEnabled = enabled[0]
	}
	e.wg.Add(1)
	go e.worker(e.modelWake, e.processModel)
	if syncer != nil {
		e.wg.Add(1)
		go e.worker(e.syncWake, e.processSync)
	}
	return e, nil
}

func (e *Engine) Close() error {
	e.closeOnce.Do(func() {
		e.cancel()
		e.wg.Wait()
		if e.db != nil {
			e.closeErr = errors.Join(e.closeErr, e.db.Close())
		}
		if e.lock != nil {
			e.closeErr = errors.Join(e.closeErr, e.lock.Close())
		}
		if e.readDB != nil {
			e.closeErr = errors.Join(e.closeErr, e.readDB.Close())
		}
	})
	return e.closeErr
}

func (e *Engine) worker(wake chan struct{}, process func() (bool, error)) {
	defer e.wg.Done()
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	for {
		for e.ctx.Err() == nil {
			worked, err := process()
			if err != nil && e.ctx.Err() == nil {
				log.Printf("标题队列无法推进: %v", err)
			}
			if err != nil || !worked {
				break
			}
		}
		select {
		case <-e.ctx.Done():
			return
		case <-wake:
		case <-poll.C:
		}
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

type accepted struct {
	Accepted        bool   `json:"accepted"`
	SyncStatus      string `json:"syncStatus,omitempty"`
	EventRevision   string `json:"-"`
	SessionRevision string `json:"-"`
}

// Handle dispatches RPC for the trusted host. Bridge callers must pass a separate allowlist.
func (e *Engine) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	value, err := e.handle(ctx, method, params)
	if err == nil {
		switch method {
		case "event.submit", "title.claim", "title.ack", "title.defer", "records.markRead", "records.open", "sync.retry", "sync.adopt", "records.releaseProtection":
			e.notifyChange(method)
		}
	}
	return value, err
}

func (e *Engine) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if len(params) > 128<<10 {
		return nil, errors.New("请求过大")
	}
	switch method {
	case "event.eligibility":
		return dispatch(params, func(p sessionRequest) (titleEligibility, error) { return e.titleEligibility(ctx, e.db, p) })
	case "event.submit":
		if err := requiredParams(params, "currentTitle", "turns"); err != nil {
			return nil, err
		}
		return dispatch(params, func(p submission) (accepted, error) { return e.submit(ctx, p) })
	case "title.claim":
		if err := requiredParams(params, "currentTitle"); err != nil {
			return nil, err
		}
		return dispatch(params, func(p claimRequest) (claimResponse, error) { return e.claim(ctx, p) })
	case "title.ack":
		return dispatch(params, func(p ackRequest) (accepted, error) { return e.ack(ctx, p) })
	case "title.defer":
		return dispatch(params, func(p deferredTitle) (accepted, error) { return e.deferTitle(ctx, p) })
	case "settings.get":
		return e.getSettings(ctx)
	case "settings.save":
		return dispatch(params, func(p settingsPatch) (Settings, error) { return e.saveSettings(ctx, p) })
	case "providers.test":
		return dispatch(params, func(p providerTest) (testResult, error) { return e.testProvider(ctx, p) })
	case "providers.models":
		return dispatch(params, func(p modelsRequest) (modelCatalog, error) { return e.listModels(ctx, p) })
	case "providers.subscriptionModels":
		return dispatch(params, func(p subscriptionRequest) (subscriptionCatalog, error) {
			return e.cachedSubscription(ctx, p.Provider, p.Refresh)
		})
	case "providers.endpoints":
		return dispatch(params, func(p endpointRequest) (apiEndpoints, error) { return e.previewEndpoints(ctx, p) })
	case "stats.daily":
		return dispatch(params, func(p dateRequest) (dailyStats, error) { return e.daily(ctx, p) })
	case "stats.range":
		return dispatch(params, func(p dateRangeRequest) (dailyStats, error) { return e.dateRange(ctx, p) })
	case "records.list", "records.open":
		return dispatch(params, func(p listRequest) (recordList, error) { return e.records(ctx, p, method == "records.open") })
	case "records.counts":
		return dispatch(params, func(p listRequest) (recordCounts, error) { return e.recordCounts(ctx, p) })
	case "records.markRead":
		return e.markRecordsRead(ctx)
	case "records.protectionTarget":
		return dispatch(params, func(p idRequest) (ProtectionTarget, error) { return e.protectionTarget(ctx, p) })
	case "records.releaseProtection":
		return dispatch(params, func(p protectionRelease) (accepted, error) { return e.releaseProtection(ctx, p) })
	case "sync.retry", "sync.adopt":
		return dispatch(params, func(p idRequest) (accepted, error) { return e.resync(ctx, p, method == "sync.adopt") })
	default:
		return nil, fmt.Errorf("未知方法 %q", method)
	}
}

func requiredParams(params json.RawMessage, names ...string) error {
	if !utf8.Valid(params) {
		return errors.New("参数必须使用 UTF-8")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return errors.New("参数必须为 JSON 对象")
	}
	for _, name := range names {
		value := fields[name]
		if len(value) == 0 || bytes.Equal(value, []byte("null")) {
			return fmt.Errorf("缺少必填字段 %s", name)
		}
	}
	return nil
}

func dispatch[P any, R any](params json.RawMessage, fn func(P) (R, error)) (R, error) {
	var p P
	var zero R
	if len(params) > 0 {
		if !utf8.Valid(params) || !bytes.HasPrefix(bytes.TrimSpace(params), []byte{'{'}) || json.Unmarshal(params, &p) != nil {
			return zero, errors.New("参数必须为 JSON 对象，且字段类型必须匹配")
		}
	}
	return fn(p)
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func readContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, 5*time.Second)
}

func (e *Engine) reader() *sql.DB {
	if e.readDB != nil {
		return e.readDB
	}
	return e.db
}

func transact[T any](ctx context.Context, db *sql.DB, fn func(*sql.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	result, err := fn(tx)
	if err != nil {
		return zero, err
	}
	return result, tx.Commit()
}
