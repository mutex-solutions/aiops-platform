// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// leaseCheck is how often a lease asks its session for a sign of life, and how long it
// waits for the answer: a lost session ends the lease within twice that.
const leaseCheck = 5 * time.Second

// Lease is the advisory lock of sql.Platform on a session of its own. It ends with the
// session: with Release, with the context of the call that took it, with the unload of its
// provider or its holder, and when the connection drops (ADR-064 decision 8).
type Lease struct {
	s   *Dedicated
	act *kernel.Context
	key int64
}

// TakeLease connects with cfg as the provider act and takes the lock of key for holder. It
// answers sql.ErrLocked while another session has it.
func TakeLease(ctx context.Context, cfg *pgx.ConnConfig, key int64, act, holder *kernel.Context) (*Lease, error) {
	s, err := OpenDedicated(ctx, cfg, func(ctx context.Context, conn *pgx.Conn) error { return AcquireLease(ctx, conn, key) }, act, holder)
	if err != nil {
		return nil, err
	}
	l := &Lease{s: s, act: act, key: key}
	time.AfterFunc(leaseCheck, l.watch)
	return l, nil
}

func (l *Lease) Done() <-chan struct{} { return l.s.Done() }

func (l *Lease) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.alive()
}

func (l *Lease) Release(ctx context.Context) error {
	ended := l.s.life.Err() != nil
	err := errors.Join(ctx.Err(), l.s.Close(ctx))
	if err == nil && ended {
		return kernel.ErrInactive
	}
	return err
}

func (l *Lease) watch() {
	if l.alive() == nil {
		time.AfterFunc(leaseCheck, l.watch)
	}
}

// alive asks the original session, never a replacement, and ends the lease without an
// answer. No context of a caller reaches the connection: pgx closes one whose query is
// cancelled, and a cancelled call must not cost the lease.
func (l *Lease) alive() error {
	err := l.s.Do(context.Background(), func(ctx context.Context, conn *pgx.Conn) error {
		ctx, cancel := context.WithTimeout(ctx, leaseCheck)
		defer cancel()
		return conn.Ping(ctx)
	})
	if err != nil {
		l.s.end()
		return fmt.Errorf("leadership session lost: %w", errors.Join(kernel.ErrInactive, err))
	}
	return nil
}

// Guard refuses the transaction of a call under WithLease unless the provider act gave the
// lease and its session lives. A provider calls it with tx when the transaction begins,
// which also holds back a successor until tx ends, and without one just before the commit,
// which rolls back work whose lease was lost meanwhile.
func Guard(ctx context.Context, tx pgx.Tx, act *kernel.Context) error {
	want := LeaseOf(ctx)
	if want == nil {
		return nil
	}
	l, ok := want.(*Lease)
	if !ok || l.act != act {
		return kernel.ErrInactive
	}
	if tx != nil {
		if err := Fence(ctx, tx, l.key); err != nil {
			return err
		}
	}
	return l.alive()
}
