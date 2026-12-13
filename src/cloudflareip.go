package cloudflareip

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"go.uber.org/zap"

	"github.com/guzlewski/caddy-cloudflare-ip/src/internal/ranges"
)

const (
	defaultInterval = time.Hour
	defaultTimeout  = 30 * time.Second
	minInterval     = time.Minute
	maxTimeout      = 5 * time.Minute
)

var cloudflareRanges atomic.Pointer[[]netip.Prefix]

func init() {
	fallback := ranges.Fallback()
	cloudflareRanges.Store(&fallback)
	caddy.RegisterModule(Source{})
}

type Source struct {
	Interval caddy.Duration `json:"interval,omitempty"`
	Timeout  caddy.Duration `json:"timeout,omitempty"`

	schedule schedule
	logger   *zap.Logger
}

func (Source) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.ip_sources.cloudflare",
		New: func() caddy.Module { return new(Source) },
	}
}

func (s *Source) Provision(ctx caddy.Context) error {
	if s.Interval == 0 {
		s.Interval = caddy.Duration(defaultInterval)
	}
	if s.Timeout == 0 {
		s.Timeout = caddy.Duration(defaultTimeout)
	}
	if err := s.Validate(); err != nil {
		return err
	}

	s.schedule = schedule{interval: time.Duration(s.Interval), timeout: time.Duration(s.Timeout)}
	s.logger = ctx.Logger()
	acquireRefresher(s.schedule, s.logger)
	return nil
}

func (s *Source) Validate() error {
	interval, timeout := time.Duration(s.Interval), time.Duration(s.Timeout)
	switch {
	case interval < minInterval:
		return fmt.Errorf("interval %s is below the minimum of %s", interval, minInterval)
	case timeout <= 0:
		return errors.New("timeout must be positive")
	case timeout > maxTimeout:
		return fmt.Errorf("timeout %s exceeds the maximum of %s", timeout, maxTimeout)
	case timeout > interval:
		return fmt.Errorf("timeout %s exceeds interval %s", timeout, interval)
	}
	return nil
}

func (s *Source) Cleanup() error {
	releaseRefresher(s.schedule, s.logger)
	s.schedule, s.logger = schedule{}, nil
	return nil
}

func (*Source) GetIPRanges(*http.Request) []netip.Prefix {
	return *cloudflareRanges.Load()
}

func (s *Source) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	if d.NextArg() {
		return d.ArgErr()
	}
	for d.NextBlock(0) {
		var target *caddy.Duration
		switch d.Val() {
		case "interval":
			target = &s.Interval
		case "timeout":
			target = &s.Timeout
		default:
			return d.Errf("unrecognized subdirective %q", d.Val())
		}
		var value string
		if !d.AllArgs(&value) {
			return d.ArgErr()
		}
		duration, err := caddy.ParseDuration(value)
		if err != nil {
			return d.WrapErr(err)
		}
		*target = caddy.Duration(duration)
	}
	return nil
}

var (
	_ caddy.Module          = (*Source)(nil)
	_ caddy.Provisioner     = (*Source)(nil)
	_ caddy.Validator       = (*Source)(nil)
	_ caddy.CleanerUpper    = (*Source)(nil)
	_ caddyfile.Unmarshaler = (*Source)(nil)
)
