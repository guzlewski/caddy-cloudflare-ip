package cloudflareip

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/guzlewski/caddy-cloudflare-ip/src/internal/ranges"
)

const firstRetryDelay = 30 * time.Second

type schedule struct {
	interval, timeout time.Duration
}

type refresher struct {
	schedule
	client  *http.Client
	logger  atomic.Pointer[zap.Logger]
	loggers []*zap.Logger
	stop    context.CancelFunc
}

var (
	newClient    = ranges.NewClient
	refreshersMu sync.Mutex
	refreshers   = map[schedule]*refresher{}
)

func acquireRefresher(sched schedule, logger *zap.Logger) {
	refreshersMu.Lock()
	defer refreshersMu.Unlock()

	if r, running := refreshers[sched]; running {
		r.addLogger(logger)
		return
	}
	refreshers[sched] = startRefresher(sched, logger)
}

func startRefresher(sched schedule, logger *zap.Logger) *refresher {
	ctx, stop := context.WithCancel(context.Background())
	r := &refresher{schedule: sched, client: newClient(sched.timeout), stop: stop}
	r.addLogger(logger)
	go r.run(ctx)
	return r
}

func releaseRefresher(sched schedule, logger *zap.Logger) {
	refreshersMu.Lock()
	defer refreshersMu.Unlock()

	r, running := refreshers[sched]
	if !running {
		return
	}
	r.removeLogger(logger)
	if r.unused() {
		r.stop()
		delete(refreshers, sched)
	}
}

func (r *refresher) addLogger(logger *zap.Logger) {
	r.loggers = append(r.loggers, logger)
	r.logger.Store(logger)
}

func (r *refresher) removeLogger(logger *zap.Logger) {
	if i := slices.Index(r.loggers, logger); i >= 0 {
		r.loggers = slices.Delete(r.loggers, i, i+1)
	}
	if len(r.loggers) > 0 {
		r.logger.Store(r.loggers[len(r.loggers)-1])
	}
}

func (r *refresher) unused() bool {
	return len(r.loggers) == 0
}

func (r *refresher) run(ctx context.Context) {
	retryDelay := firstRetryDelay
	for {
		delay := r.interval
		err := r.refresh(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			retryDelay = firstRetryDelay
		default:
			r.logger.Load().Warn("keeping previous Cloudflare IP ranges", zap.Error(err))
			delay, retryDelay = retryDelay, nextRetryDelay(retryDelay, r.interval)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func nextRetryDelay(delay, interval time.Duration) time.Duration {
	return min(2*delay, interval)
}

func (r *refresher) refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	prefixes, err := ranges.FetchAll(ctx, r.client)
	if err != nil {
		return err
	}
	if previous := cloudflareRanges.Swap(&prefixes); !slices.Equal(*previous, prefixes) {
		r.logger.Load().Info("Cloudflare IP ranges updated", zap.Stringers("ranges", prefixes))
	}
	return nil
}
