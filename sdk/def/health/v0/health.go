// SPDX-License-Identifier: Apache-2.0

// Package health is the definition of the health of a row (00-decisions.md:213;
// 03-c3-kernel.md §8.2). A plugin declares its probes on the handle that For returns, which
// is a no-op while no provider is ACTIVE, so health is never a Need. A probe answers ok,
// degraded or failed when somebody reads it, and leaves with its fiber. Health is not state:
// no answer restarts a row or unloads a dependant (07-c4-plugin-sdk.md §3.3).
package health

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the health key, class -: open provider and consumer (00-decisions.md:213).
var Key = kernel.NewKey[Registry]("health", 0)

// ErrProbe refuses a nil probe, a malformed name and one that the fiber registered already.
var ErrProbe = errors.New("health: the probe is refused")

// Status is what a probe answers.
type Status string

// The statuses.
const (
	OK       Status = "ok"
	Degraded Status = "degraded" // the row works, with less than it should have
	Failed   Status = "failed"   // the row does not do its work
)

var severity = map[Status]int{OK: 1, Degraded: 2, Failed: 3}

// Worse returns the more severe of the two; "", no answer, is the least.
func Worse(a, b Status) Status {
	if severity[b] > severity[a] {
		return b
	}
	return a
}

// Deadline is how long a probe may take. Its context ends then, and one that has not
// answered reads failed.
const Deadline = time.Second

// Probe answers how a row is, with a detail for the operator that holds no secret. It runs
// off the Apply of its fiber, never twice at once.
type Probe func(ctx context.Context) (Status, string)

// Reading is one probe with its answer. Row is the composed id of the row that the fiber of
// the probe belongs to (composition.RowOf), "" for a fiber of no row.
type Reading struct {
	Row, Name string
	Status    Status
	Detail    string
}

// Registry is what Key serves. A plugin declares through For.
type Registry interface {
	// Register adds p as an effect of the fiber of c, under Label(name), and with it it
	// leaves. A name is of lower-case letters, digits and hyphens, and a fiber has one probe
	// of it. It returns an error that matches ErrProbe, kernel.ErrInactive once the provider
	// is released, or kernel.ErrInactiveEffect for a fiber that is.
	Register(c *kernel.Context, name string, p Probe) error
	// Read asks every probe, all at once, and returns their answers by row and name. One
	// that panics, passes the Deadline or answers no Status reads failed and says so. It
	// returns the error of ctx, or kernel.ErrInactive once the provider is released.
	Read(ctx context.Context) ([]Reading, error)
	// Inventory lists the names of the registered probes, sorted, one for each fiber.
	Inventory() []string
}

// Label is the label of the effect of Register in the ledger of the fiber.
func Label(name string) string { return "health:" + name }

var nameRule = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
