package cloudflareip

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"go.uber.org/zap"
)

func TestUnmarshalCaddyfile(t *testing.T) {
	for _, tc := range []struct {
		name      string
		caddyfile string
		valid     bool
		want      Source
	}{
		{"defaults", "cloudflare", true, Source{}},
		{"interval and timeout", "cloudflare {\n interval 12h\n timeout 15s\n}", true,
			Source{Interval: caddy.Duration(12 * time.Hour), Timeout: caddy.Duration(15 * time.Second)}},
		{"days", "cloudflare {\n interval 1d\n}", true, Source{Interval: caddy.Duration(24 * time.Hour)}},
		{"private ranges", "cloudflare private_ranges", true, Source{Ranges: privateRanges}},
		{"ranges and options", "cloudflare 203.0.113.0/24 private_ranges {\n interval 2h\n}", true,
			Source{Interval: caddy.Duration(2 * time.Hour), Ranges: append([]string{"203.0.113.0/24"}, privateRanges...)}},
		{"missing value", "cloudflare {\n interval\n}", false, Source{}},
		{"two values", "cloudflare {\n interval 1h 2h\n}", false, Source{}},
		{"invalid duration", "cloudflare {\n interval nope\n}", false, Source{}},
		{"unknown option", "cloudflare {\n url https://evil.example\n}", false, Source{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Source
			err := s.UnmarshalCaddyfile(caddyfile.NewTestDispenser(tc.caddyfile))
			if (err == nil) != tc.valid {
				t.Errorf("err = %v", err)
			} else if tc.valid && !reflect.DeepEqual(s, tc.want) {
				t.Errorf("got %+v, want %+v", s, tc.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name              string
		interval, timeout time.Duration
		valid             bool
	}{
		{"defaults", time.Hour, 30 * time.Second, true},
		{"at minimums", time.Minute, time.Minute, true},
		{"interval below 1m", 59 * time.Second, time.Second, false},
		{"negative interval", -time.Hour, time.Second, false},
		{"negative timeout", time.Hour, -time.Second, false},
		{"timeout above 5m", time.Hour, 6 * time.Minute, false},
		{"timeout exceeds interval", 2 * time.Minute, 3 * time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Source{Interval: caddy.Duration(tc.interval), Timeout: caddy.Duration(tc.timeout)}
			if err := s.Validate(); (err == nil) != tc.valid {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestProvisionAppliesDefaultsAndServesFallback(t *testing.T) {
	withoutNetwork(t)
	s := provision(t, Source{})

	if time.Duration(s.Interval) != defaultInterval || time.Duration(s.Timeout) != defaultTimeout {
		t.Errorf("defaults not applied: %v, %v", s.Interval, s.Timeout)
	}
	if len(s.GetIPRanges(nil)) == 0 {
		t.Error("no ranges before the first fetch")
	}
}

func TestExtraRangesAreTrustedAlongsideCloudflare(t *testing.T) {
	withoutNetwork(t)
	cloudflare := *cloudflareRanges.Load()
	s := provision(t, Source{Ranges: privateRanges})

	got := s.GetIPRanges(nil)
	for _, want := range []string{"10.0.0.0/8", "127.0.0.0/8", "::1/128"} {
		if !slices.Contains(got, netip.MustParsePrefix(want)) {
			t.Errorf("%s missing from %v", want, got)
		}
	}
	if len(got) != len(cloudflare)+len(privateRanges) || !slices.Equal(got[:len(cloudflare)], cloudflare) {
		t.Errorf("Cloudflare ranges not kept: %v", got)
	}
}

func TestSourcesDoNotShareCombinedRanges(t *testing.T) {
	withoutNetwork(t)
	saved := cloudflareRanges.Load()
	t.Cleanup(func() { cloudflareRanges.Store(saved) })
	withSpareCapacity := slices.Grow(slices.Clone(*saved), 8)
	cloudflareRanges.Store(&withSpareCapacity)

	lan := provision(t, Source{Ranges: []string{"10.0.0.0/8"}})
	home := provision(t, Source{Ranges: []string{"192.168.0.0/16"}})
	lanRanges := lan.GetIPRanges(nil)
	home.GetIPRanges(nil)

	if last := lanRanges[len(lanRanges)-1]; last != netip.MustParsePrefix("10.0.0.0/8") {
		t.Errorf("another source's ranges overwrote this one's: ends with %s", last)
	}
}

func TestCombinedRangesFollowCloudflareUpdates(t *testing.T) {
	withoutNetwork(t)
	saved := cloudflareRanges.Load()
	t.Cleanup(func() { cloudflareRanges.Store(saved) })

	lan := provision(t, Source{Ranges: []string{"10.0.0.0/8"}})
	first := lan.GetIPRanges(nil)
	if again := lan.GetIPRanges(nil); &again[0] != &first[0] {
		t.Error("combined ranges rebuilt although Cloudflare's did not change")
	}

	updated := []netip.Prefix{netip.MustParsePrefix("198.41.128.0/17")}
	cloudflareRanges.Store(&updated)
	want := []netip.Prefix{updated[0], netip.MustParsePrefix("10.0.0.0/8")}
	if got := lan.GetIPRanges(nil); !slices.Equal(got, want) {
		t.Errorf("got %v after a Cloudflare update, want %v", got, want)
	}
}

func TestNextRetryDelayDoublesUpToInterval(t *testing.T) {
	for _, tc := range []struct{ delay, want time.Duration }{
		{30 * time.Second, time.Minute},
		{20 * time.Minute, 40 * time.Minute},
		{40 * time.Minute, time.Hour},
		{time.Hour, time.Hour},
	} {
		if got := nextRetryDelay(tc.delay, time.Hour); got != tc.want {
			t.Errorf("nextRetryDelay(%v, 1h) = %v, want %v", tc.delay, got, tc.want)
		}
	}
}

func TestProvisionRejectsInvalidRanges(t *testing.T) {
	withoutNetwork(t)
	for _, expr := range []string{"10.0.0.0/33", "nope", "10.0.0.0/8/8", ""} {
		s := Source{Ranges: []string{expr}}
		if err := s.Provision(caddy.Context{Context: context.Background()}); err == nil {
			s.Cleanup()
			t.Errorf("accepted %q", expr)
		}
	}
}

func TestInstancesShareOneRefresherPerSchedule(t *testing.T) {
	withoutNetwork(t)
	first := provision(t, Source{})
	second := provision(t, Source{})
	other := provision(t, Source{Interval: caddy.Duration(2 * time.Hour)})

	if len(refreshers) != 2 || len(refreshers[first.schedule].loggers) != 2 {
		t.Fatalf("refreshers = %v", refreshers)
	}
	first.Cleanup()
	if users := len(refreshers[second.schedule].loggers); users != 1 {
		t.Errorf("users after one cleanup = %d", users)
	}
	second.Cleanup()
	other.Cleanup()
	if len(refreshers) != 0 {
		t.Errorf("refreshers left running: %v", refreshers)
	}
}

func TestRefresherLogsThroughActiveConfig(t *testing.T) {
	withoutNetwork(t)
	sched := schedule{interval: time.Hour, timeout: time.Second}
	running, reloaded := zap.NewNop(), zap.NewNop()
	acquireRefresher(sched, running)
	t.Cleanup(func() { releaseRefresher(sched, running) })

	acquireRefresher(sched, reloaded)
	if refreshers[sched].logger.Load() != reloaded {
		t.Error("refresher ignores the reloaded config's logger")
	}
	releaseRefresher(sched, reloaded)
	if refreshers[sched].logger.Load() != running {
		t.Error("refresher still logs through a config that failed to load")
	}
}

func TestRefreshKeepsLastGoodList(t *testing.T) {
	var serveMalicious atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		switch {
		case serveMalicious.Load():
			fmt.Fprintln(w, "0.0.0.0/0")
		case r.URL.Path == "/ips-v4":
			fmt.Fprintln(w, "104.16.0.0/13")
		default:
			fmt.Fprintln(w, "2606:4700::/32")
		}
	}))
	defer srv.Close()

	saved := cloudflareRanges.Load()
	t.Cleanup(func() { cloudflareRanges.Store(saved) })

	r := &refresher{schedule: schedule{timeout: 5 * time.Second}, client: clientFor(srv)}
	r.logger.Store(zap.NewNop())
	if err := r.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	good := *cloudflareRanges.Load()
	if len(good) != 2 {
		t.Fatalf("got %v", good)
	}

	serveMalicious.Store(true)
	if err := r.refresh(context.Background()); err == nil {
		t.Fatal("accepted 0.0.0.0/0")
	}
	if got := *cloudflareRanges.Load(); !slices.Equal(got, good) {
		t.Errorf("ranges changed after a rejected list: %v", got)
	}
}

func provision(t *testing.T, s Source) *Source {
	t.Helper()
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := s.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Cleanup() })
	return &s
}

func clientFor(srv *httptest.Server) *http.Client {
	client := srv.Client()
	toTestServer := client.Transport
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = srv.Listener.Addr().String()
		return toTestServer.RoundTrip(r)
	})
	return client
}

func withoutNetwork(t *testing.T) {
	t.Helper()
	saved := newClient
	t.Cleanup(func() { newClient = saved })
	newClient = func(time.Duration) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("network disabled in tests")
		})}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReturnedRangesHaveNoSpareCapacity(t *testing.T) {
	withoutNetwork(t)
	saved := cloudflareRanges.Load()
	t.Cleanup(func() { cloudflareRanges.Store(saved) })
	withSpareCapacity := slices.Grow(slices.Clone(*saved), 8)
	cloudflareRanges.Store(&withSpareCapacity)

	for _, s := range []*Source{provision(t, Source{}), provision(t, Source{Ranges: []string{"10.0.0.0/8"}})} {
		if got := s.GetIPRanges(nil); cap(got) != len(got) {
			t.Errorf("cap %d > len %d: appending callers could overwrite shared ranges", cap(got), len(got))
		}
	}
}
