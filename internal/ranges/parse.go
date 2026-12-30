package ranges

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
)

// Family is the IP version of a list.
type Family string

// The families of Cloudflare's lists.
const (
	IPv4 Family = "IPv4"
	IPv6 Family = "IPv6"
)

const (
	maxBodySize = 64 << 10
	maxEntries  = 256
)

var (
	// minBits is the broadest prefix that a list may have. Cloudflare's broadest are /13 and /29.
	minBits = map[Family]int{IPv4: 10, IPv6: 24}

	globalUnicastV6 = netip.MustParsePrefix("2000::/3")

	// specialPurpose has IANA's special-purpose ranges, multicast, and what is reserved. For IPv6, it has only those
	// in globalUnicastV6.
	specialPurpose = mustParsePrefixes(
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20",
	)
)

// parse returns the list sorted and without duplicates, or an error if any of it isn't valid.
func parse(r io.Reader, family Family) ([]netip.Prefix, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBodySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBodySize {
		return nil, fmt.Errorf("list is larger than %d bytes", maxBodySize)
	}
	entries := strings.Fields(string(data))
	if len(entries) == 0 {
		return nil, errors.New("list is empty")
	}
	if len(entries) > maxEntries {
		return nil, fmt.Errorf("list has %d entries, more than %d", len(entries), maxEntries)
	}

	prefixes := make([]netip.Prefix, len(entries))
	for i, entry := range entries {
		if prefixes[i], err = parseEntry(entry, family); err != nil {
			return nil, fmt.Errorf("entry %d: %w", i+1, err)
		}
	}
	slices.SortFunc(prefixes, netip.Prefix.Compare)
	return slices.Compact(prefixes), nil
}

func parseEntry(entry string, family Family) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(entry)
	if err != nil {
		return netip.Prefix{}, err
	}
	return p, check(p, family)
}

func check(p netip.Prefix, family Family) error {
	switch {
	case p.Addr().Is4() != (family == IPv4):
		return fmt.Errorf("%s is not %s", p, family)
	case p != p.Masked():
		return fmt.Errorf("%s has host bits set", p)
	case p.Bits() < minBits[family]:
		return fmt.Errorf("%s is broader than /%d", p, minBits[family])
	case family == IPv6 && !globalUnicastV6.Contains(p.Addr()):
		return fmt.Errorf("%s is not in %s", p, globalUnicastV6)
	}
	if i := slices.IndexFunc(specialPurpose, p.Overlaps); i >= 0 {
		return fmt.Errorf("%s overlaps special-purpose range %s", p, specialPurpose[i])
	}
	return nil
}

func mustParsePrefixes(ss ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		prefixes[i] = netip.MustParsePrefix(s)
	}
	return prefixes
}
