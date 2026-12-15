package engine

import (
	"context"
	"encoding/json"
	"errors"
)

func (e *Engine) handleSessionRegistry(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "session.observe":
		return dispatch(params, func(p sourceObservation) (accepted, error) { return e.observePluginSession(ctx, p) })
	case "records.sessions.list":
		return dispatch(params, func(p registryListRequest) (registryList, error) { return e.registryRecords(ctx, p) })
	case "records.sessions.detail":
		return dispatch(params, func(p struct {
			SessionKey string `json:"sessionKey"`
		}) (registryDetail, error) {
			return e.registrySessionDetail(ctx, p.SessionKey)
		})
	case "records.sources.health":
		return e.sessionSourcesHealth(ctx)
	case "records.reconcile":
		return dispatch(params, func(p reconcileRequest) (SessionReconcile, error) { return e.requestSessionReconcile(ctx, p) })
	case "records.reconcile.status":
		return dispatch(params, func(p reconcileRequest) (SessionReconcile, error) { return e.sessionReconcileStatus(ctx, p) })
	default:
		return nil, errors.New("会话登记方法无效")
	}
}
