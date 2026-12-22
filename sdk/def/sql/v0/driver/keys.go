// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var (
	ErrMigration = errors.New("driver: migration refused")
	ErrRLS       = errors.New("driver: row-level security refused")
)

var DriverKey = kernel.NewKey[Driver]("sqlDriver", 0, kernel.ProviderBound(), kernel.ConsumerBound())

var MigrationKey = kernel.NewKey[MigrationSQL]("migrationSql", 0, kernel.ProviderBound(), kernel.ConsumerBound())

type Listener interface {
	WaitForNotification(ctx context.Context) (*pgconn.Notification, error)
	Close(ctx context.Context) error
}

type Driver interface {
	Pgx(tx sql.Tx) pgx.Tx
	// As runs fn in tx under the role and the schema of the participant, and gives those of
	// the caller back. ctx is the context of the transaction, with its deadline: a statement
	// of fn that takes another waits for a lock longer than the transaction may.
	As(tx sql.Tx, fn func(ctx context.Context) error) error
	InTx(ctx context.Context, fn func(sql.Tx) error) error
	// Pool and Maintain answer until the provider is released, also while it quiesces with
	// the participant, whose disposer asks Drained() through them (ADR-064 decision 30).
	Pool(ctx context.Context) (*pgxpool.Pool, error)
	Listen(ctx context.Context, channel string) (Listener, error)
	Maintain(ctx context.Context, fn func(sql.Tx) error) error
}

type MigrationSQL interface {
	RoleTx(ctx context.Context, fn func(pgx.Tx) error) error
	MigrationTx(ctx context.Context, schema string, fn func(pgx.Tx) error) error
}

// finishBound bounds a COMMIT or ROLLBACK, which run on no context of the caller. It is
// the default drain deadline of the launcher (boot/limits.go).
const finishBound = 10 * time.Second

// Finish runs end, the Commit or the Rollback of a transaction. The unload cancels the
// context of a call that its owner made: an admitted commit still runs to its end, and a
// rollback leaves the connection to the pool (ADR-064 decision 25).
func Finish(ctx context.Context, end func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishBound)
	defer cancel()
	return end(ctx)
}

type leaseKey struct{}

// WithLease requires the owning session to survive a platform or migration
// transaction. The context conveys no privilege to open such a transaction.
func WithLease(ctx context.Context, lease sql.Lease) context.Context {
	return context.WithValue(ctx, leaseKey{}, lease)
}

// LeaseOf returns the session guard requested by WithLease, if any.
func LeaseOf(ctx context.Context) sql.Lease {
	l, _ := ctx.Value(leaseKey{}).(sql.Lease)
	return l
}

// AcquireLease takes a session lock in PostgreSQL's bigint namespace. Before
// returning it, drain prior transactions via the separate two-integer namespace.
// If acquisition fails the caller must discard the connection, not pool it.
func AcquireLease(ctx context.Context, conn *pgx.Conn, key int64) error {
	var got bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&got); err != nil {
		return err
	}
	if !got {
		return sql.ErrLocked
	}
	_, err := conn.Exec(ctx, "SELECT pg_advisory_xact_lock($1,$2)", int32(key>>32), int32(key))
	return err
}

// Fence holds a shared transaction lock through COMMIT or ROLLBACK. A new
// session cannot finish acquiring the same lease until this transaction ends.
func Fence(ctx context.Context, tx pgx.Tx, key int64) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock_shared($1,$2)", int32(key>>32), int32(key))
	return err
}
