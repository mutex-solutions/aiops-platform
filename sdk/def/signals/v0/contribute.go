// SPDX-License-Identifier: Apache-2.0

package signals

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Reader returns the contribution that opens the routes of l and reads each payload with parse,
// while the fiber of c lives. It keeps what every Ingest owes but the parsing: no payload is read
// after the fiber is released, or under a context that has ended.
func Reader(c *kernel.Context, l *RouteList, parse func(raw *RawGroup) (*Parsed, error)) Ingest {
	return reader{c, l, parse}
}

type reader struct {
	c     *kernel.Context
	l     *RouteList
	parse func(*RawGroup) (*Parsed, error)
}

func (r reader) Routes(context.Context) (*RouteList, error) { return r.l, nil }

func (r reader) Parse(ctx context.Context, raw *RawGroup) (*Parsed, error) {
	leave, ok := r.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := r.parse(raw)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Decode reads a payload that is one JSON value. Its error matches ErrPayload and says nothing of
// what is in it, as an error of encoding/json does.
func Decode(body []byte, to any) error {
	if json.Unmarshal(body, to) != nil {
		return fmt.Errorf("%w: it is not the JSON that the family has", ErrPayload)
	}
	return nil
}

// SameNames is the label map of a sender that spells the canonical labels as the platform does: the
// start of the map of a family.
func SameNames() LabelMap {
	var m LabelMap
	for _, name := range CanonicalLabels() {
		m = append(m, Rule{To: name, From: []string{name}})
	}
	return m
}
