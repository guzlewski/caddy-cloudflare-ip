package ranges

import (
	"bytes"
	"net/netip"
	"slices"
	"testing"
)

// Snapshot panics on an invalid one, which would keep Caddy from starting.
func TestSnapshotIsValidFormattedAndComplete(t *testing.T) {
	var all []netip.Prefix
	for _, list := range Lists {
		data, err := snapshot.ReadFile("data/" + list.File)
		if err != nil {
			t.Fatal(err)
		}

		prefixes, err := parse(bytes.NewReader(data), list.Family)

		if err != nil || !bytes.Equal(Format(prefixes), data) {
			t.Errorf("%s isn't valid and formatted, error %v; run go run ./cmd/update-ranges", list.File, err)
		}
		all = append(all, prefixes...)
	}
	if got := Snapshot(); !slices.Equal(got, all) {
		t.Errorf("got %v, want the ranges of both files: %v", got, all)
	}
}
