// Package cloudflareip is a Caddy module that supplies Cloudflare's IP ranges to trusted_proxies.
package cloudflareip

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"go.uber.org/zap"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

const (
	defaultInterval = time.Hour
	defaultTimeout  = 30 * time.Second
	minInterval     = time.Minute
	maxTimeout      = 5 * time.Minute
)

var (
	cloudflareRanges atomic.Pointer[[]netip.Prefix]
	privateRanges    = []string{"192.168.0.0/16", "172.16.0.0/12", "10.0.0.0/8", "127.0.0.1/8", "fd00::/8", "::1"}
)

func init() {
	fallback := ranges.Fallback()
	cloudflareRanges.Store(&fallback)
	caddy.RegisterModule(Source{})
}

type Source struct {
	Interval caddy.Duration `json:"interval,omitempty"`
	Timeout  caddy.Duration `json:"timeout,omitempty"`
	Ranges   []string       `json:"ranges,omitempty"`

	extraRanges []netip.Prefix
	combined    *atomic.Pointer[combinedRanges]
	schedule    schedule
	logger      *zap.Logger
}

type combinedRanges struct {
	cloudflare *[]netip.Prefix
	all        []netip.Prefix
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
	extraRanges, err := parseRanges(s.Ranges)
	if err != nil {
		return err
	}

	s.extraRanges = extraRanges
	s.combined = new(atomic.Pointer[combinedRanges])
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

func (s *Source) GetIPRanges(*http.Request) []netip.Prefix {
	cloudflare := cloudflareRanges.Load()
	if len(s.extraRanges) == 0 {
		return slices.Clip(*cloudflare)
	}
	if c := s.combined.Load(); c != nil && c.cloudflare == cloudflare {
		return c.all
	}
	c := &combinedRanges{cloudflare, slices.Clip(slices.Concat(*cloudflare, s.extraRanges))}
	s.combined.Store(c)
	return c.all
}

func (s *Source) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	for d.NextArg() {
		if d.Val() == "private_ranges" {
			s.Ranges = append(s.Ranges, privateRanges...)
			continue
		}
		s.Ranges = append(s.Ranges, d.Val())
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

func parseRanges(exprs []string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, len(exprs))
	for i, expr := range exprs {
		prefix, err := parseRange(expr)
		if err != nil {
			return nil, fmt.Errorf("invalid range %q: %w", expr, err)
		}
		prefixes[i] = prefix
	}
	return prefixes, nil
}

func parseRange(expr string) (netip.Prefix, error) {
	if strings.Contains(expr, "/") {
		prefix, err := netip.ParsePrefix(expr)
		return prefix.Masked(), err
	}
	addr, err := netip.ParseAddr(expr)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

var (
	_ caddy.Module          = (*Source)(nil)
	_ caddy.Provisioner     = (*Source)(nil)
	_ caddy.Validator       = (*Source)(nil)
	_ caddy.CleanerUpper    = (*Source)(nil)
	_ caddyfile.Unmarshaler = (*Source)(nil)
)
