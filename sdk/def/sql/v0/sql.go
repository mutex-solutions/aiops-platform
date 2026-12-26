// SPDX-License-Identifier: Apache-2.0

package sql

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the sql key, class P: provider-bound and with an open consumer side
// (00-decisions.md:214; ADR-064 decision 8).
var Key = kernel.NewKey[DB]("sql", 0, kernel.ProviderBound())

// PlatformKey is the platformSql key, class PC: provider-bound and consumer-bound
// (00-decisions.md:214; ADR-064 decision 8).
var PlatformKey = kernel.NewKey[Platform]("platformSql", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// Errors of the SQL definition. A provider wraps its own error with these where
// the distinction matters to a caller.
var (
	// ErrCatalog reports an operation, field mapping or catalog that the definition
	// refuses at admission (ADR-064 decisions 20 and 21).
	ErrCatalog = errors.New("sql: invalid catalog")
	// ErrGuardNotHeld reports that the guard of a guarded update did not hold
	// (ADR-064 decision 20).
	ErrGuardNotHeld = errors.New("sql: guard did not hold")
	// ErrNotFound reports that a row addressed by a key does not exist.
	ErrNotFound = errors.New("sql: row not found")
	// ErrLocked reports that another session holds the advisory lock.
	ErrLocked = errors.New("sql: advisory lock is held")
)

// DB is the sql view. InTx runs fn in a transaction under forced row-level
// security, the caller's own database role and the tenant of the call's handle; no
// handle means zero rows (ADR-064 decision 8). fn holds a connection, so it opens no other
// transaction of the plugin: callers that wait for a second one may wait for each other. It
// may call jobs, kv, limiter, secrets and audit, whose transactions are on connections apart.
// SchemaVersion reports the applied version of the caller's schema.
type DB interface {
	InTx(ctx context.Context, fn func(Tx) error) error
	SchemaVersion(ctx context.Context) (int, error)
}

// Platform is the platformSql view. InTx runs fn in a tenant-less transaction on
// the platform tables of the caller's own schema under the caller's own role;
// PlatformTx runs fn in a cross-tenant transaction under the platform role; and
// Lock takes a session-level advisory lock held on a connection of its own until
// the lease ends or the connection drops (ADR-064 decision 8).
type Platform interface {
	InTx(ctx context.Context, fn func(Tx) error) error
	PlatformTx(ctx context.Context, fn func(Tx) error) error
	Lock(ctx context.Context, key int64) (Lease, error)
}

// Lease is one held advisory lock. It ends with Release, when its context ends, when its
// provider or its holder unloads, and when its connection drops. Done is closed once it has
// ended; a provider asks the connection for a sign of life every few seconds. Check asks it
// now, for a holder about to do what no other may: an answer that does not come ends the
// lease, and Check of a lease that has ended returns kernel.ErrInactive, as Release does.
type Lease interface {
	Done() <-chan struct{}
	Check(ctx context.Context) error
	Release(ctx context.Context) error
}
