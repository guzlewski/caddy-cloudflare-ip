package cloudflareip

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		name              string
		caddyfile         string
		valid             bool
		interval, timeout time.Duration
	}{
		{"defaults", "cloudflare", true, 0, 0},
		{"interval and timeout", "cloudflare {\n interval 12h\n timeout 15s\n}", true, 12 * time.Hour, 15 * time.Second},
		{"days", "cloudflare {\n interval 1d\n}", true, 24 * time.Hour, 0},
		{"extra argument", "cloudflare extra", false, 0, 0},
		{"missing value", "cloudflare {\n interval\n}", false, 0, 0},
		{"two values", "cloudflare {\n interval 1h 2h\n}", false, 0, 0},
		{"invalid duration", "cloudflare {\n interval nope\n}", false, 0, 0},
		{"unknown option", "cloudflare {\n url https://evil.example\n}", false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m Source
			err := m.UnmarshalCaddyfile(caddyfile.NewTestDispenser(tc.caddyfile))
			if (err == nil) != tc.valid {
				t.Errorf("err = %v", err)
			} else if tc.valid && (time.Duration(m.Interval) != tc.interval || time.Duration(m.Timeout) != tc.timeout) {
				t.Errorf("interval = %v, timeout = %v", m.Interval, m.Timeout)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		interval, timeout time.Duration
		valid             bool
	}{
		{time.Hour, 30 * time.Second, true},
		{time.Minute, time.Minute, true},
		{59 * time.Second, time.Second, false},
		{-time.Hour, time.Second, false},
		{time.Hour, -time.Second, false},
		{time.Hour, 6 * time.Minute, false},
		{2 * time.Minute, 3 * time.Minute, false},
	} {
		t.Run(fmt.Sprintf("interval %v timeout %v", tc.interval, tc.timeout), func(t *testing.T) {
			m := Source{Interval: caddy.Duration(tc.interval), Timeout: caddy.Duration(tc.timeout)}
			if err := m.Validate(); (err == nil) != tc.valid {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestProvisionAppliesDefaultsAndServesFallback(t *testing.T) {
	withoutNetwork(t)
	m := provision(t, Source{})

	if time.Duration(m.Interval) != defaultInterval || time.Duration(m.Timeout) != defaultTimeout {
		t.Errorf("defaults not applied: %v, %v", m.Interval, m.Timeout)
	}
	if len(m.GetIPRanges(nil)) == 0 {
		t.Error("no ranges before the first fetch")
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

func provision(t *testing.T, m Source) *Source {
	t.Helper()
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)
	if err := m.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Cleanup() })
	return &m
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
