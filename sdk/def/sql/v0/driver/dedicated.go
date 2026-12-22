// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// closeBound bounds the goodbye to PostgreSQL. The connection is gone after it either way.
const closeBound = 5 * time.Second

// Dedicated is one connection of its own, for work that is state of a session: a role
// set for good, a LISTEN, an advisory lock. Such a connection never comes from a pool
// and never goes to one (ADR-064 decision 8, "a dedicated connection").
type Dedicated struct {
	mu   sync.Mutex // one user of conn at a time
	conn *pgx.Conn
	life context.Context // ends the session, and wakes who waits for a notification
	end  func()
	once sync.Once
	free func() // gives back the leases on the owners
	err  error
}

// OpenDedicated connects with cfg and runs setup on the connection. The session ends with Close, with ctx or when one of its owners starts to unload; it
// holds a lease on each owner, so the unload returns only once the connection is closed.
func OpenDedicated(ctx context.Context, cfg *pgx.ConnConfig, setup func(context.Context, *pgx.Conn) error, owners ...*kernel.Context) (_ *Dedicated, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	undo := []func(){cancel}
	free := func() {
		for _, fn := range undo {
			fn()
		}
	}
	defer func() {
		if err != nil {
			free()
		}
	}()
	for _, o := range owners {
		leave, ok := o.Enter()
		if !ok {
			return nil, kernel.ErrInactive
		}
		stop := context.AfterFunc(o.Std(), cancel)
		undo = append(undo, func() { stop(); leave() })
	}
	conn, err := pgx.ConnectConfig(life, cfg)
	if err == nil {
		err = setup(life, conn)
	}
	if life.Err() != nil {
		if err = ctx.Err(); err == nil {
			err = kernel.ErrInactive // an owner began to unload
		}
	}
	if err != nil {
		if conn != nil {
			_ = closeConn(conn)
		}
		return nil, err
	}
	s := &Dedicated{conn: conn, life: life, end: cancel, free: free}
	context.AfterFunc(life, func() { _ = s.Close(context.Background()) })
	return s, nil
}

// closeConn gives the advisory locks of the session back before it closes the connection:
// PostgreSQL frees those of a closed one when its backend exits, which no close waits for.
func closeConn(conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), closeBound)
	defer cancel()
	if !conn.IsClosed() {
		_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock_all()") // a lost session holds none
	}
	return conn.Close(ctx)
}

// Done is closed when the session has ended or is about to.
func (s *Dedicated) Done() <-chan struct{} { return s.life.Done() }

// Do runs fn on the connection, alone, and an ended session answers kernel.ErrInactive.
// The end of the session waits for fn, which has a bound of its own: pgx closes a
// connection whose query is cut short, and its locks then stay until the backend exits.
func (s *Dedicated) Do(ctx context.Context, fn func(context.Context, *pgx.Conn) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.life.Err() != nil {
		return kernel.ErrInactive
	}
	err := fn(ctx, s.conn)
	if err != nil && s.life.Err() != nil {
		return kernel.ErrInactive
	}
	return err
}

// WaitForNotification waits for the next notification of a channel that setup listens on,
// or for the end of the session.
func (s *Dedicated) WaitForNotification(ctx context.Context) (n *pgconn.Notification, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.life, cancel)()
	err = s.Do(ctx, func(ctx context.Context, conn *pgx.Conn) error {
		n, err = conn.WaitForNotification(ctx)
		return err
	})
	return n, err
}

// Close ends the session and returns once its locks are free and the connection is closed.
// Its context does not cut that short.
func (s *Dedicated) Close(context.Context) error {
	s.once.Do(func() {
		s.end()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.err = closeConn(s.conn)
		s.free()
	})
	return s.err
}
