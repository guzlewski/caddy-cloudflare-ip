// Update-ranges refreshes the embedded snapshot of Cloudflare's IP ranges. Run it in the root of the repository.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

const (
	snapshotDir = "internal/ranges/data"
	timeout     = 30 * time.Second
)

func main() {
	if err := update(context.Background(), newClient(), snapshotDir); err != nil {
		log.Fatal(err)
	}
}

func newClient() *http.Client {
	client := ranges.NewClient()
	client.Timeout = timeout
	return client
}

// update writes the snapshots only once all lists are downloaded and valid.
func update(ctx context.Context, client *http.Client, dir string) error {
	snapshots := map[string][]byte{}
	for _, list := range ranges.Lists {
		prefixes, err := list.Fetch(ctx, client)
		if err != nil {
			return err
		}
		snapshots[list.File] = ranges.Format(prefixes)
	}
	for file, data := range snapshots {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil { //nolint:gosec // G306: the snapshot is checked into the repository
			return err
		}
	}
	return nil
}
