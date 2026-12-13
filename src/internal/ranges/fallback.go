package ranges

import (
	"bytes"
	"embed"
	"fmt"
	"net/netip"
	"path"
)

//go:embed data
var snapshot embed.FS

func Fallback() []netip.Prefix {
	var all []netip.Prefix
	for _, list := range Lists {
		prefixes, err := list.parseSnapshot()
		if err != nil {
			panic(err)
		}
		all = append(all, prefixes...)
	}
	return all
}

func (l List) snapshotData() ([]byte, error) {
	return snapshot.ReadFile(path.Join("data", l.File))
}

func (l List) parseSnapshot() ([]netip.Prefix, error) {
	data, err := l.snapshotData()
	if err != nil {
		return nil, err
	}
	prefixes, err := parse(bytes.NewReader(data), l.Family)
	if err != nil {
		return nil, fmt.Errorf("%s snapshot: %w", l.Family, err)
	}
	return prefixes, nil
}
