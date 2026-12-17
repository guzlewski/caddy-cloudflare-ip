package ranges

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseSortsAndDeduplicates(t *testing.T) {
	got, err := parse(strings.NewReader("  173.245.48.0/20\r\n\n104.16.0.0/13\n173.245.48.0/20"), IPv4)
	want := []netip.Prefix{netip.MustParsePrefix("104.16.0.0/13"), netip.MustParsePrefix("173.245.48.0/20")}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
}

func TestParseRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		list string
		fam  Family
	}{
		"empty":                     {"\n \n", IPv4},
		"garbage":                   {"<html>", IPv4},
		"bare IP":                   {"1.2.3.4", IPv4},
		"host bits":                 {"104.16.0.1/13", IPv4},
		"IPv6 in IPv4 list":         {"2606:4700::/32", IPv4},
		"IPv4 in IPv6 list":         {"104.16.0.0/13", IPv6},
		"IPv4-mapped":               {"::ffff:104.16.0.0/109", IPv6},
		"default route v4":          {"0.0.0.0/0", IPv4},
		"default route v6":          {"::/0", IPv6},
		"too broad v4":              {"64.0.0.0/2", IPv4},
		"too broad v6":              {"2400::/12", IPv6},
		"private":                   {"10.0.0.0/8", IPv4},
		"private subset":            {"192.168.1.0/24", IPv4},
		"CGNAT":                     {"100.100.0.0/16", IPv4},
		"loopback":                  {"127.0.0.0/8", IPv4},
		"link-local":                {"169.254.0.0/16", IPv4},
		"multicast":                 {"224.0.0.0/4", IPv4},
		"documentation v4":          {"203.0.113.0/24", IPv4},
		"unique local":              {"fd12:3456::/32", IPv6},
		"6to4":                      {"2002::/16", IPv6},
		"Teredo":                    {"2001::/32", IPv6},
		"documentation v6":          {"2001:db8::/32", IPv6},
		"outside 2000::/3":          {"4000::/32", IPv6},
		"zone":                      {"fe80::%eth0/64", IPv6},
		"one bad line poisons list": {"104.16.0.0/13\n10.0.0.0/8", IPv4},
		"body too large":            {strings.Repeat("\n", maxBodySize+1), IPv4},
		"too many entries":          {manyEntries(maxEntries + 1), IPv4},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parse(strings.NewReader(tc.list), tc.fam); err == nil {
				t.Errorf("accepted %v", got)
			}
		})
	}
}

func manyEntries(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "104.16.%d.%d/32\n", i>>8, i&0xff)
	}
	return b.String()
}

func TestSnapshotIsValidAndCanonical(t *testing.T) {
	for _, list := range Lists {
		prefixes, err := list.parseSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		if data, _ := list.snapshotData(); !bytes.Equal(Format(prefixes), data) {
			t.Errorf("%s is not canonical; run go run ./cmd/update-ranges", list.File)
		}
	}
}

func TestFetch(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain;charset=UTF-8")
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/", http.StatusMovedPermanently)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
		case "/404":
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = fmt.Fprintln(w, "104.16.0.0/13")
	}))
	defer srv.Close()
	trustingClient := NewClient(5 * time.Second)
	trustingClient.Transport = srv.Client().Transport

	for _, tc := range []struct {
		name    string
		path    string
		client  *http.Client
		wantErr bool
	}{
		{"accepts a plain-text list", "/", trustingClient, false},
		{"rejects redirects", "/redirect", trustingClient, true},
		{"rejects other content types", "/html", trustingClient, true},
		{"rejects non-200 status", "/404", trustingClient, true},
		{"rejects untrusted certificates", "/", NewClient(5 * time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := List{Family: IPv4, URL: srv.URL + tc.path}.Fetch(context.Background(), tc.client)
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v", err)
			}
		})
	}
}
