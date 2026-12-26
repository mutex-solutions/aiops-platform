// SPDX-License-Identifier: Apache-2.0

// Package tenantlifecycle is the definition of the sagas of a tenant and of the hooks on
// which each plugin performs its own step of them (00-decisions.md section 5.6;
// 07-c4-plugin-sdk.md section 3.4; ADR-065 decision 11). At S4a a tenant is made; create,
// suspend and delete as operator actions join the key at S4b.
package tenantlifecycle

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the tenantLifecycle key, class -: open provider and consumer (00-decisions.md
// section 4.1).
var Key = kernel.NewKey[Lifecycle]("tenantLifecycle", 0)

// The hooks, both of access signed. A listener registers with Listen and by no other way.
// The saga runs on the worker role and hears the rows of that role alone, so the row of a
// listener is one.
var (
	// Create is dispatched for a tenant that is made.
	Create = kernel.NewEvent[Step]("tenant/create", kernel.OwnedBy(Key))
	// Purge is dispatched for a tenant that is deleted, from S4b.
	Purge = kernel.NewEvent[Step]("tenant/purge", kernel.OwnedBy(Key))
)

// The errors of the definition.
var (
	// ErrTenantRequired is Status under a context with no tenant handle.
	ErrTenantRequired = errors.New("tenantlifecycle: a tenant handle is required")
	// ErrNotFound is Status of a tenant for which no saga ran.
	ErrNotFound = errors.New("tenantlifecycle: no saga ran for the tenant")
	// ErrID is an id that no tenant is made with.
	ErrID = errors.New("tenantlifecycle: not an id of a new tenant")
	// ErrNoAnswer is a row that declares the hook and that a dispatch did not hear: its
	// fiber was leaving, or its listener is none of Listen.
	ErrNoAnswer = errors.New("tenantlifecycle: the row did not answer")
	// ErrNotYet is what a step returns, or wraps, while something that it rests on is still to come
	// and nothing is wrong with the step itself. The saga waits and asks again, and counts no
	// attempt. In an undo it is an error as any other.
	ErrNotYet = errors.New("tenantlifecycle: what the step rests on is not there yet")
	// ErrInTree refuses a listener in the tree of a tenant, which is mounted once the tenant
	// is there: the Apply of such a row is its step.
	ErrInTree = errors.New("tenantlifecycle: a row in the tree of a tenant hears no saga")
)

// SagaCreate is the Saga of a tenant that is made.
const SagaCreate = "create"

// State is where a saga is.
type State string

const (
	// Creating is a saga whose listeners were not all heard with success yet.
	Creating State = "creating"
	// Undoing is one that used its attempts and asks each listener to undo its step.
	Undoing State = "undoing"
	// Done and Failed are final. A failed saga begins again with the next activation of its
	// provider, for as long as the tenant is one of those that the site wants.
	Done   State = "done"
	Failed State = "failed"
)

// Status is the saga of a tenant that ran last.
type Status struct {
	Saga  string
	State State
	// Attempts is how often the listeners were asked while it was creating, and once it is
	// undoing how often they were asked to undo. One that the process did not finish counts, and
	// one that ended with ErrNotYet does not.
	Attempts int
	// Detail is why the last attempt failed or which row the next one waits for, "" for
	// neither. Behind "; undo: " it says the same of the undo.
	Detail    string
	UpdatedAt time.Time
}

// Lifecycle is what Key serves.
type Lifecycle interface {
	// Status returns the status of the saga of the tenant whose handle ctx carries,
	// ErrTenantRequired with none and ErrNotFound where none ran. Once the provider is
	// released it is kernel.ErrInactive.
	Status(ctx context.Context) (Status, error)
}

var (
	idFormat = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,59}[a-z0-9])?$`)
	reserved = []string{"default", "anonymous", "fake", "admin", "platform"}
	prefixes = []string{"aiops", "kube-", "system"}
)

// CheckID returns an error that matches ErrID for an id that a new tenant cannot have: one
// of another format, or a reserved one (00-decisions.md section 5.1). That a purged id is
// never used again is for the row that keeps the tombstones to say, as an error of its step.
func CheckID(id string) error {
	switch {
	case !idFormat.MatchString(id):
		return fmt.Errorf("%w: %q is not 1 to 61 of a-z, 0-9 and -, with no - at either end", ErrID, id)
	case slices.Contains(reserved, id), slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(id, p) }):
		return fmt.Errorf("%w: %q is reserved", ErrID, id)
	}
	return nil
}
