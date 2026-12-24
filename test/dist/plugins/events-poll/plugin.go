// SPDX-License-Identifier: Apache-2.0

// Package eventspoll is the second allowed provider of events, in the test distribution and
// the test release alone (ADR-064 decision 12). It writes the outbox of the definition,
// events.Outbox, as aiops/events-outbox does and differs from it in the relay: this one
// reads the outbox every 200 ms and calls the subscribers itself, with no doorbell and no
// job. It imports nothing of the provider that it replaces.
package eventspoll

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/events-poll"

// Config is the row config.
type Config struct {
	// Every is the time between two reads of the outbox.
	Every time.Duration `json:"every" default:"200ms"`
	// Retain is how long the outbox keeps an event that no subscriber waits for.
	Retain time.Duration `json:"retain" default:"5m"`
}

const (
	// minRetain is longer than any pause between two passes: a purge by another process can
	// end the registration of a subscriber that is live here, and the next pass has to find
	// the events that it then waits for.
	minRetain  = 30 * time.Second
	sweepEvery = time.Minute
	// workers is how many subscriptions this process delivers to at a time.
	// ponytail: a handler that hangs holds one of them, and workers of these hold up the
	// rest; events-outbox has the queue of jobs for that.
	workers = 8
	// slice is how long a worker stays with one subscription that has more events.
	slice = time.Second
	// first and longest bound the wait after a failure, which doubles with each in a row.
	first, longest = 200 * time.Millisecond, 10 * time.Second
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(tenants.MintKey), kernel.Need(launch.ModuleTableKey),
		kernel.Need(launch.DrainedKey), kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{events.Key},
	Durable:  durable.Spec{DefinitionOwned: []durable.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}},
	Validate: func(cfg *Config) error {
		if cfg.Every <= 0 || cfg.Retain < minRetain {
			return errors.New("events-poll: every must be positive, and retain at least 30s")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := &row{act: c, cfg: *cfg, log: kernel.LoggerKey.Of(c).For(c), drv: driver.DriverKey.Of(c), modules: launch.ModuleTableKey.Of(c),
			mint: tenants.MintKey.Of(c), queue: make(chan task), live: map[liveKey]*subscriber{}}
		if err := events.Key.ProvideFor(c, func(caller *kernel.Context) events.Events { return &view{r, caller} }); err != nil {
			return err
		}
		if err := launch.DrainedKey.Of(c).Register(c, events.Key, r.drained); err != nil {
			return err
		}
		c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(w *kernel.Context) error {
			return durable.Key.Of(w).Declare(w, durable.KindEvents, r.reconcile)
		})
		for range workers {
			c.Go("events-poll worker", r.work)
		}
		c.Go("events-poll relay", r.relay)
		return nil
	},
})

type row struct {
	act     *kernel.Context
	cfg     Config
	log     *slog.Logger
	drv     driver.Driver
	modules launch.ModuleTable
	mint    tenants.Mint
	queue   chan task // from the relay to a worker that is free

	mu   sync.Mutex
	live map[liveKey]*subscriber
}

// topicKey is what a subscription is keyed by beside its tenant.
type topicKey struct{ scope, topic string }

// liveKey is what a live subscriber is keyed by: the tree of a tenant, whose events alone it gets, ""
// for a row of the process.
type liveKey struct {
	tree string
	topicKey
}

// subscriber is one live registration.
type subscriber struct {
	c *kernel.Context
	h events.Handler
	// at is where each subscription of it stands, by id. The mutex of the row guards it. One
	// that comes back is another subscriber, and waits for nothing.
	at map[string]*pause
	// held ends the work that holds the subscriber, under the same mutex.
	held map[*context.CancelCauseFunc]struct{}
}

// pause is what the relay leaves alone for a while.
type pause struct {
	busy     bool // a worker has it
	failures int  // in a row
	until    time.Time
}

func (p *pause) waits() bool { return p != nil && (p.busy || time.Now().Before(p.until)) }

// fail counts a failure and returns the wait after it.
func (p *pause) fail() time.Duration {
	d := min(first<<min(p.failures, 10), longest)
	p.failures++
	p.until = time.Now().Add(d)
	return d
}

// head is the lowest event that a subscription has not acknowledged, or a subscription that
// is to be made, which has no id.
type head struct{ Tenant, Subscription, Scope, Topic string }

// task is a head that a worker delivers from, with the subscriber that claimed it.
type task struct {
	head
	s *subscriber
	p *pause // busy until the worker gives it back
}

// view is the events view of one consumer.
type view struct {
	r *row
	c *kernel.Context
}

