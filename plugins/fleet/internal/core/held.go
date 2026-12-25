// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// While the database is down the status of agents waits in memory, for maxHeld agents. What does
// not fit is counted; the next poll of its agent brings it again (ADR-068 decision 29).
const maxHeld = 10_000

// registerWait is how long a registration waits for the database, and retryEvery the pause between
// two tries to write what is held.
const registerWait, retryEvery = 2 * time.Second, time.Second

// Started implements fleet.Fleet.
func (v view) Started(ctx context.Context, id, name string, attrs map[string]string) error {
	return v.r.accept(ctx, id, contact{heard: true, local: fleet.Reported(attrs), name: fleet.Text(name)})
}

// Stopped implements fleet.Fleet.
func (v view) Stopped(ctx context.Context, id string) error {
	return v.r.accept(ctx, id, contact{stopped: true})
}

// accept keeps c now, or holds it where the database does not take it in time.
func (r *row) accept(ctx context.Context, id string, c contact) error {
	h, leave, err := r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	if id == "" {
		return fmt.Errorf("%w: no agent id", fleet.ErrInvalid)
	}
	c.at = r.now()
	short, cancel := context.WithTimeout(ctx, registerWait)
	defer cancel()
	err = r.db.InTx(short, func(tx sql.Tx) error { _, err := r.keep(short, tx, id, c); return err })
	switch {
	case errors.Is(err, fleet.ErrNotFound), errors.Is(err, fleet.ErrRevoked):
		r.log.Info("a call of an agent that is not in the fleet is dropped", "agent", id, "error", err)
	case err != nil:
		r.hold(ctx, agentOf{h, id}, c)
	}
	return nil
}

// over returns c with what of older it does not say itself.
func (c contact) over(older contact) contact {
	if c.at.Before(older.at) {
		return older.over(c)
	}
	if !c.heard {
		c.heard, c.local, c.at = older.heard, older.local, older.at
	}
	c.name = cmp.Or(c.name, older.name)
	if c.config == nil {
		c.config, c.of = older.config, cmp.Or(c.of, older.of)
	}
	return c
}

// hold keeps c in memory until the database takes it.
func (r *row) hold(ctx context.Context, a agentOf, c contact) {
	r.mu.Lock()
	older, there := r.held[a]
	full := !there && len(r.held) >= maxHeld
	if there {
		c = c.over(older)
	}
	if !full {
		r.held[a] = c
	}
	r.mu.Unlock()
	if full {
		r.dropped.Record(ctx, 1)
	}
}

// follow writes what is held once the database takes it again.
func (r *row) follow(ctx context.Context) {
	tick := time.NewTicker(retryEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := r.flush(ctx); err != nil && ctx.Err() == nil {
				r.log.Debug("the status of agents is still held", "error", err)
			}
		}
	}
}

// flush writes what is held, in no order, until the first failure: one that would fail for good
// holds nobody up for long.
func (r *row) flush(ctx context.Context) error {
	r.mu.Lock()
	all := make([]agentOf, 0, len(r.held))
	for a := range r.held {
		all = append(all, a)
	}
	r.mu.Unlock()
	for _, a := range all {
		r.mu.Lock()
		c := r.held[a]
		delete(r.held, a)
		r.mu.Unlock()
		of := tenants.With(ctx, a.tenant)
		err := r.db.InTx(of, func(tx sql.Tx) error {
			s, err := sql.Exec(of, tx, getStatus, ofAgent{a.id})
			if there, err := absent(err); err != nil || !there {
				return err
			}
			if s.LastSeen != nil && s.LastSeen.After(c.at) { // it was heard since, and what it said then stands
				c = contact{name: c.name}
			}
			_, err = r.keep(of, tx, a.id, c)
			return err
		})
		if err != nil && !errors.Is(err, fleet.ErrRevoked) && !errors.Is(err, fleet.ErrNotFound) {
			r.hold(of, a, c)
			return err
		}
	}
	return nil
}
