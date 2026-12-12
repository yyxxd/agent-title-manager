package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	modelsDevURL          = "https://models.dev/api.json"
	reasoningCacheFile    = "api-reasoning-catalog.json"
	reasoningCacheVersion = 2
	reasoningCacheTTL     = 24 * time.Hour
	reasoningFetchTimeout = 15 * time.Second
	reasoningRetryDelay   = 5 * time.Minute
	reasoningMaxBody      = 16 << 20
)

type reasoningSnapshot struct {
	Version       int            `json:"version"`
	SourceVersion string         `json:"sourceVersion,omitempty"`
	FetchedAt     time.Time      `json:"fetchedAt"`
	Providers     reasoningIndex `json:"providers"`
}

type reasoningCatalogStatus struct {
	Source     string     `json:"source"`
	FetchedAt  *time.Time `json:"fetchedAt,omitempty"`
	Stale      bool       `json:"stale"`
	Refreshing bool       `json:"refreshing"`
}

type reasoningCatalogCache struct {
	mu         sync.Mutex
	load       sync.Once
	snapshot   reasoningSnapshot
	lookup     *reasoningLookup
	refreshing chan struct{}
	retryAfter time.Time
	closed     bool
	fetch      func(context.Context) (reasoningSnapshot, error)
}

func (e *Engine) reasoningLookup() *reasoningLookup {
	e.reasoningSnapshot()
	cache := &e.reasoningCatalog
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.lookup == nil {
		lookup := newReasoningLookup(cache.snapshot.Providers)
		cache.lookup = &lookup
	}
	return cache.lookup
}

func (e *Engine) reasoningSnapshot() (reasoningIndex, reasoningCatalogStatus) {
	cache := &e.reasoningCatalog
	cache.load.Do(func() {
		snapshot, err := readReasoningCache(e.dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Print("无法读取 API 思考强度目录缓存")
		}
		cache.mu.Lock()
		cache.snapshot = snapshot
		cache.mu.Unlock()
	})
	cache.mu.Lock()
	defer cache.mu.Unlock()
	status := reasoningCatalogStatus{Source: "builtin", Refreshing: cache.refreshing != nil}
	if len(cache.snapshot.Providers) > 0 {
		fetchedAt := cache.snapshot.FetchedAt
		status.Source, status.FetchedAt = "models.dev", &fetchedAt
		status.Stale = cache.snapshot.Version != reasoningCacheVersion || !e.now().Before(fetchedAt.Add(reasoningCacheTTL))
	}
	return cache.snapshot.Providers, status
}