// scope is that of the consumer's row: a plugin, or an artifact that instantiates one.
func (v *view) scope() (string, error) {
	entry, _ := kernel.EntryOf(v.c)
	origin, _ := loader.OriginScope.From(v.c)
	info, ok := v.r.modules.Lookup(entry, origin)
	if !ok || info.Scope == "" {
		return "", errors.New("events-poll: the module table names no scope for the caller")
	}
	return info.Scope, nil
}

func (v *view) EmitTx(tx sql.Tx, event events.Event) error {
	leave, ok := v.r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	switch {
	case tx == nil:
		return fmt.Errorf("%w: EmitTx needs a transaction", events.ErrInvalidSpec)
	case events.CheckTopic(event.Topic) != nil:
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx):
		return events.ErrRule4
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	return v.r.drv.As(tx, func(ctx context.Context) error {
		_, err := v.r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.emit($1, $2, $3)", scope, event.Topic, append([]byte{}, event.Payload...))
		return err
	})
}

func (v *view) Subscribe(c *kernel.Context, topic string, h events.Handler) error {
	leave, ok := v.r.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	switch {
	case events.CheckTopic(topic) != nil:
		return events.ErrTopicRequired
	case h == nil:
		return fmt.Errorf("%w: nil handler", events.ErrInvalidSpec)
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.c)
	k := liveKey{tree.Tenant(), topicKey{scope, topic}}
	if err := v.r.register(c.Std(), []topicKey{k.topicKey}); err != nil {
		return err
	}
	s := &subscriber{c: c, h: h, at: map[string]*pause{}, held: map[*context.CancelCauseFunc]struct{}{}}
	if err := c.Effect("events:"+topic, func() (kernel.Disposer, error) {
		v.r.mu.Lock()
		defer v.r.mu.Unlock()
		if v.r.live[k] != nil {
			return nil, fmt.Errorf("%w: %s to %s", events.ErrSubscribed, scope, topic)
		}
		v.r.live[k] = s
		return func(context.Context) error {
			v.r.mu.Lock()
			defer v.r.mu.Unlock()
			delete(v.r.live, k)
			return nil
		}, nil
	}); err != nil {
		return err
	}
	c.Go("events held:"+topic, func(std context.Context) error {
		<-std.Done()
		v.r.letGo(s)
		return nil
	})
	return nil
}

func (v *view) Drained(ctx context.Context) (bool, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return false, kernel.ErrInactive
	}
	defer leave()
	return v.r.drained(ctx)
}

// drained takes no lease on the row, since the launcher asks a last time from the disposer
// of the registration, when the row has quiesced (ADR-064 decision 30).
func (r *row) drained(ctx context.Context) (empty bool, err error) {
	err = r.drv.Maintain(ctx, func(tx sql.Tx) error {
		return r.drv.Pgx(tx).QueryRow(ctx, "SELECT events_outbox.drained()").Scan(&empty)
	})
	return empty && err == nil, err
}

// reconcile purges the subscriptions and acknowledgements of a scope in the tenant of ctx.
// The scope stays registered for the topics that it has a live subscriber for.
func (r *row) reconcile(ctx context.Context, op durable.Operation, scope string) error {
	if op != durable.OpPurge {
		return nil // a namespace of theirs is rows alone
	}
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return events.ErrTenantRequired
	}
	return r.holding(ctx, func(k topicKey) bool { return k.scope == scope }, func(ctx context.Context, live []topicKey) error {
		_, topics := split(live)
		return r.exec(ctx, "SELECT events_outbox.purge($1, $2)", scope, topics)
	})
}

// exec runs one statement in a transaction of the tenant of ctx, under the plugin role.
func (r *row) exec(ctx context.Context, query string, args ...any) error {
	return r.drv.InTx(ctx, func(tx sql.Tx) error {
		_, err := r.drv.Pgx(tx).Exec(ctx, query, args...)
		return err
	})
}

// register records that each of keys subscribes, in every tenant.
func (r *row) register(ctx context.Context, keys []topicKey) error {
	scopes, topics := split(keys)
	return r.exec(ctx, "SELECT events_outbox.register(l.scope, l.topic) FROM unnest($1::text[], $2::text[]) AS l(scope, topic)", scopes, topics)
}

// errLeaves ends the work that holds a subscriber which unloads.
var errLeaves = errors.New("a subscriber unloads")

// unloadGrace is how long work that holds a subscriber may go on once that unloads. A database
// that does not answer would hold it past its drain deadline, and the process with it.
const unloadGrace = 3 * time.Second

// hold registers end, which ends work that has a lease on s. The mutex of the row is held.
func (s *subscriber) hold(end *context.CancelCauseFunc) {
	s.held[end] = struct{}{}
	if s.c.Std().Err() != nil {
		(*end)(errLeaves) // its unload may have passed over this
	}
}

func (r *row) drop(s *subscriber, end *context.CancelCauseFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(s.held, end)
}

