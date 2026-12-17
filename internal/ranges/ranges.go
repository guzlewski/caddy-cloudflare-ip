// Package ranges downloads and validates Cloudflare's IP ranges, and embeds a snapshot of them.
package ranges

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type Family string

const (
	IPv4 Family = "IPv4"
	IPv6 Family = "IPv6"
)

type List struct {
	Family Family
	URL    string
	File   string
}

var Lists = []List{
	{IPv4, "https://www.cloudflare.com/ips-v4", "ips-v4.txt"},
	{IPv6, "https://www.cloudflare.com/ips-v6", "ips-v6.txt"},
}

const (
	maxBodySize = 64 << 10
	maxEntries  = 256
)

var (
	minBits         = map[Family]int{IPv4: 10, IPv6: 24}
	globalUnicastV6 = netip.MustParsePrefix("2000::/3")
	specialPurpose  = mustParsePrefixes(
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64",
		"2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20", "5f00::/16",
		"fc00::/7", "fe80::/10", "ff00::/8",
	)
)

func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func FetchAll(ctx context.Context, client *http.Client) ([]netip.Prefix, error) {
	var all []netip.Prefix
	for _, list := range Lists {
		prefixes, err := list.Fetch(ctx, client)
		if err != nil {
			return nil, err
		}
		all = append(all, prefixes...)
	}
	return all, nil
}

func (l List) Fetch(ctx context.Context, client *http.Client) ([]netip.Prefix, error) {
	prefixes, err := l.fetch(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("fetching %s list: %w", l.Family, err)
	}
	return prefixes, nil
}

func (l List) fetch(ctx context.Context, client *http.Client) ([]netip.Prefix, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s", resp.Status)
	}
	contentType := resp.Header.Get("Content-Type")
	if mediaType, _, _ := mime.ParseMediaType(contentType); mediaType != "text/plain" {
		return nil, fmt.Errorf("unexpected content type %q", contentType)
	}
	return parse(resp.Body, l.Family)
}

func parse(r io.Reader, fam Family) ([]netip.Prefix, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBodySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBodySize {
		return nil, fmt.Errorf("list exceeds %d bytes", maxBodySize)
	}

	var prefixes []netip.Prefix
	for i, entry := range strings.Fields(string(data)) {
		p, err := parseEntry(entry, fam)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", i+1, err)
		}
		prefixes = append(prefixes, p)
		if len(prefixes) > maxEntries {
			return nil, fmt.Errorf("list has more than %d entries", maxEntries)
		}
	}
	if len(prefixes) == 0 {
		return nil, errors.New("list is empty")
	}
	slices.SortFunc(prefixes, func(a, b netip.Prefix) int {
		return cmp.Or(a.Addr().Compare(b.Addr()), a.Bits()-b.Bits())
	})
	return slices.Compact(prefixes), nil
}

func parseEntry(entry string, fam Family) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(entry)
	switch {
	case err != nil:
		return netip.Prefix{}, err
	case p != p.Masked():
		return netip.Prefix{}, fmt.Errorf("%s has host bits set", p)
	}
	if err := checkFamilyAndWidth(p, fam); err != nil {
		return netip.Prefix{}, err
	}
	return p, checkPublicUnicast(p)
}

func checkFamilyAndWidth(p netip.Prefix, fam Family) error {
	addr := p.Addr()
	switch {
	case fam == IPv4 && !addr.Is4(),
		fam == IPv6 && (!addr.Is6() || addr.Is4In6()):
		return fmt.Errorf("%s is not %s", p, fam)
	case p.Bits() < minBits[fam]:
		return fmt.Errorf("%s is broader than /%d", p, minBits[fam])
	}
	return nil
}

func checkPublicUnicast(p netip.Prefix) error {
	addr := p.Addr()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !globalUnicastV6.Contains(addr)) {
		return fmt.Errorf("%s is not public unicast", p)
	}
	for _, sp := range specialPurpose {
		if sp.Overlaps(p) {
			return fmt.Errorf("%s overlaps special-purpose range %s", p, sp)
		}
	}
	return nil
}

func Format(prefixes []netip.Prefix) []byte {
	var b bytes.Buffer
	for _, p := range prefixes {
		fmt.Fprintln(&b, p)
	}
	return b.Bytes()
}

func mustParsePrefixes(ss ...string) []netip.Prefix {
	ps := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		ps[i] = netip.MustParsePrefix(s)
	}
	return ps
}
