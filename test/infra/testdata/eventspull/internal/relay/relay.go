// SPDX-License-Identifier: Apache-2.0

// Package relay delivers the events of the outbox: Pull is the relay of one live subscriber.
package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const (
	// Bound is how long a statement may take that an unload of a subscriber waits for.
	Bound = 3 * time.Second
	// slice is how long a subscriber stays with one tenant that has more events.
	slice = time.Second
	// first and longest bound the wait after a failure, which doubles with each in a row.
	first, longest = 200 * time.Millisecond, 10 * time.Second
)

// Relay is what the subscribers of one activation share.
type Relay struct {
	Driver driver.Driver
	Mint   tenants.Mint
	Log    *slog.Logger
	Every  time.Duration // between two looks at the outbox
}

// Exec runs one statement under the plugin role, in a transaction of the tenant of ctx.
func (r *Relay) Exec(ctx context.Context, query string, args ...any) error {
	return r.Driver.InTx(ctx, func(tx sql.Tx) error {
		_, err := r.Driver.Pgx(tx).Exec(ctx, query, args...)
		return err
	})
}

// Register records in the outbox that a scope subscribes to a topic, in every tenant.
func (r *Relay) Register(ctx context.Context, scope, topic string) error {
	return r.Exec(ctx, "SELECT events_outbox.register($1, $2)", scope, topic)
}

// puller is one live subscriber.
type puller struct {
	*Relay
	scope, topic string
	h            events.Handler
	after        map[string]wait // by tenant, "" for a look that failed
}

// wait is how long a tenant is left alone after a failure.
type wait struct {
	until time.Time
	next  time.Duration // the wait after one more failure
}

// due is a tenant that has an event for the subscriber, and its subscription there, which is
// "" while none is made.
type due struct{ Tenant, ID string }

// Pull looks at the outbox and calls h with the events of the topic, those of the tenant tree
// alone where that is not "", until ctx ends, which is that of the subscriber's fiber: its unload
// ends a statement and the context of the handler alike. No failure ends Pull.
func (r *Relay) Pull(ctx context.Context, tree, scope, topic string, h events.Handler) error {
	p := &puller{r, scope, topic, h, map[string]wait{}}
	tick := time.NewTicker(p.Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		var found []due
		p.try(ctx, "", func() (err error) { found, err = p.look(ctx); return err })
		for _, d := range found {
			if tree != "" && d.Tenant != tree {
				continue
			}
			p.try(ctx, d.Tenant, func() error {
				h, err := p.Mint.Mint(d.Tenant)
				if err != nil {
					return err
				}
				return p.deliver(tenants.With(ctx, h), d.ID)
			})
		}
	}
}

// try runs do unless the tenant waits after a failure. A tenant that fails holds up no other.
func (p *puller) try(ctx context.Context, tenant string, do func() error) {
	w := p.after[tenant]
	if ctx.Err() != nil || time.Now().Before(w.until) {
		return
	}
	err := do()
	switch {
	case err == nil:
		delete(p.after, tenant)
	case ctx.Err() == nil: // one that the unload cuts short is no failure
		in := max(w.next, first)
		p.after[tenant] = wait{time.Now().Add(in), min(2*in, longest)}
		p.Log.Warn("a subscriber pulls again after a failure", "topic", p.topic, "scope", p.scope, "tenant", tenant, "in", in, "error", err)
	}
}

// look registers the subscriber again, since a purge that another process ran did not know
// it, and lists the tenants that have an event for it.
func (p *puller) look(ctx context.Context) (found []due, err error) {
	if err := p.Register(ctx, p.scope, p.topic); err != nil {
		return nil, err
	}
	err = p.Driver.Maintain(ctx, func(tx sql.Tx) error {
		rows, err := p.Driver.Pgx(tx).Query(ctx, `SELECT tenant_id, '' FROM events_outbox.missing() WHERE scope = $1 AND topic = $2
			UNION ALL SELECT tenant_id, subscription_id::text FROM events_outbox.due(ARRAY[$1], ARRAY[$2])`, p.scope, p.topic)
		if err != nil {
			return err
		}
		found, err = pgx.CollectRows(rows, pgx.RowToStructByPos[due])
		return err
	})
	return found, err
}

// deliver calls the handler with the events of the subscription id, one after the other in
// the order of seq, and acknowledges each. ctx carries the handle of the tenant, or that of
// the platform, whose events have none (events.Delivered).
func (p *puller) deliver(ctx context.Context, id string) error {
	if id == "" {
		made := (*string)(nil) // stays nil where a purge came between
		if err := p.one(ctx, "SELECT events_outbox.subscribe($1, $2)::text", []any{p.scope, p.topic}, &made); err != nil || made == nil {
			return err
		}
		id = *made
	}
	for until := time.Now().Add(slice); time.Now().Before(until) && ctx.Err() == nil; {
		e := events.Event{Topic: p.topic}
		err := p.one(ctx, `SELECT o.event_id::text, o.seq, o.payload
			FROM events_outbox.subscription s JOIN events_outbox.outbox o ON o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq > s.acked_through
			WHERE s.id = $1::uuid AND NOT EXISTS (SELECT 1 FROM events_outbox.ack a WHERE a.subscription_id = s.id AND a.seq = o.seq)
			ORDER BY o.seq LIMIT 1`, []any{id}, &e.ID, &e.Seq, &e.Payload)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := call(events.Delivered(ctx), p.h, e); err != nil {
			return fmt.Errorf("event %s: %w", e.ID, err)
		}
		// What the handler took stays taken when its subscriber unloads meanwhile: one that
		// left would never acknowledge it, and Drained() would stay false.
		bound, cancel := context.WithTimeout(context.WithoutCancel(ctx), Bound)
		err = p.Exec(bound, "SELECT events_outbox.ack($1::uuid, $2)", id, e.Seq)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// one reads one row under the plugin role, which sees the tenant of ctx alone.
func (p *puller) one(ctx context.Context, query string, args []any, to ...any) error {
	return p.Driver.InTx(ctx, func(tx sql.Tx) error { return p.Driver.Pgx(tx).QueryRow(ctx, query, args...).Scan(to...) })
}

// call runs the handler of a subscriber. A panic is a failed delivery.
func call(ctx context.Context, h events.Handler, e events.Event) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("the handler panicked: %v", v)
		}
	}()
	return h(ctx, e)
}
