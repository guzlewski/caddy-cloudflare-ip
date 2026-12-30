package cloudflareip

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

type download struct {
	ranges []netip.Prefix
	err    error
}

var (
	unchanged = download{ranges: ranges.Snapshot()}
	changed   = download{ranges: []netip.Prefix{netip.MustParsePrefix("198.41.128.0/17")}}
	failed    = download{err: errors.New("offline")}
)

// fakeDownloads returns its results in order, and the last one from then on. It records when each download started.
type fakeDownloads struct {
	results []download
	begin   time.Time
	starts  []time.Duration
}

func (f *fakeDownloads) fetch(context.Context) ([]netip.Prefix, error) {
	f.starts = append(f.starts, time.Since(f.begin))
	result := f.results[min(len(f.starts), len(f.results))-1]
	return result.ranges, result.err
}

// runFeed runs test on a fake clock, with a feed that nothing uses yet.
func runFeed(t *testing.T, results []download, test func(*testing.T, *feed, *fakeDownloads)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		downloads := &fakeDownloads{results: results, begin: time.Now()}
		test(t, newFeed(downloads.fetch), downloads)
	})
}

func sleep(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func newLogger() (*zap.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return zap.New(core), logs
}

// messages returns what was logged since the last call.
func messages(logs *observer.ObservedLogs) []string {
	var got []string
	for _, entry := range logs.TakeAll() {
		got = append(got, entry.Level.String()+": "+entry.Message)
	}
	return got
}

func TestFeedRefreshesEveryHourAndSoonerAfterAFailure(t *testing.T) {
	results := []download{unchanged, unchanged, failed, failed, failed, unchanged, failed, unchanged}
	runFeed(t, results, func(t *testing.T, f *feed, downloads *fakeDownloads) {
		logger := zap.NewNop()
		f.acquire(logger)
		defer f.release(logger)

		sleep(3*time.Hour + 5*time.Minute)

		want := []time.Duration{
			0, time.Hour, 2 * time.Hour,
			2*time.Hour + 30*time.Second, 2*time.Hour + 90*time.Second, 2*time.Hour + 210*time.Second,
			3*time.Hour + 210*time.Second, 3*time.Hour + 240*time.Second,
		}
		if !slices.Equal(downloads.starts, want) {
			t.Errorf("downloads started after %v, want %v", downloads.starts, want)
		}
	})
}

func TestFeedNeverWaitsLongerThanAnHourToRetry(t *testing.T) {
	runFeed(t, []download{failed}, func(t *testing.T, f *feed, downloads *fakeDownloads) {
		logger := zap.NewNop()
		f.acquire(logger)
		defer f.release(logger)

		sleep(24 * time.Hour)

		var waits []time.Duration
		for i := range len(downloads.starts) - 1 {
			waits = append(waits, downloads.starts[i+1]-downloads.starts[i])
		}
		want := []time.Duration{
			30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute,
			time.Hour, time.Hour,
		}
		if len(waits) < len(want) || !slices.Equal(waits[:len(want)], want) || slices.Max(waits) != time.Hour {
			t.Errorf("waited %v, want %v and then always an hour", waits, want)
		}
	})
}

func TestFeedLogsTheFirstSuccessRecoveriesChangesAndEveryFailure(t *testing.T) {
	results := []download{unchanged, unchanged, failed, failed, unchanged, changed, changed, failed, unchanged, unchanged}
	runFeed(t, results, func(t *testing.T, f *feed, _ *fakeDownloads) {
		logger, logs := newLogger()
		f.acquire(logger)
		defer f.release(logger)

		sleep(24 * time.Hour)

		want := []string{
			"info: Cloudflare IP ranges are up to date",
			"warn: keeping the last good Cloudflare IP ranges",
			"warn: keeping the last good Cloudflare IP ranges",
			"info: Cloudflare IP ranges are up to date",
			"info: Cloudflare IP ranges updated",
			"warn: keeping the last good Cloudflare IP ranges",
			"info: Cloudflare IP ranges updated",
		}
		if got := messages(logs); !slices.Equal(got, want) {
			t.Errorf("logged %q, want %q", got, want)
		}
	})
}

func TestFeedKeepsTheLastGoodRangesAfterAFailure(t *testing.T) {
	runFeed(t, []download{changed, failed}, func(t *testing.T, f *feed, downloads *fakeDownloads) {
		if got := *f.current.Load(); !slices.Equal(got, unchanged.ranges) {
			t.Errorf("before the first download: %v, want the snapshot", got)
		}
		logger := zap.NewNop()
		f.acquire(logger)
		defer f.release(logger)

		sleep(2 * time.Hour)

		if got := *f.current.Load(); len(downloads.starts) < 2 || !slices.Equal(got, changed.ranges) {
			t.Errorf("after %d downloads: %v, want %v", len(downloads.starts), got, changed.ranges)
		}
	})
}

func TestFeedGivesUpOnADownloadThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		downloads := 0
		f := newFeed(func(ctx context.Context) ([]netip.Prefix, error) {
			downloads++
			<-ctx.Done()
			return nil, ctx.Err()
		})
		logger, logs := newLogger()
		f.acquire(logger)

		sleep(30 * time.Second)
		if got := logs.FilterField(zap.Error(context.DeadlineExceeded)).Len(); got != 1 {
			t.Errorf("logged %d timeouts after 30 seconds, want 1", got)
		}
		sleep(30 * time.Second)
		if downloads != 2 {
			t.Errorf("%d downloads after a minute, want 2", downloads)
		}

		logs.TakeAll()
		f.release(logger)
		f.acquire(logger)
		synctest.Wait()
		f.release(logger)
		if got := messages(logs); got != nil {
			t.Errorf("a restart during a download logged %q, want nothing", got)
		}
	})
}

