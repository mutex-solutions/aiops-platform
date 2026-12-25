// SPDX-License-Identifier: Apache-2.0

// Package plugininventory is the definition of the read-only view of what a process runs:
// each row with its plugin, version, runtime, scope and state, what it waits for, its health,
// its effects and who signed it (00-decisions.md:222; 03-c3-kernel.md:70;
// 08-profiles-roadmap-adrs.md §1.5). It changes nothing; pluginManager does.
package plugininventory

import (
	"context"
	"errors"
	"slices"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the pluginInventory key, class -: open provider and consumer (00-decisions.md:222).
var Key = kernel.NewKey[Inventory]("pluginInventory", 0)

// ErrNotFound is the error of Inspect for a row that List does not list.
var ErrNotFound = errors.New("plugininventory: no such row is mounted")

// The runtimes of a row (07-c4-plugin-sdk.md section 2). A group runs no plugin and has none.
const (
	RuntimeInproc = "inproc"
	RuntimeRemote = "remote"
)

// Row is one mounted row as it is now.
type Row struct {
	ID     string `json:"id"`     // the composed id
	Plugin string `json:"plugin"` // "<owner>/<name>", "core:group" or "core:include"
	// Version and Runtime are those of the plugin, "" for a group.
	Version string `json:"version"`
	Runtime string `json:"runtime"`
	// Origin is the id of the installed artifact that inserted the row, "" for none, and
	// Signer who vouched for the artifact: the id of a key, "unsigned", or "" where no
	// installed artifact brings the row or its plugin, whose signature is that of the
	// distribution.
	Origin string            `json:"origin"`
	Signer string            `json:"signer"`
	Scope  composition.Scope `json:"scope"`
	State  kernel.State      `json:"state"`
	// Fiber is the id of the fiber of the row, 0 while it has none. A replaced row has a new
	// fiber. Activations is how often the fiber became ACTIVE: the activation that the
	// provider found counts, and an earlier one that it did not see does not. The two tell
	// one activation from the next, which the epoch of the kernel would (ADR-059, the
	// addition of 2026-12-23).
	Fiber       uint64 `json:"fiber"`
	Activations uint64 `json:"activations"`
	// WaitsFor are the keys, sorted, that a row that is not ACTIVE needs and that no ACTIVE
	// row provides to it.
	WaitsFor []string `json:"waitsFor,omitempty"`
	// Reason is why a row FAILED, or what one waits for that WaitsFor does not say: its
	// group, the durable leader, a provider that does not admit it yet. "" for none.
	Reason string `json:"reason,omitempty"`
	// Health is the most severe answer of the probes of the row, "" for a row with none. It
	// is not State: a failed row by health is ACTIVE (07-c4-plugin-sdk.md section 3.3).
	Health  health.Status `json:"health,omitempty"`
	Effects []string      `json:"effects,omitempty"` // the labels of what the fiber holds, in their order
	// Departures are what a harness departs from in its contract (S8a); no other row has any.
	Departures []string `json:"departures,omitempty"`
}

// Clone returns a copy that shares nothing with r.
func (r Row) Clone() Row {
	r.WaitsFor, r.Effects, r.Departures = slices.Clone(r.WaitsFor), slices.Clone(r.Effects), slices.Clone(r.Departures)
	return r
}

// Inventory is what Key serves. Each value it returns is a copy.
type Inventory interface {
	// List returns every mounted row, one of a generation that is being applied included,
	// parents before children. A row that is composed and not mounted is none
	// (composition.Generation.Unmounted). It asks the probes, so it may take health.Deadline.
	// It returns the error of ctx, or kernel.ErrInactive once the provider is released.
	List(ctx context.Context) ([]Row, error)
	// Inspect returns the row of that id as List does, or ErrNotFound.
	Inspect(ctx context.Context, row string) (Row, error)
}
