package ranges

import (
	"bytes"
	"embed"
	"fmt"
	"net/netip"
)

//go:embed data
var snapshot embed.FS

// Snapshot returns the ranges that were current when the module was released. A test makes sure that they're valid.
func Snapshot() []netip.Prefix {
	var all []netip.Prefix
	for _, list := range Lists {
		data, err := snapshot.ReadFile("data/" + list.File)
		if err != nil {
			panic(err)
		}
		prefixes, err := parse(bytes.NewReader(data), list.Family)
		if err != nil {
			panic(fmt.Errorf("%s: %w", list.File, err))
		}
		all = append(all, prefixes...)
	}
	return all
}

// Format returns the ranges as the snapshot stores them.
func Format(prefixes []netip.Prefix) []byte {
	var b bytes.Buffer
	for _, p := range prefixes {
		fmt.Fprintln(&b, p)
	}
	return b.Bytes()
}
