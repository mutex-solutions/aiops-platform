// SPDX-License-Identifier: Apache-2.0

// Package correlator is the definition of what an alert belongs to: its typed correlation key, its
// priority, and whether it refreshes, joins or opens an incident
// (09-c3-estate-and-troubleshooting.md section 3.1). signal-core asks it about each alert in its
// ingest job, after the labels are mapped and before the signal is stored.
package correlator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the correlator key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Correlator]("correlator", 0)

// Correlate asks its listeners where an alert goes. The rules of the provider are its innermost
// step, and a listener that does not call next answers in their place, for the key and the rule
// alone. The storm goes first and the rules that fold two incidents into one after it.
var Correlate = kernel.NewWaterfall[Placing, Place]("incident/correlate", kernel.OwnedBy(Key), kernel.Stages("storm", "fold"))

// Placing is what a listener learns of an alert.
type Placing struct {
	Alert
	Key    entity.Ref // that the labels give, before any rule
	Holder entity.Ref // the key of the open incident that has the alert already; zero: the alert is new
}

// Place is the incident of an alert, by its key, and the rule that says so, for the timeline.
type Place struct {
	Key  entity.Ref
	Rule string
}

// The rules (05-c3-pillars.md section 5.2), in the order in which they are asked.
const (
	Storm    = "storm"        // a new alert above the rate of a storm joins the one storm incident
	Refresh  = "refresh"      // an open incident has the alert
	Ended    = "ended"        // the alert is over and no open incident is known to have it: it opens none
	Overflow = "unmapped-cap" // too many unmapped incidents are open: the alert joins their digest
	Join     = "join"         // an open incident has the key
	Open     = "open"
)

// Alert is what is asked.
type Alert struct {
	// Signal has its canonical labels, entities, type and severity, and no Placement. It is Resolved
	// also for a firing alert whose end came later and was read before it.
	Signal signals.Stored
	// Omitted is how many more alerts the sender left out of the payload. The first alert of a
	// group that is no Beat alone has it, so the sum over the alerts is what the sender had.
	Omitted int
	// Criticality is what the tenant declares for an entity, "" for one that it says nothing of. The
	// priority needs it for the key, which only the correlator knows.
	Criticality func(entity.Ref) string
}

// Correlator is what Key serves.
type Correlator interface {
	// Correlate places a for the tenant of the handle in ctx. It writes nothing of the incident,
	// and an alert that comes again is placed again. The priority is that of the alert alone: who
	// writes the incident takes the Higher. A Placement with no Key says that the alert belongs to
	// no incident. The error is tenants.ErrNoTenant for a ctx with no handle and kernel.ErrInactive
	// once the provider is released; any other means that it cannot tell now.
	Correlate(ctx context.Context, a Alert) (signals.Placement, error)
}

// Fingerprint is the identity of an alert: its row and the sender's own id of it.
func Fingerprint(row, sourceID string) string {
	sum := sha256.Sum256([]byte(row + "\x00" + sourceID))
	return hex.EncodeToString(sum[:16])
}

// Beat reports whether s is the beat of the dead-man watch, which belongs to no incident
// (06-c3-chatops-oncall.md section 8.3).
func Beat(s signals.Signal) bool { return s.Labels["alertname"] == "Watchdog" }

// Higher is the higher of two priorities, P1 to P4, of which "" is below each.
func Higher(a, b string) string {
	if a == "" || b != "" && b < a {
		return b
	}
	return a
}

// Policy says whether an incident on key is investigated by itself: automatic, on-demand or never.
func Policy(key entity.Ref) string {
	if key.Kind() == entity.Storm {
		return "never"
	} else if key.KeyOnly() {
		return "on-demand"
	}
	return "automatic"
}
