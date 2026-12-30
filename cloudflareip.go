// Package cloudflareip is a Caddy module that supplies Cloudflare's IP ranges to trusted_proxies.
package cloudflareip

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"go.uber.org/zap"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

var (
	// privateRanges is a copy of caddyhttp.PrivateRangesCIDR, because importing caddyhttp would add over 100 modules
	// to go.mod. The smoke test compares them.
	privateRanges = []string{"192.168.0.0/16", "172.16.0.0/12", "10.0.0.0/8", "127.0.0.1/8", "fd00::/8", "::1"}

	client     = ranges.NewClient()
	sharedFeed = newFeed(func(ctx context.Context) ([]netip.Prefix, error) { return ranges.FetchAll(ctx, client) })
)

func init() {
	caddy.RegisterModule(new(Source))
}

// Source provides Cloudflare's IP ranges, which it keeps up to date, and your own ranges.
type Source struct {
	// IP addresses and CIDRs to trust in addition to Cloudflare's.
	Ranges []string `json:"ranges,omitempty"`

	feed     *feed
	logger   *zap.Logger // nil until the source uses the feed
	own      []netip.Prefix
	combined atomic.Pointer[combinedRanges]
}

// combinedRanges saves combining the ranges for every request.
type combinedRanges struct {
	cloudflare *[]netip.Prefix
	all        []netip.Prefix
}

// CaddyModule returns the Caddy module information.
func (*Source) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.ip_sources.cloudflare",
		New: func() caddy.Module { return &Source{feed: sharedFeed} },
	}
}

// Provision implements caddy.Provisioner.
func (s *Source) Provision(ctx caddy.Context) error {
	own := make([]netip.Prefix, len(s.Ranges))
	for i, expr := range s.Ranges {
		prefix, err := parseRange(expr)
		if err != nil {
			return fmt.Errorf("invalid range %q: %w", expr, err)
		}
		own[i] = prefix
	}
	s.own, s.logger = own, ctx.Logger()
	s.feed.acquire(s.logger)
	return nil
}

// Cleanup implements caddy.CleanerUpper. Caddy also calls it after a Provision that failed, and that must not stop the
// feed of the running config.
func (s *Source) Cleanup() error {
	if s.logger != nil {
		s.feed.release(s.logger)
	}
	return nil
}

// GetIPRanges implements caddyhttp.IPRangeSource. Caddy calls it for every request.
func (s *Source) GetIPRanges(*http.Request) []netip.Prefix {
	cloudflare := s.feed.current.Load()
	if len(s.own) == 0 {
		return *cloudflare
	}
	if c := s.combined.Load(); c != nil && c.cloudflare == cloudflare {
		return c.all
	}
	c := &combinedRanges{cloudflare, slices.Clip(slices.Concat(*cloudflare, s.own))}
	s.combined.Store(c)
	return c.all
}

// UnmarshalCaddyfile implements caddyfile.Unmarshaler. Syntax:
//
//	cloudflare [private_ranges] [<ranges...>]
func (s *Source) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	for d.NextArg() {
		if d.Val() == "private_ranges" {
			s.Ranges = append(s.Ranges, privateRanges...)
			continue
		}
		s.Ranges = append(s.Ranges, d.Val())
	}
	if d.NextBlock(0) {
		return d.Errf("unrecognized option %q: the cloudflare source has no options", d.Val())
	}
	return nil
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
	_ caddy.Provisioner     = (*Source)(nil)
	_ caddy.CleanerUpper    = (*Source)(nil)
	_ caddyfile.Unmarshaler = (*Source)(nil)
)
