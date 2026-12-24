// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Event is one event of the ledger of the kernel with the moment it was received, which the
// kernel does not record: what an observer of the root writes, in the order of Sequence.
type Event struct {
	Sequence uint64       `json:"sequence"`
	Fiber    uint64       `json:"fiber"`
	Plugin   string       `json:"plugin"`
	Kind     string       `json:"kind"`
	From     kernel.State `json:"from,omitempty"`
	State    kernel.State `json:"state,omitempty"`
	Label    string       `json:"label,omitempty"`
	At       time.Time    `json:"at"`
}

// Received is the event e at the moment at.
func Received(e kernel.LedgerEvent, at time.Time) Event {
	return Event{Sequence: e.Sequence, Fiber: e.Fiber, Plugin: e.Plugin, Kind: e.Kind, From: e.From, State: e.State, Label: e.Label, At: at}
}

// Fiber is what a restart did to one fiber that it unloaded. A moment that did not come is
// zero.
type Fiber struct {
	ID        uint64    `json:"id"`
	Plugin    string    `json:"plugin"`
	Unloading time.Time `json:"unloading,omitzero"` // it went UNLOADING
	Drained   time.Time `json:"drained,omitzero"`   // its first effect was disposed; only the ledger of the kernel says it
	Unloaded  time.Time `json:"unloaded,omitzero"`  // the first moment out of UNLOADING
	Active    time.Time `json:"active,omitzero"`    // it was ACTIVE again
	Leases    int       `json:"leases"`             // still open on it at Unloaded, by the count of who holds them
	Held      int       `json:"held"`               // open on it at the request, by the record of the kernel
	Released  time.Time `json:"released,omitzero"`  // the last of those was given back: read by the holder just before it did
	Leaked    bool      `json:"leaked"`             // a drain or a disposer passed its deadline
}

// Fibers reads the fibers that a restart unloaded from the events of the kernel, from the
// request to the next one, in the order in which they began. The kernel has no event for a
// lease, so Leases, Held and Released are for the caller to fill. A child of a restarted
// fiber is disposed and mounted anew with another id: it is one entry, ACTIVE again when its
// successor is. A child that was PENDING, as a When whose key nobody provides, ran nothing that the
// restart could take, and is no entry.
func Fibers(events []Event, requested time.Time) []Fiber {
	var out []*Fiber
	at := map[uint64]*Fiber{}
	var gone []*Fiber // disposed, and waiting for a successor
	for _, e := range events {
		if e.At.Before(requested) {
			continue
		}
		f := at[e.Fiber]
		switch {
		case f == nil && e.Kind == "state" && e.State == kernel.Unloading && e.From == kernel.Pending:
			continue
		case e.Kind == "state" && e.State == kernel.Unloading:
			if f == nil {
				f = &Fiber{ID: e.Fiber, Plugin: e.Plugin, Unloading: e.At}
				at[e.Fiber], out = f, append(out, f)
			}
			f.Active = time.Time{} // once more, before the restart was over
			continue
		case f == nil && e.Kind == "state" && e.State == kernel.Active:
			for i, old := range gone {
				if old.Plugin == e.Plugin {
					f, at[e.Fiber], gone = old, old, append(gone[:i:i], gone[i+1:]...)
					break
				}
			}
		}
		if f == nil {
			continue
		}
		switch {
		case e.Kind == "deadline" && (e.Label == "drain" || e.Label == "dispose"):
			f.Leaked = true
		case e.Kind == "dispose-effect" && f.Drained.IsZero():
			f.Drained = e.At
		case e.Kind == "state":
			if e.From == kernel.Unloading && f.Unloaded.IsZero() {
				f.Unloaded = e.At
			}
			switch e.State {
			case kernel.Active:
				f.Active = e.At
			case kernel.Disposed:
				gone = append(gone, f)
			}
		}
	}
	fibers := make([]Fiber, 0, len(out))
	for _, f := range out {
		fibers = append(fibers, *f)
	}
	return fibers
}
