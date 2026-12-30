// Package ranges downloads and validates Cloudflare's IP ranges, and embeds a snapshot of them.
package ranges

import (
	"context"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// List is one of the lists that Cloudflare publishes.
type List struct {
	Family Family
	URL    string
	File   string // its snapshot in data
}

// Lists are all of Cloudflare's lists.
var Lists = []List{
	{IPv4, "https://www.cloudflare.com/ips-v4", "ips-v4.txt"},
	{IPv6, "https://www.cloudflare.com/ips-v6", "ips-v6.txt"},
}

// maxConnectionTime also covers the setup through a proxy and the TLS handshake. net/http goes on with those after the
// request's context has ended, so without a limit, a server that never answers would keep the connection open.
const maxConnectionTime = 30 * time.Second

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// NewClient returns a client for downloading the lists. How long a request may take is up to its context.
func NewClient() *http.Client {
	return newClient(new(net.Dialer).DialContext)
}

func newClient(dial dialFunc) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				deadline := time.Now().Add(maxConnectionTime)
				ctx, cancel := context.WithDeadline(ctx, deadline)
				defer cancel()
				conn, err := dial(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return conn, conn.SetDeadline(deadline)
			},
			// A kept connection that went silent would fail the retries too.
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: maxBodySize,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// FetchAll downloads the ranges of all lists, or fails if any list isn't valid.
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

// Fetch downloads the ranges of the list, sorted and without duplicates.
func (l List) Fetch(ctx context.Context, client *http.Client) ([]netip.Prefix, error) {
	prefixes, err := l.fetch(ctx, client)
	if err != nil {
		// The error is logged, and can quote the server, so it's cut to 300 characters.
		return nil, fmt.Errorf("fetching the %s list: %.300w", l.Family, err)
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
		return nil, fmt.Errorf("unexpected status %q", resp.Status)
	}
	contentType := resp.Header.Get("Content-Type")
	if mediaType, _, _ := mime.ParseMediaType(contentType); mediaType != "text/plain" {
		return nil, fmt.Errorf("unexpected content type %q", contentType)
	}
	return parse(resp.Body, l.Family)
}
