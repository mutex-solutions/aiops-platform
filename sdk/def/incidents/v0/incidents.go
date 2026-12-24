// SPDX-License-Identifier: Apache-2.0

// Package incidents is the definition of the incidents of a tenant (00-decisions.md section 4.1;
// 05-c3-pillars.md section 5.3): which are open, on which key and with which alerts, and the gate
// that is asked before one is investigated.
package incidents

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the incidents key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Incidents]("incidents", 0)

// ErrNotFound reports that no open incident is as asked.
var ErrNotFound = errors.New("incidents: there is no such open incident")

// Incident is one incident.
type Incident struct {
	ID string
	// Key is the correlation key that it was opened on. It never changes, and no other open
	// incident of the tenant has it.
	Key entity.Ref
}

// Incidents is what Key serves. An incident is open until it is resolved or merged into another
// one. A call is for the tenant of the handle in ctx: with none it returns tenants.ErrNoTenant, and
// kernel.ErrInactive once the provider is released.
type Incidents interface {
	Conditions
	// Holding returns the open incident that has an alert with the fingerprint, or ErrNotFound.
	Holding(ctx context.Context, fingerprint string) (Incident, error)
	// On returns the open incident on key, or ErrNotFound.
	On(ctx context.Context, key entity.Ref) (Incident, error)
	// CountOpen returns how many open incidents have a key of the kind.
	CountOpen(ctx context.Context, kind entity.Kind) (int, error)
}

// Investigation is what a listener of Investigate learns.
type Investigation struct{ Incident Incident }

// Verdict is what a listener of Investigate says.
type Verdict string

// The verdicts, the loosest first.
const (
	Allow Verdict = "allow"
	Deny  Verdict = "deny"
)

// Investigate is asked before each run that investigates an incident, whoever wants it. A denial
// withholds the run and never the page, on which no hook is (00-decisions.md section 2.1 row 5).
var Investigate = gate.New[Investigation]("incident/investigate", Key, []Verdict{Allow, Deny})
