package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

// cloudflare answers for each path with its list.
type cloudflare map[string]string

func (c cloudflare) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/plain"}},
		Body:       io.NopCloser(strings.NewReader(c[r.URL.Path])),
	}, nil
}

func readFiles(t *testing.T, dir string) string {
	t.Helper()
	var all strings.Builder
	for _, name := range []string{"ips-v4.txt", "ips-v6.txt"} {
		data, err := fs.ReadFile(os.DirFS(dir), name)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(data)
	}
	return all.String()
}

func TestUpdateWritesBothListsOrNeither(t *testing.T) {
	dir := t.TempDir()
	valid := cloudflare{"/ips-v4": "173.245.48.0/20\n104.16.0.0/13", "/ips-v6": "2606:4700::/32"}
	want := "104.16.0.0/13\n173.245.48.0/20\n2606:4700::/32\n"

	if err := update(t.Context(), &http.Client{Transport: valid}, dir); err != nil {
		t.Fatal(err)
	}
	if got := readFiles(t, dir); got != want {
		t.Errorf("wrote %q, want %q", got, want)
	}

	poisoned := cloudflare{"/ips-v4": "198.41.128.0/17", "/ips-v6": "::/0"}
	if err := update(t.Context(), &http.Client{Transport: poisoned}, dir); err == nil {
		t.Error("accepted ::/0")
	}
	if got := readFiles(t, dir); got != want {
		t.Errorf("%q after a rejected list, want %q", got, want)
	}
}

func TestDownloadsDoNotFollowRedirects(t *testing.T) {
	server := httptest.NewServer(http.RedirectHandler("/", http.StatusFound))
	defer server.Close()

	_, err := ranges.List{Family: ranges.IPv4, URL: server.URL}.Fetch(t.Context(), newClient())

	if err == nil || !strings.Contains(err.Error(), `unexpected status "302 Found"`) {
		t.Errorf("error %v", err)
	}
}

// silent never answers.
type silent struct{}

func (silent) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestADownloadThatHangsEndsAfter30Seconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start, client := time.Now(), newClient()
		client.Transport = silent{}
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()

		_, err := ranges.Lists[0].Fetch(ctx, client)

		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took != 30*time.Second {
			t.Errorf("error %v after %v, want %v after 30s", err, took, context.DeadlineExceeded)
		}
	})
}

// The weekly workflow looks for changes only there.
func TestTheSnapshotIsWrittenWhereTheRepositoryKeepsIt(t *testing.T) {
	for _, list := range ranges.Lists {
		if _, err := os.Stat(filepath.Join("../..", snapshotDir, list.File)); err != nil {
			t.Error(err)
		}
	}
}