func (e *Engine) catalogForQuery(ctx context.Context, refresh bool) (reasoningIndex, reasoningCatalogStatus) {
	index, status := e.reasoningSnapshot()
	done := e.startReasoningRefresh(refresh)
	if done == nil {
		return index, status
	}
	if refresh {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	return e.reasoningSnapshot()
}

func (e *Engine) startReasoningRefresh(force bool) <-chan struct{} {
	cache := &e.reasoningCatalog
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.closed || e.ctx.Err() != nil {
		return nil
	}
	if cache.refreshing != nil {
		return cache.refreshing
	}
	now := e.now()
	if !force && (now.Before(cache.retryAfter) ||
		cache.snapshot.Version == reasoningCacheVersion && now.Before(cache.snapshot.FetchedAt.Add(reasoningCacheTTL))) {
		return nil
	}
	done := make(chan struct{})
	cache.refreshing = done
	go e.refreshReasoningCatalog(done)
	return done
}

func (e *Engine) refreshReasoningCatalog(done chan struct{}) {
	cache := &e.reasoningCatalog
	ctx, cancel := context.WithTimeout(e.ctx, reasoningFetchTimeout)
	defer cancel()
	fetch := cache.fetch
	if fetch == nil {
		fetch = func(ctx context.Context) (reasoningSnapshot, error) { return fetchModelsDev(ctx, modelsDevURL) }
	}
	snapshot, err := fetch(ctx)
	if err == nil {
		snapshot.Version, snapshot.FetchedAt = reasoningCacheVersion, e.now().UTC()
		if err := writeReasoningCache(e.dir, snapshot); err != nil {
			log.Print("无法保存 API 思考强度目录缓存")
		}
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err == nil {
		cache.snapshot, cache.retryAfter = snapshot, time.Time{}
		cache.lookup = nil
	} else {
		cache.retryAfter = e.now().Add(reasoningRetryDelay)
	}
	cache.refreshing = nil
	close(done)
}

func (e *Engine) closeReasoningCatalog() {
	cache := &e.reasoningCatalog
	cache.mu.Lock()
	cache.closed = true
	done := cache.refreshing
	cache.mu.Unlock()
	if done != nil {
		<-done
	}
}

func fetchModelsDev(ctx context.Context, endpoint string) (reasoningSnapshot, error) {
	req, err := newUpstreamRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return reasoningSnapshot{}, err
	}
	res, err := apiClient.Do(req)
	if err != nil {
		return reasoningSnapshot{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return reasoningSnapshot{}, errors.New("models.dev 返回非成功状态")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, reasoningMaxBody+1))
	if err != nil || len(raw) > reasoningMaxBody {
		return reasoningSnapshot{}, errors.New("models.dev 响应无法完整读取")
	}
	index, err := trimModelsDev(raw)
	if err != nil || len(index) == 0 {
		return reasoningSnapshot{}, errors.New("models.dev 目录格式无效")
	}
	version := res.Header.Get("ETag")
	if version == "" {
		version = res.Header.Get("Last-Modified")
	}
	if !validString(version, 256) {
		version = ""
	}
	return reasoningSnapshot{Providers: index, SourceVersion: version}, nil
}

func readReasoningCache(dir string) (reasoningSnapshot, error) {
	file, err := os.Open(filepath.Join(dir, reasoningCacheFile))
	if err != nil {
		return reasoningSnapshot{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, reasoningMaxBody+1))
	var snapshot reasoningSnapshot
	if err != nil || len(raw) > reasoningMaxBody || json.Unmarshal(raw, &snapshot) != nil ||
		(snapshot.Version != 1 && snapshot.Version != reasoningCacheVersion) || snapshot.FetchedAt.IsZero() || len(snapshot.Providers) == 0 {
		return reasoningSnapshot{}, errors.New("API 思考强度目录缓存无效")
	}
	return snapshot, nil
}

func writeReasoningCache(dir string, snapshot reasoningSnapshot) error {
	temp, err := os.CreateTemp(dir, "api-reasoning-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	encodeErr := json.NewEncoder(temp).Encode(snapshot)
	if err := errors.Join(encodeErr, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), filepath.Join(dir, reasoningCacheFile))
}

type reasoningRequest struct {
	endpointRequest
	Refresh bool    `json:"refresh"`
	APIKey  *string `json:"apiKey"`
}

type reasoningResponse struct {
	Reasoning ReasoningCapability    `json:"reasoning"`
	Catalog   reasoningCatalogStatus `json:"catalog"`
}

func (e *Engine) modelReasoning(ctx context.Context, p reasoningRequest) (reasoningResponse, error) {
	if err := validateAPIProtocol(p.APIProtocol); err != nil {
		return reasoningResponse{}, err
	}
	// 草稿可以没有地址，但不把无效地址当作中转站匹配。
	if p.APIBaseURL != "" {
		if _, err := parseAPIBase(p.APIBaseURL); err != nil {
			return reasoningResponse{}, err
		}
	}
	if !validString(p.APIModel, 256) {
		return reasoningResponse{}, errors.New("模型名称格式无效")
	}
	_, status := e.catalogForQuery(ctx, p.Refresh)
	saved, secret, err := loadSettings(ctx, e.reader())
	if err != nil {
		return reasoningResponse{}, err
	}
	s := saved
	s.APIProtocol, s.APIBaseURL, s.APIModel = p.APIProtocol, p.APIBaseURL, p.APIModel
	s.apiLegacy = saved.useLegacy(s.APIProtocol, s.APIBaseURL)
	s.setLiveDraft(saved, p.APIKey != nil)
	secret, err = draftAPIKey(saved, s.APIBaseURL, secret, p.APIKey)
	if err != nil {
		return reasoningResponse{}, err
	}
	key, err := credential(secret, true)
	defer clear(key)
	var live liveReasoning
	if err == nil {
		live = e.reasoningForProfile(s, key)
	}
	return reasoningResponse{e.reasoningLookup().resolveLive(p.APIProtocol, p.APIBaseURL, p.APIModel, live), status}, nil
}
