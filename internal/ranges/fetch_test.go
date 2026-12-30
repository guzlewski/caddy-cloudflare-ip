package ranges

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func newServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	t.Cleanup(server.Close)
	return server
}

func servePlainText(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain;charset=UTF-8")
	_, _ = fmt.Fprintln(w, "104.16.0.0/13")
}

func TestFetch(t *testing.T) {
	server := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/", http.StatusMovedPermanently)
		case "/unavailable":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintln(w, "104.16.0.0/13")
		case "/long-headers":
			w.Header().Set("X-Long", strings.Repeat("a", maxBodySize))
			servePlainText(w, r)
		case "/cut-short":
			w.Header().Set("Content-Length", "1000")
			servePlainText(w, r)
		case "/private":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprintln(w, "192.168.1.0/24")
		default:
			servePlainText(w, r)
		}
	})
	server.Start()

	for _, tt := range []struct{ name, path, wantErr string }{
		{"accepts a plain-text list", "/", ""},
		{"rejects redirects", "/redirect", `unexpected status "301 Moved Permanently"`},
		{"rejects errors", "/unavailable", `unexpected status "503 Service Unavailable"`},
		{"rejects web pages", "/html", `unexpected content type "text/html"`},
		{"rejects a list that is cut short", "/cut-short", "unexpected EOF"},
		{"rejects a list that isn't valid", "/private", "entry 1: 192.168.1.0/24 overlaps"},
		{"rejects long headers", "/long-headers", "response headers exceeded 65536 bytes"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			list := List{Family: IPv4, URL: server.URL + tt.path}

			got, err := list.Fetch(t.Context(), NewClient())

			if !errorContains(err, tt.wantErr) || err != nil && !errorContains(err, "fetching the IPv4 list: ") {
				t.Errorf("got %v, error %v, want %q", got, err, tt.wantErr)
			}
			if (len(got) == 1) != (err == nil) {
				t.Errorf("got %v together with error %v", got, err)
			}
		})
	}
}

func TestFetchRejectsAnUntrustedCertificate(t *testing.T) {
	server := newServer(t, servePlainText)
	server.StartTLS()

	_, err := List{Family: IPv4, URL: server.URL}.Fetch(t.Context(), NewClient())

	if !errorContains(err, "certificate signed by unknown authority") {
		t.Errorf("error %v", err)
	}
}

// Errors are logged, so the server must not choose how long they are.
func TestErrorsQuoteOnlyTheBeginningOfAResponse(t *testing.T) {
	long := strings.Repeat("a", 10_000)
	for name, tt := range map[string]struct{ response, wantErr string }{
		"status":             {"503 " + long + "\r\n\r\n", "unexpected status"},
		"malformed status":   {strings.Repeat("\x01", 10_000) + "\r\n\r\n", "malformed HTTP"},
		"malformed length":   {"200 OK\r\nContent-Length: " + long + "\r\n\r\n", "bad Content-Length"},
		"malformed redirect": {"302 Found\r\nLocation: http://[" + long + "\r\n\r\n", "failed to parse Location header"},
		"content type":       {"200 OK\r\nContent-Type: " + long + "\r\n\r\n", "unexpected content type"},
		"entry":              {"200 OK\r\nContent-Type: text/plain\r\n\r\n" + long, "entry 1: "},
	} {
		t.Run(name, func(t *testing.T) {
			server := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = io.WriteString(conn, "HTTP/1.1 "+tt.response)
				_ = conn.Close()
			})
			server.Start()

			_, err := List{Family: IPv4, URL: server.URL}.Fetch(t.Context(), NewClient())

			if !errorContains(err, tt.wantErr) || len(err.Error()) > 400 {
				t.Errorf("error with %d bytes: %.500v", len(fmt.Sprint(err)), err)
			}
		})
	}
}

func TestFetchEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	server := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			servePlainText(w, r)
		}
	})
	server.Start()

	_, err := List{Family: IPv4, URL: server.URL}.Fetch(ctx, NewClient())

	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want %v", err, context.Canceled)
	}
}

// net/http goes on connecting after the request's context has ended.
func TestNoConnectionStaysOpenIfTheOtherSideNeverAnswers(t *testing.T) {
	for name, proxy := range map[string]*url.URL{
		"server":       nil,
		"HTTP proxy":   {Scheme: "http", Host: "proxy"},
		"SOCKS5 proxy": {Scheme: "socks5", Host: "proxy"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ours, theirs := net.Pipe()
				client := newClient(func(context.Context, string, string) (net.Conn, error) { return ours, nil })
				client.Transport.(*http.Transport).Proxy = http.ProxyURL(proxy)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()

				_, err := Lists[0].Fetch(ctx, client)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("error %v, want %v", err, context.DeadlineExceeded)
				}

				_, err = io.Copy(io.Discard, theirs)
				if open := time.Since(start); err != nil || open != 30*time.Second {
					t.Errorf("error %v, connection open for %v, want 30s", err, open)
				}
			})
		})
	}
}

func TestDialingEndsAfterTheRequestDid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start, dialed := time.Now(), make(chan time.Duration)
		client := newClient(func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			dialed <- time.Since(start)
			return nil, ctx.Err()
		})
		client.Transport.(*http.Transport).Proxy = nil
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		_, err := Lists[0].Fetch(ctx, client)

		if got := <-dialed; !errors.Is(err, context.DeadlineExceeded) || got != 30*time.Second {
			t.Errorf("error %v, dialing ended after %v, want 30s", err, got)
		}
	})
}

// Otherwise a connection that went silent would fail the retries too.
func TestEachFetchUsesANewConnection(t *testing.T) {
	var connections atomic.Int32
	server := newServer(t, servePlainText)
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	client := NewClient()

	for range 3 {
		if _, err := (List{Family: IPv4, URL: server.URL}).Fetch(t.Context(), client); err != nil {
			t.Fatal(err)
		}
	}

	if got := connections.Load(); got != 3 {
		t.Errorf("3 downloads used %d connections", got)
	}
}

// cloudflare answers for each URL with its list.
type cloudflare map[string]string

func (c cloudflare) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/plain"}},
		Body:       io.NopCloser(strings.NewReader(c[r.URL.String()])),
	}, nil
}

func TestFetchAllNeedsBothLists(t *testing.T) {
	const urlV4, urlV6 = "https://www.cloudflare.com/ips-v4", "https://www.cloudflare.com/ips-v6"
	for _, tt := range []struct {
		name    string
		lists   cloudflare
		wantErr string
	}{
		{"both valid", cloudflare{urlV4: "104.16.0.0/13", urlV6: "2606:4700::/32"}, ""},
		{"no IPv4", cloudflare{urlV6: "2606:4700::/32"}, "fetching the IPv4 list: list is empty"},
		{"invalid IPv6", cloudflare{urlV4: "104.16.0.0/13", urlV6: "::/0"}, "fetching the IPv6 list: entry 1: ::/0 is broader"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FetchAll(t.Context(), &http.Client{Transport: tt.lists})

			var want []netip.Prefix
			if tt.wantErr == "" {
				want = []netip.Prefix{netip.MustParsePrefix("104.16.0.0/13"), netip.MustParsePrefix("2606:4700::/32")}
			}
			if !errorContains(err, tt.wantErr) || !slices.Equal(got, want) {
				t.Errorf("got %v, error %v, want %v, %q", got, err, want, tt.wantErr)
			}
		})
	}
}