// letGo waits until nothing holds s, which unloads, and ends what still does after the grace.
func (r *row) letGo(s *subscriber) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for until := time.Now().Add(unloadGrace); ; <-tick.C {
		r.mu.Lock()
		over := len(s.held) == 0 || time.Now().After(until)
		if over {
			for end := range s.held {
				(*end)(errLeaves)
			}
		}
		r.mu.Unlock()
		if over {
			return
		}
	}
}

// holding runs fn with the live subscribers that pick chooses, sorted, each held by a lease
// on its fiber: none of them unloads meanwhile, so none can be purged as one that left. One
// that unloads ends the context of fn after a grace.
func (r *row) holding(ctx context.Context, pick func(topicKey) bool, fn func(context.Context, []topicKey) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var live []topicKey
	r.mu.Lock()
	for k, s := range r.live {
		if !pick(k.topicKey) {
			continue
		}
		if end, ok := s.c.Enter(); ok {
			live = append(live, k.topicKey)
			defer end()
			s.hold(&cancel)
			defer r.drop(s, &cancel)
		}
	}
	r.mu.Unlock()
	// Two processes register the same rows, in one order.
	slices.SortFunc(live, func(a, b topicKey) int { return cmp.Or(cmp.Compare(a.scope, b.scope), cmp.Compare(a.topic, b.topic)) })
	err := fn(ctx, slices.Compact(live))
	if err != nil && errors.Is(context.Cause(ctx), errLeaves) {
		return errLeaves
	}
	return err
}

// split returns the two arrays that the functions of the outbox take, neither of them NULL.
func split(keys []topicKey) (scopes, topics []string) {
	scopes, topics = []string{}, []string{}
	for _, k := range keys {
		scopes, topics = append(scopes, k.scope), append(topics, k.topic)
	}
	return scopes, topics
}

// relay makes a pass at every tick. No failure ends it.
func (r *row) relay(std context.Context) error {
	tick := time.NewTicker(r.cfg.Every)
	defer tick.Stop()
	var last pause                // of the relay itself
	failed := map[string]*pause{} // by tenant
	for swept := time.Now(); ; {
		select {
		case <-std.Done():
			return nil
		case <-tick.C:
		}
		if last.waits() {
			continue
		}
		if time.Since(swept) >= sweepEvery {
			swept = time.Now()
			if err := r.sweep(std); err != nil && std.Err() == nil { // which holds up no delivery
				r.log.Warn("the sweep of the outbox failed and runs again", "in", sweepEvery, "error", err)
			}
		}
		if err := r.pass(std, failed); err == nil {
			last = pause{}
		} else if std.Err() == nil {
			r.log.Warn("a pass over the outbox failed and runs again", "in", last.fail(), "error", err)
		}
	}
}

func (r *row) sweep(ctx context.Context) error {
	return r.drv.Maintain(ctx, func(tx sql.Tx) error {
		_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.sweep(make_interval(secs => $1))", r.cfg.Retain.Seconds())
		return err
	})
}

// pass registers the live subscribers of this process again, makes the subscriptions that
// are missing and gives each one that has an event due to a worker. A tenant that fails is
// left alone for a while and holds up no other.
func (r *row) pass(ctx context.Context, failed map[string]*pause) error {
	var live []topicKey
	err := r.holding(ctx, func(topicKey) bool { return true }, func(ctx context.Context, all []topicKey) error {
		if live = all; len(live) == 0 {
			return nil
		}
		return r.register(ctx, live)
	})
	switch {
	case errors.Is(err, errLeaves): // the next pass is for the others
		return nil
	case err != nil:
		return err
	case len(live) == 0:
		return nil // as on a role whose rows only emit
	}
	missing, err := r.list(ctx, "SELECT tenant_id, '', scope, topic FROM events_outbox.missing()")
	if err != nil {
		return err
	}
	for _, m := range missing {
		if failed[m.Tenant].waits() {
			continue
		}
		err := r.as(ctx, m.Tenant, func(ctx context.Context) error {
			return r.exec(ctx, "SELECT events_outbox.subscribe($1, $2)", m.Scope, m.Topic)
		})
		if err == nil {
			delete(failed, m.Tenant)
		} else if ctx.Err() == nil {
			if failed[m.Tenant] == nil {
				failed[m.Tenant] = &pause{}
			}
			r.log.Warn("the relay leaves a tenant alone for a while", "tenant", m.Tenant, "for", failed[m.Tenant].fail(), "error", err)
		}
	}
	scopes, topics := split(live)
	due, err := r.list(ctx, "SELECT tenant_id, subscription_id::text, scope, topic FROM events_outbox.due($1, $2)", scopes, topics)
	if err != nil {
		return err
	}
	rand.Shuffle(len(due), func(i, j int) { due[i], due[j] = due[j], due[i] }) // no subscription is always the last
	for _, h := range due {
		t, ok := r.claim(h)
		if !ok {
			continue
		}
		select {
		case r.queue <- t:
		default: // no worker is free
			r.release(t, nil)
		}
	}
	return ctx.Err()
}

