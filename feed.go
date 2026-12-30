package cloudflareip

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

const (
	refreshInterval = time.Hour
	refreshTimeout  = 30 * time.Second // for both lists together
	firstRetryDelay = 30 * time.Second // doubles with each failure in a row, up to refreshInterval
)

// feed keeps Cloudflare's ranges up to date while a source uses it. All sources share one, so a config reload neither
// downloads the lists again nor goes back to the snapshot.
type feed struct {
	fetch   func(context.Context) ([]netip.Prefix, error)
	current atomic.Pointer[[]netip.Prefix] // never nil

	mu      sync.Mutex
	loggers []*zap.Logger // one for each source, the newest last
	stop    context.CancelFunc
}

func newFeed(fetch func(context.Context) ([]netip.Prefix, error)) *feed {
	f := &feed{fetch: fetch}
	snapshot := slices.Clip(ranges.Snapshot())
	f.current.Store(&snapshot)
	return f
}

// acquire starts the feed for its first source.
func (f *feed) acquire(logger *zap.Logger) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loggers = append(f.loggers, logger)
	if len(f.loggers) == 1 {
		ctx, stop := context.WithCancel(context.Background())
		f.stop = stop
		go f.run(ctx)
	}
}

// release stops the feed after its last source.
func (f *feed) release(logger *zap.Logger) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if i := slices.Index(f.loggers, logger); i >= 0 {
		f.loggers = slices.Delete(f.loggers, i, i+1)
	}
	if len(f.loggers) == 0 {
		f.stop()
	}
}

// logger is the newest source's, so that the messages follow a reload to the new config's logs. caddy.Log would also
// follow one that fails.
func (f *feed) logger() *zap.Logger {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.loggers) == 0 { // stopped while run was about to log
		return zap.NewNop()
	}
	return f.loggers[len(f.loggers)-1]
}

func (f *feed) run(ctx context.Context) {
	succeeded, retryDelay := false, firstRetryDelay
	for {
		updated, err := f.refresh(ctx)
		if err != nil && ctx.Err() != nil {
			return
		}

		delay := refreshInterval
		switch {
		case err != nil:
			delay, retryDelay = retryDelay, min(2*retryDelay, refreshInterval)
			f.logger().Warn("keeping the last good Cloudflare IP ranges", zap.Error(err), zap.Duration("retry_in", delay))
		case updated:
			f.logger().Info("Cloudflare IP ranges updated", zap.Stringers("ranges", *f.current.Load()))
		case !succeeded:
			f.logger().Info("Cloudflare IP ranges are up to date")
		}
		if succeeded = err == nil; succeeded {
			retryDelay = firstRetryDelay
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// refresh replaces the ranges only if they changed, so that sources can tell by the pointer.
func (f *feed) refresh(ctx context.Context) (updated bool, err error) {
	fetchCtx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	latest, err := f.fetch(fetchCtx)
	if err != nil {
		return false, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil { // the feed was stopped, and may have been started again and have newer ranges
		return false, ctx.Err()
	}
	if slices.Equal(latest, *f.current.Load()) {
		return false, nil
	}
	latest = slices.Clip(latest)
	f.current.Store(&latest)
	return true, nil
}
