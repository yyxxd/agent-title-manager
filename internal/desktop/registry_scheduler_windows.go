package desktop

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type RegistrySource struct {
	Identity  engine.SessionSource
	Enabled   func(context.Context) (bool, error)
	ReadPage  func(context.Context, engine.SourceCoverage) ([]engine.SessionSighting, string, error)
	AfterPage func(context.Context, engine.SourceCoverage)
}

func RunRegistrySources(ctx context.Context, core *engine.Engine, sources []RegistrySource) {
	var group sync.WaitGroup
	for _, source := range sources {
		group.Go(func() { runRegistrySource(ctx, core, source) })
	}
	group.Wait()
}

func runRegistrySource(ctx context.Context, core *engine.Engine, source RegistrySource) {
	wake := make(chan struct{}, 1)
	remove := core.OnChange(func(event engine.ChangeEvent) {
		if event.Reason == "session.sighted" || event.Reason == "records.reconcile" || (event.Reason == "records.evidence" && event.Source == source.Identity) {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	defer remove()
	wait := time.Duration(0)
	failures := 0
	var active engine.SessionReconcile
	backlog := false
	for ctx.Err() == nil {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		wait = 60 * time.Second
		enabled, err := source.Enabled(ctx)
		if err == nil && !enabled {
			_ = core.DisableSessionSource(ctx, source.Identity)
			if active.RequestID == "" {
				active, _ = core.ClaimSessionReconcile(ctx, source.Identity)
			}
			if active.RequestID != "" {
				_ = core.FinishSessionReconcile(ctx, source.Identity, active.RequestID, "source_unavailable")
				active = engine.SessionReconcile{}
			}
			continue
		}
		page, checkpointErr := core.SessionSourceCheckpoint(ctx, source.Identity)
		if checkpointErr != nil {
			continue
		}
		if active.RequestID == "" {
			active, _ = core.ClaimSessionReconcile(ctx, source.Identity)
		}
		if err == nil {
			var items []engine.SessionSighting
			var next string
			scan, cancel := context.WithTimeout(ctx, 12*time.Second)
			items, next, err = source.ReadPage(scan, page)
			cancel()
			if err == nil {
				page.Checkpoint, page.Finished = next, next == ""
				err = core.ObserveSessions(ctx, source.Identity, items, &page)
				if err == nil {
					failures = 0
					if source.AfterPage != nil {
						if core.RunRecoveryPage(ctx, source.Identity, items, page, source.AfterPage) {
							backlog = true
						}
						if page.Finished {
							wait = core.RegistryRecoveryWait(ctx, source.Identity, wait)
							if backlog {
								wait = min(wait, time.Second)
								backlog = false
							}
						}
					}
					if !page.Finished {
						wait = 100 * time.Millisecond
						continue
					}
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		reason := registrySourceError(err)
		if reason != "" {
			failures = min(failures+1, 5)
			wait = time.Duration(1<<failures) * time.Second
			_ = core.ReportSessionSourceFailure(ctx, source.Identity, page.Version, reason, time.Now().Add(wait).UnixMilli())
		}
		if active.RequestID != "" {
			_ = core.FinishSessionReconcile(ctx, source.Identity, active.RequestID, reason)
			active = engine.SessionReconcile{}
		}
	}
}

func registrySourceError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, engine.ErrRegistrationStale):
		return "timeout"
	default:
		return "source_unavailable"
	}
}
