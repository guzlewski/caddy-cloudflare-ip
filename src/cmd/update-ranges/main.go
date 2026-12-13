package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/guzlewski/caddy-cloudflare-ip/src/internal/ranges"
)

const snapshotDir = "src/internal/ranges/data"

func main() {
	client := ranges.NewClient(30 * time.Second)
	for _, list := range ranges.Lists {
		prefixes, err := list.Fetch(context.Background(), client)
		if err != nil {
			log.Fatal(err)
		}
		path := filepath.Join(snapshotDir, list.File)
		if err := os.WriteFile(path, ranges.Format(prefixes), 0o644); err != nil {
			log.Fatal(err)
		}
		log.Printf("%s: %d prefixes", path, len(prefixes))
	}
}
