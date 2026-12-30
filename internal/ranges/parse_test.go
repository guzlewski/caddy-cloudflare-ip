package ranges

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// An empty want means no error is expected.
func errorContains(err error, want string) bool {
	if want == "" {
		return err == nil
	}
	return err != nil && strings.Contains(err.Error(), want)
}

func TestParseSortsAndRemovesDuplicates(t *testing.T) {
	got, err := parse(strings.NewReader("  173.245.48.0/20\r\n\n104.16.0.0/13\n173.245.48.0/20"), IPv4)

	want := []netip.Prefix{netip.MustParsePrefix("104.16.0.0/13"), netip.MustParsePrefix("173.245.48.0/20")}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, error %v, want %v", got, err, want)
	}
}

func manyEntries(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "104.16.%d.%d/32\n", i>>8, i&0xff)
	}
	return b.String()
}

func TestParseAcceptsAListAtTheLimits(t *testing.T) {
	const entry = "104.16.0.0/13"
	for name, tt := range map[string]struct {
		list   string
		family Family
	}{
		"broadest IPv4": {"104.0.0.0/10", IPv4},
		"broadest IPv6": {"2606:4700::/24", IPv6},
		"most entries":  {manyEntries(maxEntries), IPv4},
		"largest body":  {entry + strings.Repeat("\n", maxBodySize-len(entry)), IPv4},
		"longest entry": {"2606:4700:1111:2222:3333:4444:5555:6666/128", IPv6},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parse(strings.NewReader(tt.list), tt.family); err != nil || len(got) == 0 {
				t.Errorf("got %d ranges, error %v", len(got), err)
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	for name, tt := range map[string]struct {
		list    string
		family  Family
		wantErr string
	}{
		"nothing":               {"\n \n", IPv4, "list is empty"},
		"a web page":            {"<html>", IPv4, "no '/'"},
		"an address":            {"104.16.0.1", IPv4, "no '/'"},
		"a zone":                {"fe80::%eth0/64", IPv6, "zones cannot be present"},
		"host bits":             {"104.16.0.1/13", IPv4, "has host bits set"},
		"IPv6 in the IPv4 list": {"2606:4700::/32", IPv4, "is not IPv4"},
		"IPv4 in the IPv6 list": {"104.16.0.0/13", IPv6, "is not IPv6"},
		"all of IPv4":           {"0.0.0.0/0", IPv4, "is broader than /10"},
		"all of IPv6":           {"::/0", IPv6, "is broader than /24"},
		"too broad for IPv4":    {"104.0.0.0/9", IPv4, "is broader than /10"},
		"too broad for IPv6":    {"2606:4600::/23", IPv6, "is broader than /24"},
		"one bad entry":         {"104.16.0.0/13\n10.1.0.0/16", IPv4, "entry 2: 10.1.0.0/16 overlaps"},
		"a body too large":      {strings.Repeat("\n", maxBodySize+1), IPv4, "larger than 65536 bytes"},
		"too many entries":      {manyEntries(maxEntries + 1), IPv4, "257 entries, more than 256"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parse(strings.NewReader(tt.list), tt.family); !errorContains(err, tt.wantErr) {
				t.Errorf("got %v, error %v, want %q", got, err, tt.wantErr)
			}
		})
	}
}

// Each entry is narrow enough that only the check for its kind of range can reject it.
func TestParseRejectsRangesThatAreNotPublic(t *testing.T) {
	for name, tt := range map[string]struct{ entry, wantErr string }{
		"this network":             {"0.1.0.0/16", "overlaps special-purpose range 0.0.0.0/8"},
		"private 10":               {"10.1.0.0/16", "overlaps special-purpose range 10.0.0.0/8"},
		"private 172.16":           {"172.31.0.0/16", "overlaps special-purpose range 172.16.0.0/12"},
		"private 192.168":          {"192.168.1.0/24", "overlaps special-purpose range 192.168.0.0/16"},
		"CGNAT":                    {"100.100.0.0/16", "overlaps special-purpose range 100.64.0.0/10"},
		"loopback":                 {"127.0.0.0/16", "overlaps special-purpose range 127.0.0.0/8"},
		"link-local":               {"169.254.169.254/32", "overlaps special-purpose range 169.254.0.0/16"},
		"protocol assignments":     {"192.0.0.0/29", "overlaps special-purpose range 192.0.0.0/24"},
		"documentation 192.0.2":    {"192.0.2.0/25", "overlaps special-purpose range 192.0.2.0/24"},
		"documentation 198.51.100": {"198.51.100.0/25", "overlaps special-purpose range 198.51.100.0/24"},
		"documentation 203.0.113":  {"203.0.113.0/25", "overlaps special-purpose range 203.0.113.0/24"},
		"AS112 192.31.196":         {"192.31.196.0/25", "overlaps special-purpose range 192.31.196.0/24"},
		"AMT":                      {"192.52.193.0/25", "overlaps special-purpose range 192.52.193.0/24"},
		"6to4 relays":              {"192.88.99.0/25", "overlaps special-purpose range 192.88.99.0/24"},
		"AS112 192.175.48":         {"192.175.48.0/25", "overlaps special-purpose range 192.175.48.0/24"},
		"benchmarking":             {"198.19.0.0/16", "overlaps special-purpose range 198.18.0.0/15"},
		"multicast":                {"239.0.0.0/16", "overlaps special-purpose range 224.0.0.0/4"},
		"reserved":                 {"250.0.0.0/16", "overlaps special-purpose range 240.0.0.0/4"},
		"broadcast":                {"255.255.255.255/32", "overlaps special-purpose range 240.0.0.0/4"},
		"public around private":    {"192.128.0.0/10", "overlaps special-purpose range 192.168.0.0/16"},
		"loopback IPv6":            {"::1/128", "is not in 2000::/3"},
		"IPv4-mapped":              {"::ffff:104.16.0.0/109", "is not in 2000::/3"},
		"NAT64":                    {"64:ff9b::/96", "is not in 2000::/3"},
		"unique local":             {"fd12:3456::/32", "is not in 2000::/3"},
		"link-local IPv6":          {"fe80::/64", "is not in 2000::/3"},
		"multicast IPv6":           {"ff02::/32", "is not in 2000::/3"},
		"unassigned IPv6":          {"4000::/32", "is not in 2000::/3"},
		"Teredo":                   {"2001::/32", "overlaps special-purpose range 2001::/23"},
		"documentation 2001:db8":   {"2001:db8:1::/48", "overlaps special-purpose range 2001:db8::/32"},
		"6to4":                     {"2002:6810::/32", "overlaps special-purpose range 2002::/16"},
		"AS112 IPv6":               {"2620:4f:8000::/64", "overlaps special-purpose range 2620:4f:8000::/48"},
		"documentation 3fff":       {"3fff:1::/32", "overlaps special-purpose range 3fff::/20"},
		"public around 2001:db8":   {"2001:d00::/24", "overlaps special-purpose range 2001:db8::/32"},
	} {
		t.Run(name, func(t *testing.T) {
			family := IPv4
			if strings.Contains(tt.entry, ":") {
				family = IPv6
			}
			if got, err := parse(strings.NewReader(tt.entry), family); !errorContains(err, tt.wantErr) {
				t.Errorf("got %v, error %v, want %q", got, err, tt.wantErr)
			}
		})
	}
}

func TestParseReadsOnlyUpToTheLimit(t *testing.T) {
	r := strings.NewReader(strings.Repeat("\n", 2*maxBodySize))

	_, err := parse(r, IPv4)

	if read := int(r.Size()) - r.Len(); err == nil || read != maxBodySize+1 {
		t.Errorf("error %v after reading %d bytes, want one more than %d", err, read, maxBodySize)
	}
}
