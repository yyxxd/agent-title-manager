package engine

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
)

var buildVersion atomic.Value

// SetBuildVersion 记录应用版本，用于统一上游 API 请求的 User-Agent。
func SetBuildVersion(version string) { buildVersion.Store(version) }

// upstreamUserAgent 返回统一的上游请求标识，版本缺失时回退 dev。
func upstreamUserAgent() string {
	version := "dev"
	if current, ok := buildVersion.Load().(string); ok {
		if normalized := strings.TrimPrefix(strings.TrimSpace(current), "v"); normalized != "" {
			version = normalized
		}
	}
	return "ATM/" + version
}

func newUpstreamRequest(ctx context.Context, method, endpoint string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", upstreamUserAgent())
	return req, nil
}
