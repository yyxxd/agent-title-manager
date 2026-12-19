package desktop

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

type Observer struct {
	Name   string
	Select func(context.Context) (string, error)
	Run    func(context.Context, string) error
}

func RunObservers(ctx context.Context, changes func() <-chan struct{}, observers ...Observer) {
	var workers sync.WaitGroup
	for _, observer := range observers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			runObserver(ctx, changes, observer)
		}()
	}
	workers.Wait()
}

func runObserver(ctx context.Context, changes func() <-chan struct{}, observer Observer) {
	var failedKey string
	var retryAt, started time.Time
	failures := 0
	var key string
	var stop context.CancelFunc
	var done <-chan error
	cancelAndWait := func() {
		if stop != nil {
			stop()
			<-done
			stop, done, key = nil, nil, ""
		}
	}
	defer cancelAndWait()
	for ctx.Err() == nil {
		changed := changes()
		next, err := observer.Select(ctx)
		if err != nil {
			logObserverFailure(observerFailure(err))
			next = ""
		}
		if failedKey != next {
			failedKey, failures, retryAt = "", 0, time.Time{}
		}
		wait := 30 * time.Second
		if next != "" && next == failedKey && time.Until(retryAt) > 0 {
			wait = time.Until(retryAt)
			next = ""
		}
		if next != key {
			cancelAndWait()
			if next != "" && ctx.Err() == nil {
				child, cancel := context.WithCancel(ctx)
				result := make(chan error, 1)
				key, stop, done = next, cancel, result
				started = time.Now()
				go func() { result <- observer.Run(child, next) }()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-time.After(wait):
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				logObserverFailure(observerFailure(err))
			}
			stop()
			failedKey = key
			if time.Since(started) > time.Minute {
				failures = 0
			}
			delay, nextFailures := observerRetry(err, failures)
			failures = nextFailures
			retryAt = time.Now().Add(delay)
			stop, done, key = nil, nil, ""
		}
	}
}

func observerRetry(err error, failures int) (time.Duration, int) {
	if errors.Is(err, orcasync.ErrUnverifiedOrcaPeer) {
		return (3 * time.Second) << failures, min(failures+1, 5)
	}
	return 3 * time.Second, failures
}

type observerFailureKind uint8

const (
	observerError observerFailureKind = iota
	observerOrcaEntrypointUnsupported
	observerOrcaPeerUnverified
	observerRelease
	observerCapability
	observerTimeout
	observerCanceled
	observerPermissionDenied
	observerNotFound
	observerUnavailable
)

func observerFailure(err error) observerFailureKind {
	switch {
	case errors.Is(err, orcasync.ErrOrcaRelease):
		return observerRelease
	case errors.Is(err, orcasync.ErrOrcaCapability):
		return observerCapability
	case errors.Is(err, orcasync.ErrUnsupportedOrcaEntrypoint):
		return observerOrcaEntrypointUnsupported
	case errors.Is(err, orcasync.ErrUnverifiedOrcaPeer):
		return observerOrcaPeerUnverified
	case errors.Is(err, context.DeadlineExceeded):
		return observerTimeout
	case errors.Is(err, context.Canceled):
		return observerCanceled
	case errors.Is(err, fs.ErrPermission):
		return observerPermissionDenied
	case errors.Is(err, fs.ErrNotExist):
		return observerNotFound
	case errors.Is(err, orcasync.ErrUnavailable):
		return observerUnavailable
	default:
		return observerError
	}
}

func logObserverFailure(kind observerFailureKind) {
	switch kind {
	case observerRelease:
		log.Print("Observer failed: orca_release_unsupported")
	case observerCapability:
		log.Print("Observer failed: orca_capability_missing")
	case observerOrcaEntrypointUnsupported:
		log.Print("Observer failed: orca_entrypoint_unsupported")
	case observerOrcaPeerUnverified:
		log.Print("Observer failed: orca_peer_unverified")
	case observerTimeout:
		log.Print("Observer failed: timeout")
	case observerCanceled:
		log.Print("Observer failed: canceled")
	case observerPermissionDenied:
		log.Print("Observer failed: permission_denied")
	case observerNotFound:
		log.Print("Observer failed: not_found")
	case observerUnavailable:
		log.Print("Observer failed: unavailable")
	default:
		log.Print("Observer failed: observer_error")
	}
}