func TestAStoppedFeedDoesNotOverwriteNewerRanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		finishFirst, downloads := make(chan struct{}), 0
		f := newFeed(func(context.Context) ([]netip.Prefix, error) {
			if downloads++; downloads == 1 {
				<-finishFirst
				return []netip.Prefix{netip.MustParsePrefix("104.16.0.0/13")}, nil
			}
			return changed.ranges, nil
		})
		first, second := zap.NewNop(), zap.NewNop()
		f.acquire(first)
		synctest.Wait()
		f.release(first)
		f.acquire(second)
		defer f.release(second)
		synctest.Wait()

		close(finishFirst)
		synctest.Wait()

		if got := *f.current.Load(); downloads != 2 || !slices.Equal(got, changed.ranges) {
			t.Errorf("after %d downloads: %v, want %v", downloads, got, changed.ranges)
		}
	})
}

func TestAReloadDoesNotRestartTheFeed(t *testing.T) {
	runFeed(t, []download{unchanged}, func(t *testing.T, f *feed, downloads *fakeDownloads) {
		before, after := zap.NewNop(), zap.NewNop()
		f.acquire(before)
		sleep(10 * time.Minute)

		f.acquire(after)
		f.release(before)
		sleep(time.Hour)
		f.release(after)

		if want := []time.Duration{0, time.Hour}; !slices.Equal(downloads.starts, want) {
			t.Errorf("downloads started after %v, want %v", downloads.starts, want)
		}
	})
}

// Otherwise the messages would go to the logs of a config that was replaced, or that failed to load.
func TestFeedLogsThroughTheNewestConfigInUse(t *testing.T) {
	runFeed(t, []download{failed}, func(t *testing.T, f *feed, _ *fakeDownloads) {
		running, runningLogs := newLogger()
		broken, brokenLogs := newLogger()
		reloaded, reloadedLogs := newLogger()
		f.acquire(running)
		sleep(time.Second)

		f.acquire(broken)
		f.release(broken)
		sleep(30 * time.Second)
		if len(messages(runningLogs)) != 2 || len(messages(brokenLogs)) != 0 {
			t.Error("a failure after a failed reload isn't logged through the running config")
		}

		f.acquire(reloaded)
		sleep(time.Minute)
		if len(messages(runningLogs)) != 0 || len(messages(reloadedLogs)) != 1 {
			t.Error("a failure during a reload isn't logged through the new config")
		}
		f.release(running)
		sleep(2 * time.Minute)
		if len(messages(runningLogs)) != 0 || len(messages(reloadedLogs)) != 1 {
			t.Error("a failure after a reload isn't logged through the new config")
		}
		f.release(reloaded)
	})
}

func TestFeedKeepsRunningForASourceWithTheSameLogger(t *testing.T) {
	runFeed(t, []download{unchanged}, func(t *testing.T, f *feed, downloads *fakeDownloads) {
		logger := zap.NewNop()
		f.acquire(logger)
		f.acquire(logger)

		f.release(logger)
		sleep(time.Hour)
		f.release(logger)

		if len(downloads.starts) != 2 {
			t.Errorf("downloads started after %v, want 2 downloads", downloads.starts)
		}
	})
}

func TestFeedStopsWithItsLastSourceAndKeepsItsRangesForTheNext(t *testing.T) {
	runFeed(t, []download{changed, failed}, func(t *testing.T, f *feed, downloads *fakeDownloads) {
		first, second := zap.NewNop(), zap.NewNop()
		f.acquire(first)
		f.acquire(second)
		sleep(time.Second)

		f.release(first)
		f.release(second)
		sleep(24 * time.Hour)
		if len(downloads.starts) != 1 {
			t.Errorf("downloads started after %v, want none after the last source is gone", downloads.starts)
		}

		f.acquire(first)
		sleep(time.Second)
		f.release(first)
		if got := *f.current.Load(); len(downloads.starts) != 2 || !slices.Equal(got, changed.ranges) {
			t.Errorf("after a restart: %d downloads, ranges %v, want 2 and %v", len(downloads.starts), got, changed.ranges)
		}
	})
}
