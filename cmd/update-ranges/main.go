// Update-ranges refreshes the embedded snapshot of Cloudflare's IP ranges.
package main

import (
	"context"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/guzlewski/caddy-cloudflare-ip/internal/ranges"
)

const snapshotDir = "internal/ranges/data"

func main() {
	client := ranges.NewClient(30 * time.Second)
	fetched := make([][]netip.Prefix, len(ranges.Lists))
	for i, list := range ranges.Lists {
		prefixes, err := list.Fetch(context.Background(), client)
		if err != nil {
			log.Fatal(err)
		}
		fetched[i] = prefixes
	}
	for i, prefixes := range fetched {
		path := filepath.Join(snapshotDir, ranges.Lists[i].File)
		if err := os.WriteFile(path, ranges.Format(prefixes), 0o644); err != nil { //nolint:gosec // G306: the snapshot is checked into the repository
			log.Fatal(err)
		}
		log.Printf("%s: %d prefixes", path, len(prefixes))
	}
}
