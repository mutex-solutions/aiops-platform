// SPDX-License-Identifier: Apache-2.0

// Package incidents is the definition of the incidents of a tenant (00-decisions.md section 4.1;
// 05-c3-pillars.md section 5.3): which are open, on which key and with which alerts, where each one
// stands, its timeline, its investigations, and the gate that is asked before one is investigated.
//
// This file has the key and the gate, record.go what an incident is, event.go what is told of one, and
// condition.go the part for a plugin that finds a condition by itself.
package incidents

import (
	"context"
	"errors"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the incidents key, class -: open provider and consumer (00-decisions.md section 4.1).
var Key = kernel.NewKey[Incidents]("incidents", 0)

// The refusals, beside ErrOpening, and tenants.ErrNoTenant for a call with no handle.
var (
	// ErrNotFound reports that no incident of the tenant is as asked, and by Behind that the change is
	// of none.
	ErrNotFound = errors.New("incidents: there is no such incident")
	// ErrState refuses what the state or the key of the incident does not admit.
	ErrState = errors.New("incidents: the incident is not in a state for this")
	// ErrCaller refuses a request of nobody, or of a caller of another tenant than the handle's.
	ErrCaller = errors.New("incidents: the caller cannot act on the incidents of the tenant")
	// ErrRequest refuses what a person wrote.
	ErrRequest = errors.New("incidents: the request is not valid")
)

// Incident is one incident.
type Incident struct {
	ID string `json:"id"` // letters, digits and hyphens, 60 at most
	// Key is the correlation key that it was opened on. It never changes, and no other open
	// incident of the tenant has it.
	Key entity.Ref `json:"key"`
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
	// Behind returns the alerts of the incident that the change was proposed for, as it has them now:
	// what joined after the change is there too. Row and SourceID name each one as Latest of
	// signals.Registry takes it. The incident may have ended meanwhile, and one that was merged has its
	// alerts with the incident that it was merged into. A rollback is a change of the incident of the
	// change that it undoes. An alert that no sender told of, as that of a control, is not among them, and a change
	// of no incident is ErrNotFound.
	Behind(ctx context.Context, changeID string) ([]Alert, error)

	// Get returns the incident of the id with all that is known of it, one that has ended too, or
	// ErrNotFound.
	Get(ctx context.Context, id string) (Record, error)
	// List returns the incidents that f names, the newest first.
	List(ctx context.Context, f Filter) ([]Record, error)
	// Timeline returns the lines of the incident whose Seq is above after, in their order and 1000 at
	// most.
	Timeline(ctx context.Context, id string, after int) ([]Entry, error)
	// Note writes a line for a plugin that did something for the incident, such as a page.
	Note(ctx context.Context, id, text string) error

	// The rest is what a person asks for, by whichever surface: the caller is the one that identities
	// verified, and the surface has checked the permission incidents.act.

	// Investigate asks for a run, on an incident of any key but a storm, and returns it as it waits.
	// Where one waits already it returns that. It is refused with ErrState for an incident that is
	// investigated now, on which a change is under way, that is escalated, or that has ended.
	Investigate(ctx context.Context, by identities.Caller, id string) (Run, error)
	// Close resolves the incident. fix says what fixed it, and is feedback, or is "".
	Close(ctx context.Context, by identities.Caller, id, fix string) error
	// Merge ends the incident id and gives its alerts to the incident into, which is open. It is the
	// only way in which two incidents become one. A change that waits for an approval on the one that
	// ends is taken back (changes.Changes.Withdraw), and the other one offers the actions again.
	Merge(ctx context.Context, by identities.Caller, id, into string) error
	// Rate records feedback on the incident, one that has ended too. The last of a person counts.
	Rate(ctx context.Context, by identities.Caller, id string, f Feedback) error
}

// Who returns the subject of by, or an error that matches ErrCaller where by is not a caller of the
// tenant.
func Who(tenant string, by identities.Caller) (string, error) {
	if by.Subject() == "" || by.Tenant() != tenant {
		return "", ErrCaller
	}
	return by.Subject(), nil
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
