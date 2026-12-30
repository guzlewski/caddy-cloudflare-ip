package cloudflareip

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
)

// An empty want means no error is expected.
func errorContains(err error, want string) bool {
	if want == "" {
		return err == nil
	}
	return err != nil && strings.Contains(err.Error(), want)
}

// idleFeed never gets a list, so it keeps the snapshot.
func idleFeed() *feed {
	return newFeed(func(ctx context.Context) ([]netip.Prefix, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
}

func newContext(t *testing.T) caddy.Context {
	t.Helper()
	ctx, cancel := caddy.NewContext(caddy.Context{Context: t.Context()})
	t.Cleanup(cancel)
	return ctx
}

func provision(t *testing.T, f *feed, extra ...string) *Source {
	t.Helper()
	s := &Source{Ranges: extra, feed: f}
	if err := s.Provision(newContext(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Cleanup() })
	return s
}

func TestUnmarshalCaddyfile(t *testing.T) {
	for _, tt := range []struct {
		name      string
		caddyfile string
		want      []string
		wantErr   string
	}{
		{"nothing else", "cloudflare", nil, ""},
		{"private ranges", "cloudflare private_ranges", privateRanges, ""},
		{"in the given order", "cloudflare 203.0.113.0/24 private_ranges 198.51.100.7",
			slices.Concat([]string{"203.0.113.0/24"}, privateRanges, []string{"198.51.100.7"}), ""},
		{"an empty block", "cloudflare {\n}", nil, ""},
		{"an unknown option", "cloudflare {\n interval 12h\n}", nil, `unrecognized option "interval"`},
		{"an option after ranges", "cloudflare private_ranges {\n timeout 15s\n}", nil, `unrecognized option "timeout"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var s Source

			err := s.UnmarshalCaddyfile(caddyfile.NewTestDispenser(tt.caddyfile))

			if !errorContains(err, tt.wantErr) {
				t.Errorf("error %v, want %q", err, tt.wantErr)
			}
			if err == nil && !slices.Equal(s.Ranges, tt.want) {
				t.Errorf("ranges %q, want %q", s.Ranges, tt.want)
			}
		})
	}
}

func TestSourceServesTheSnapshotBeforeTheFirstDownload(t *testing.T) {
	s := provision(t, idleFeed())

	if got := s.GetIPRanges(nil); !slices.Equal(got, unchanged.ranges) {
		t.Errorf("ranges %v, want the snapshot", got)
	}
}

func TestSourceTrustsItsOwnRangesAlongsideCloudflares(t *testing.T) {
	s := provision(t, idleFeed(), "10.1.2.3/8", "198.51.100.7", "::1")

	got := s.GetIPRanges(nil)

	want := slices.Concat(unchanged.ranges, []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("198.51.100.7/32"), netip.MustParsePrefix("::1/128"),
	})
	if !slices.Equal(got, want) {
		t.Errorf("ranges %v, want %v", got, want)
	}
}

func TestSourceFollowsUpdatesOfCloudflaresRanges(t *testing.T) {
	f := idleFeed()
	s := provision(t, f, "10.0.0.0/8")
	before := s.GetIPRanges(nil)
	if again := s.GetIPRanges(nil); &again[0] != &before[0] {
		t.Error("the ranges were combined again, although nothing changed")
	}

	f.current.Store(&changed.ranges)

	want := append(slices.Clone(changed.ranges), netip.MustParsePrefix("10.0.0.0/8"))
	if got := s.GetIPRanges(nil); !slices.Equal(got, want) {
		t.Errorf("ranges %v after an update, want %v", got, want)
	}
}

// Only the race detector can see whether this is safe.
func TestRequestsCanReadTheRangesDuringAnUpdate(t *testing.T) {
	f := idleFeed()
	s := provision(t, f, "10.0.0.0/8")
	own := netip.MustParsePrefix("10.0.0.0/8")

	var requests sync.WaitGroup
	for range 8 {
		requests.Go(func() {
			for range 100 {
				if !slices.Contains(s.GetIPRanges(nil), own) {
					t.Error("the source's own range is missing")
				}
			}
		})
	}
	for range 100 {
		updated := slices.Clone(*f.current.Load())
		f.current.Store(&updated)
	}
	requests.Wait()
}

func TestCallersCannotOverwriteTheRangesByAppending(t *testing.T) {
	f := newFeed(func(context.Context) ([]netip.Prefix, error) {
		return slices.Grow(slices.Clone(changed.ranges), 8), nil
	})
	if _, err := f.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}

	for n := range 20 { // whether Go allocates room for more depends on the number of ranges
		s := provision(t, f, slices.Repeat([]string{"10.0.0.0/8"}, n)...)
		if got := s.GetIPRanges(nil); cap(got) != len(got) {
			t.Errorf("%d ranges have room for %d more", len(got), cap(got)-len(got))
		}
	}
}

func TestCallersCannotOverwriteTheSnapshotByAppending(t *testing.T) {
	s := provision(t, idleFeed())

	if got := s.GetIPRanges(nil); cap(got) != len(got) {
		t.Errorf("%d ranges have room for %d more", len(got), cap(got)-len(got))
	}
}

// Caddy also cleans up after a Provision that fails.
func TestAnInvalidRangeFailsToLoadAndLeavesTheRunningConfigAlone(t *testing.T) {
	f := idleFeed()
	running := provision(t, f)

	for _, invalid := range []string{"10.0.0.0/33", "10.0.0.0/8/8", "private_ranges", ""} {
		s := &Source{Ranges: []string{"10.0.0.0/8", invalid}, feed: f}

		err := s.Provision(newContext(t))
		cleanupErr := s.Cleanup()

		if !errorContains(err, `invalid range "`+invalid+`"`) || cleanupErr != nil {
			t.Errorf("%q: error %v, cleanup error %v", invalid, err, cleanupErr)
		}
	}
	if len(f.loggers) != 1 || f.loggers[0] != running.logger {
		t.Errorf("%d sources use the feed, want only the running one", len(f.loggers))
	}
}

func TestAnInvalidFirstConfigFailsWithoutStartingTheFeed(t *testing.T) {
	s := &Source{Ranges: []string{"invalid"}, feed: idleFeed()}

	err := s.Provision(newContext(t))
	cleanupErr := s.Cleanup()

	if err == nil || cleanupErr != nil || s.feed.stop != nil {
		t.Errorf("error %v, cleanup error %v, feed started: %v", err, cleanupErr, s.feed.stop != nil)
	}
}

func TestCleanupLeavesTheFeedToOtherSources(t *testing.T) {
	f := idleFeed()
	first, second := provision(t, f), provision(t, f)

	err := first.Cleanup()

	if err != nil || len(f.loggers) != 1 || f.loggers[0] != second.logger {
		t.Errorf("error %v, %d sources use the feed, want only the second", err, len(f.loggers))
	}
}

type redirect struct{}

func (redirect) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		Status:     "301 Moved Permanently",
		StatusCode: http.StatusMovedPermanently,
		Header:     http.Header{"Location": {"http://example.com"}},
		Body:       http.NoBody,
		Request:    r,
	}, nil
}

// http.DefaultClient would follow the redirect.
func TestTheSharedFeedUsesTheClientForDownloads(t *testing.T) {
	transport := client.Transport
	t.Cleanup(func() { client.Transport = transport })
	client.Transport = redirect{}

	if _, err := sharedFeed.fetch(t.Context()); !errorContains(err, `unexpected status "301 Moved Permanently"`) {
		t.Errorf("error %v", err)
	}
}

func TestTheSharedFeedCanStopItsDownloads(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := sharedFeed.fetch(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want %v", err, context.Canceled)
	}
}

func TestAllSourcesOfCaddyShareOneFeed(t *testing.T) {
	first, second := new(Source).CaddyModule().New().(*Source), new(Source).CaddyModule().New().(*Source)

	if first == second || first.feed == nil || first.feed != second.feed {
		t.Errorf("sources %p and %p use the feeds %p and %p, want one feed", first, second, first.feed, second.feed)
	}
}
