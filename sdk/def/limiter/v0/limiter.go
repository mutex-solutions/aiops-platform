// SPDX-License-Identifier: Apache-2.0

// Package limiter is the definition of the limits of a tenant (00-decisions.md:213;
// 03-c3-kernel.md §8.2; ADR-064 decision 15). Money and concurrency are leases, which hold
// over every replica and outlive a process that is killed. A rate on a hot path is a bucket
// in the memory of each replica, sized at its share of the rate.
package limiter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the limiter key, class -: open provider and consumer (00-decisions.md:213).
var Key = kernel.NewKey[Limiter]("limiter", 0)

// Errors of the limiter definition.
var (
	// ErrLimit refuses a lease that would take the tenant past the limit.
	ErrLimit = errors.New("limiter: the limit is reached")
	// ErrTenantRequired refuses a lease under a context that carries no tenant handle.
	ErrTenantRequired = errors.New("limiter: a tenant handle is required")
	// ErrRequest refuses a request, a rate or a used amount that is malformed.
	ErrRequest = errors.New("limiter: invalid request")
	// ErrEnded is the answer to the release of a lease that ended before it: nothing
	// renewed it for a term, since its process hung or its store was away for longer, and
	// another replica gave it back. Until then two holders may have had the last unit.
	ErrEnded = errors.New("limiter: the lease has ended")
)

// MaxLimit is the highest Limit of a request, and the highest Limit and Burst of a rate.
const MaxLimit = math.MaxInt64 / 2

// Request asks for Amount units of the lease Name, while the tenant holds at most Limit of
// them. The units are the caller's own: runs, tokens, micro-USD. A name belongs to the
// tenant and not to the caller, so two plugins that use one name share one lease. A daily
// budget is a name with the day in it, so nothing resets it.
type Request struct {
	Name   string
	Amount int64
	// Limit is read at each request: a lower one refuses the next request and takes nothing
	// from the leases that are held.
	Limit int64
	// Keep leaves the whole amount charged when the lease ends without a Release, for money
	// that may have been spent. Without it the amount is given back.
	Keep bool
}

const maxName = 512 // bytes

var errName = fmt.Errorf("%w: a name is required, 1 to %d bytes of UTF-8 with no control character", ErrRequest, maxName)

func badName(name string) bool {
	return name == "" || len(name) > maxName || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl)
}

// Validate checks what every provider refuses with ErrRequest.
func (r Request) Validate() error {
	switch {
	case badName(r.Name):
		return errName
	case r.Amount <= 0 || r.Limit < 0 || r.Limit > MaxLimit:
		return fmt.Errorf("%w: amount %d of limit %d of %q", ErrRequest, r.Amount, r.Limit, r.Name)
	}
	return nil
}

// Lease is one granted request.
type Lease interface {
	// Release ends the lease and leaves used units charged: 0 for a run slot, the spend for
	// a budget. used is from 0 to Amount. A second Release does nothing. After an error that
	// is no error of this definition the provider goes on trying, until the lease has ended.
	Release(ctx context.Context, used int64) error
}

// Rate is the rate of a tenant over every replica: Limit units in each Per, and at most
// Burst at once. Each replica serves its share of both.
type Rate struct {
	Limit int64
	Per   time.Duration
	Burst int64
}

// Validate checks what every provider refuses with ErrRequest in an Allow of n units.
func (r Rate) Validate(name string, n int64) error {
	switch {
	case badName(name):
		return errName
	case r.Limit <= 0 || r.Limit > MaxLimit || r.Per <= 0 || r.Burst <= 0 || r.Burst > MaxLimit:
		return fmt.Errorf("%w: rate of %d in %s with a burst of %d of %q", ErrRequest, r.Limit, r.Per, r.Burst, name)
	case n <= 0 || n > r.Burst:
		return fmt.Errorf("%w: %d units of a burst of %d of %q", ErrRequest, n, r.Burst, name)
	}
	return nil
}

// Limiter is the limiter view. Every method returns kernel.ErrInactive once the provider is
// released.
type Limiter interface {
	// Acquire takes a lease for the tenant of ctx, or returns ErrLimit and takes nothing. It
	// does not wait. The lease ends with its Release, or with the fiber of c, whose effect it
	// is. The provider renews it until then: when the process is killed, or when the provider
	// unloads before c does, it ends within the term of the provider's config.
	//
	// A provider that keeps an audit chain appends a record of a kept amount that nobody
	// released, which may be in the commit of a later Acquire of the name. So a caller whose own
	// transaction of sql has appended to the chain of the tenant ends it first.
	Acquire(c *kernel.Context, ctx context.Context, r Request) (Lease, error)
	// Allow takes n units of the bucket name and reports whether this replica had them. The
	// bucket is that of the tenant of ctx, or one for the callers with no tenant.
	Allow(ctx context.Context, name string, r Rate, n int64) (bool, error)
}
