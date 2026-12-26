// SPDX-License-Identifier: Apache-2.0

package incidents

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// ErrOpening refuses an opening that Opening.Check refuses.
var ErrOpening = errors.New("incidents: the opening is not valid")

// Conditions is the part of Incidents for a plugin that finds a condition by itself: compliance
// opens the incident of a control that fails, and says when it fails no more (05-c3-pillars.md
// section 7). An alert comes another way, as a signal that the provider of Key reads.
type Conditions interface {
	// Open says that the condition of o.Key is there. It joins the open incident that has the condition
	// already, which is another one after a merge, or else the open incident on the key, or opens one,
	// and returns its id: the same call again gives the same id and changes nothing. No investigation starts by itself on a key-only reference (05-c3-pillars.md section 5.3).
	Open(ctx context.Context, o Opening) (id string, err error)
	// Resolve says that the condition of key is over, for the reason that the timeline shows. The open
	// incident that has it ends once nothing else of it goes on. Where none has it, it does nothing.
	Resolve(ctx context.Context, key entity.Ref, reason string) error
}

// Opening is what an incident is opened with.
type Opening struct {
	Key      entity.Ref
	Pillar   string // "compliance"
	Title    string // one line, free of what a scanner wrote
	Summary  string
	Priority string // P1 to P4; a join only raises it
	Basis    string // of the priority, for the timeline
}

// Check returns an error that matches ErrOpening, or nil.
func (o Opening) Check() error {
	if o.Key == (entity.Ref{}) || o.Pillar == "" || o.Title == "" || !slices.Contains([]string{"P1", "P2", "P3", "P4"}, o.Priority) {
		return fmt.Errorf("%w: it needs a key, a pillar, a title and a priority from P1 to P4", ErrOpening)
	}
	return nil
}
