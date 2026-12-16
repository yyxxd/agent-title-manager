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
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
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
		if next != key {
			cancelAndWait()
			if next != "" && ctx.Err() == nil {
				child, cancel := context.WithCancel(ctx)
				result := make(chan error, 1)
				key, stop, done = next, cancel, result
				go func() { result <- observer.Run(child, next) }()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				logObserverFailure(observerFailure(err))
			}
			stop()
			stop, done, key = nil, nil, ""
			select {
			case <-ctx.Done():
				return
			case <-changed:
			case <-ticker.C:
			}
		}
	}
}

type observerFailureKind uint8

const (
	observerError observerFailureKind = iota
	observerOrcaEntrypointUnsupported
	observerOrcaPeerUnverified
	observerTimeout
	observerCanceled
	observerPermissionDenied
	observerNotFound
	observerUnavailable
)

func observerFailure(err error) observerFailureKind {
	switch {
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