// list runs a query of the relay over every tenant, under the maintenance role.
func (r *row) list(ctx context.Context, query string, args ...any) (out []head, err error) {
	err = r.drv.Maintain(ctx, func(tx sql.Tx) error {
		rows, err := r.drv.Pgx(tx).Query(ctx, query, args...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[head])
		return err
	})
	return out, err
}

// as runs fn under the handle of a tenant.
func (r *row) as(ctx context.Context, tenant string, fn func(context.Context) error) error {
	h, err := r.mint.Mint(tenant)
	if err != nil {
		return err
	}
	return fn(tenants.With(ctx, h))
}

// claim marks a subscription busy, and reports false when it is, or waits, or has no live
// subscriber here.
func (r *row) claim(h head) (task, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := topicKey{h.Scope, h.Topic}
	s := cmp.Or(r.live[liveKey{h.Tenant, k}], r.live[liveKey{"", k}])
	if s == nil || s.at[h.Subscription].waits() {
		return task{}, false
	}
	p := s.at[h.Subscription]
	if p == nil {
		p = &pause{}
		s.at[h.Subscription] = p
	}
	p.busy = true
	return task{h, s, p}, true
}

// release gives a subscription back, which waits after a failure.
func (r *row) release(t task, err error) (wait time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.p.busy = false
	if err != nil {
		wait = t.p.fail()
	}
	return wait
}

// work delivers to the subscriptions that the relay hands over, one after the other.
func (r *row) work(std context.Context) error {
	for {
		select {
		case <-std.Done():
			return nil
		case t := <-r.queue:
			err := r.as(std, t.Tenant, func(ctx context.Context) error { return r.deliver(ctx, t) })
			if wait := r.release(t, err); err != nil && std.Err() == nil {
				r.log.Warn("an event was not delivered and is tried again", "topic", t.Topic, "scope", t.Scope, "tenant", t.Tenant, "in", wait, "error", err)
			}
		}
	}
}

// deliver calls the subscriber with the head of its subscription, acknowledges it and goes
// on to the event behind it for a slice. ctx carries the handle of the tenant. The handler
// runs under a lease on the subscriber, on a context that ends with the unload of the
// subscriber, which that of this row takes with it.
// ponytail: two processes with a live subscriber of one scope both deliver an event, which
// at least once allows; a claim in the outbox would end that.
func (r *row) deliver(ctx context.Context, t task) error {
	leave, ok := t.s.c.Enter()
	if !ok {
		return nil
	}
	defer leave()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r.mu.Lock()
	t.s.hold(&cancel)
	r.mu.Unlock()
	defer r.drop(t.s, &cancel)
	unloads := t.s.c.Std()
	handle, _ := tenants.FromContext(ctx)
	for until := time.Now().Add(slice); time.Now().Before(until) && unloads.Err() == nil && ctx.Err() == nil; {
		e, err := r.next(ctx, t.head)
		if e == nil {
			return err
		}
		if err := call(events.Delivered(tenants.With(unloads, handle)), t.s.h, *e); err != nil {
			if unloads.Err() != nil {
				return nil // which is no failure of the subscriber
			}
			return fmt.Errorf("event %s: %w", e.ID, err)
		}
		if err := r.exec(ctx, "SELECT events_outbox.ack($1::uuid, $2)", t.Subscription, e.Seq); err != nil {
			return err
		}
		r.mu.Lock()
		t.p.failures = 0
		r.mu.Unlock()
	}
	return nil
}

// next reads the lowest event that a subscription has not acknowledged, and nil when it
// waits for none or was purged.
func (r *row) next(ctx context.Context, h head) (*events.Event, error) {
	e := &events.Event{Topic: h.Topic}
	err := r.drv.InTx(ctx, func(tx sql.Tx) error {
		return r.drv.Pgx(tx).QueryRow(ctx, `SELECT h.event_id::text, h.seq, h.payload
			FROM events_outbox.subscription s CROSS JOIN LATERAL (
				SELECT o.event_id, o.seq, o.payload FROM events_outbox.outbox o
				WHERE o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq > s.acked_through
					AND NOT EXISTS (SELECT 1 FROM events_outbox.ack a WHERE a.subscription_id = s.id AND a.seq = o.seq)
				ORDER BY o.seq LIMIT 1) h
			WHERE s.id = $1`, h.Subscription).Scan(&e.ID, &e.Seq, &e.Payload)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// call runs the handler of a subscriber. A panic is a failed delivery.
func call(ctx context.Context, h events.Handler, e events.Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the handler panicked: %v", p)
		}
	}()
	return h(ctx, e)
}
