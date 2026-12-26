// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the events definition (ADR-064 decision 12).
// It keeps what the outbox namespace keeps: the events with their seq per tenant, and per
// tenant, scope and topic a subscription with its acknowledgements. EmitTx joins a sql.Tx
// through AfterCommit, so a rollback leaves nothing, and RunDue is the relay, which a test
// calls. It imports the standard library, sdk/kernel and driver-free definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ErrNotProvider is what WriteAs returns to a plugin that is no provider of events, where
// a database refuses a role that holds no EXECUTE on the write functions.
var ErrNotProvider = errors.New("events fake: only a provider of events writes the outbox")

type stored struct {
	event  events.Event
	handle tenants.Handle
}

type topicKey struct{ scope, topic string }

type liveKey struct {
	tree string
	topicKey
}

type subscriptionKey struct {
	tenant string
	topicKey
}

// live is one subscriber while its fiber is active, in the tree of a tenant, "" for a row of the
// process. A plugin of tenant scope has one in each tree, which gets the events of that tenant alone.
type live struct {
	liveKey
	c *kernel.Context
	h events.Handler
}

// Fake is the outbox. It outlives its provider's activation, so a provider mounted again
// from the same plugin value finds what the one before left.
type Fake struct {
	calllog.Log

	mu        sync.Mutex
	ids       int
	outbox    map[string][]stored                // by tenant, in seq order
	acks      map[subscriptionKey]map[int64]bool // the subscriptions, each with the seqs it acknowledged
	known     map[topicKey]bool                  // the subscribers, live or not, until a purge of the scope
	live      map[liveKey]*live
	providers map[kernel.Entry]int    // the active providers
	scopes    map[kernel.Entry]string // without moduleTable: a scope per entry
}

// New returns the fake and the plugin that provides events.Key. Each plugin value that
// calls it has a scope of its own, which no test can name; NewWithModules serves a purge.
func New() (*Fake, kernel.Plugin) { return provider() }

// NewWithModules is New with the scope that moduleTable answers for the caller's row, as
// a real provider reads it (ADR-064 decision 3).
func NewWithModules() (*Fake, kernel.Plugin) { return provider(kernel.Need(launch.ModuleTableKey)) }

func provider(modules ...kernel.Dep) (*Fake, kernel.Plugin) {
	f := &Fake{outbox: map[string][]stored{}, acks: map[subscriptionKey]map[int64]bool{}, known: map[topicKey]bool{}, live: map[liveKey]*live{},
		providers: map[kernel.Entry]int{}, scopes: map[kernel.Entry]string{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/events-fake",
		Inject:   modules,
		Provides: []kernel.AnyKey{events.Key},
		Apply: func(c *kernel.Context, _ any) error {
			scope := f.scopeOf
			if len(modules) > 0 {
				table := launch.ModuleTableKey.Of(c)
				scope = func(caller *kernel.Context) (string, error) { return tableScope(table, caller) }
			}
			entry, _ := kernel.EntryOf(c)
			if err := c.Effect("events fake provider", func() (kernel.Disposer, error) {
				f.count(entry, 1)
				return func(context.Context) error { f.count(entry, -1); return nil }, nil
			}); err != nil {
				return err
			}
			return events.Key.ProvideFor(c, func(caller *kernel.Context) events.Events {
				return &view{f: f, act: c, caller: caller, scope: scope}
			})
		},
	})
}

func (f *Fake) count(entry kernel.Entry, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers[entry] += n
}

func (f *Fake) scopeOf(caller *kernel.Context) (string, error) {
	entry, _ := kernel.EntryOf(caller)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.scopes[entry]; !ok {
		f.scopes[entry] = fmt.Sprintf("scope-%d", len(f.scopes)+1)
	}
	return f.scopes[entry], nil
}

func tableScope(table launch.ModuleTable, caller *kernel.Context) (string, error) {
	entry, _ := kernel.EntryOf(caller)
	origin, _ := loader.OriginScope.From(caller)
	info, ok := table.Lookup(entry, origin)
	if !ok || info.Scope == "" {
		return "", errors.New("events fake: moduleTable names no scope for the caller")
	}
	return info.Scope, nil
}

// Inventory returns nothing: a subscription is an effect of its subscriber's fiber, and
// what stays in the outbox is data, not a registration.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f           *Fake
	act, caller *kernel.Context
	scope       func(*kernel.Context) (string, error)
}

var _ events.Events = (*view)(nil)

func (v *view) enter() (leave func(), err error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("events fake after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func (v *view) EmitTx(tx sql.Tx, event events.Event) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if tx != nil && !sql.OfPlatform(tx) {
		v.f.AddFor(tx.Tenant(), "EmitTx", event.Payload)
	}
	return v.f.WriteAs(v.act, tx, event)
}

// WriteAs is the write function of the outbox called by the plugin of c: a provider's
// view calls it, and it refuses the plugin of any other context with ErrNotProvider.
func (f *Fake) WriteAs(c *kernel.Context, tx sql.Tx, event events.Event) error {
	entry, _ := kernel.EntryOf(c)
	f.mu.Lock()
	provides := f.providers[entry] > 0
	f.mu.Unlock()
	switch {
	case !provides:
		return ErrNotProvider
	case tx == nil:
		return fmt.Errorf("%w: EmitTx needs a transaction", events.ErrInvalidSpec)
	case events.CheckTopic(event.Topic) != nil:
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx):
		return events.ErrRule4
	}
	row := stored{handle: tx.Tenant(), event: events.Event{Topic: event.Topic, Payload: slices.Clone(event.Payload)}}
	tx.AfterCommit(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.ids++
		tenant := cmp.Or(row.handle.Tenant(), tenants.Platform)
		row.event.ID, row.event.Seq = fmt.Sprintf("event-%d", f.ids), int64(len(f.outbox[tenant])+1)
		f.outbox[tenant] = append(f.outbox[tenant], row)
	})
	return nil
}

func (v *view) Subscribe(c *kernel.Context, topic string, h events.Handler) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if events.CheckTopic(topic) != nil {
		return events.ErrTopicRequired
	}
	if h == nil {
		return fmt.Errorf("%w: nil handler", events.ErrInvalidSpec)
	}
	scope, err := v.scope(v.caller)
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.caller)
	s := &live{liveKey: liveKey{tree.Tenant(), topicKey{scope, topic}}, c: c, h: h}
	return c.Effect("events:"+topic, func() (kernel.Disposer, error) {
		v.f.mu.Lock()
		defer v.f.mu.Unlock()
		if v.f.live[s.liveKey] != nil {
			return nil, fmt.Errorf("%w: %s to %s", events.ErrSubscribed, scope, topic)
		}
		v.f.live[s.liveKey], v.f.known[s.topicKey] = s, true
		return func(context.Context) error {
			v.f.mu.Lock()
			defer v.f.mu.Unlock()
			delete(v.f.live, s.liveKey) // its own: a second one was refused
			return nil
		}, nil
	})
}

func (v *view) Drained(ctx context.Context) (bool, error) {
	leave, err := v.enter()
	if err != nil {
		return false, err
	}
	defer leave()
	return v.f.Drained(ctx)
}

// Drained is the function that a provider registers with the drained service: it answers
// after the provider's release too.
func (f *Fake) Drained(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subscribeAll()
	for k := range f.acks {
		if _, waits := f.head(k); waits {
			return false, nil
		}
	}
	return true, nil
}

// subscribeAll makes the subscriptions that are missing: one of each subscriber in each
// tenant that has an event of its topic. The caller holds f.mu.
func (f *Fake) subscribeAll() {
	for tenant, rows := range f.outbox {
		for k := range f.known {
			s := subscriptionKey{tenant, k}
			if f.acks[s] == nil && slices.ContainsFunc(rows, func(r stored) bool { return r.event.Topic == k.topic }) {
				f.acks[s] = map[int64]bool{}
			}
		}
	}
}

// head is the lowest event that a subscription has not acknowledged. The caller holds f.mu.
func (f *Fake) head(k subscriptionKey) (stored, bool) {
	for _, r := range f.outbox[k.tenant] {
		if r.event.Topic == k.topic && !f.acks[k][r.event.Seq] {
			return r, true
		}
	}
	return stored{}, false
}

// subscriber is the live one of k: that in the tree of its tenant, or that of the process, and never
// one of another tree. The caller holds f.mu.
func (f *Fake) subscriber(k subscriptionKey) *live {
	return cmp.Or(f.live[liveKey{k.tenant, k.topicKey}], f.live[liveKey{"", k.topicKey}])
}

// RunDue is one pass of the relay. It delivers to each live subscriber, tenant by tenant,
// the events that its subscription has not acknowledged, in seq order, and acknowledges
// each one that the handler accepts. A failed delivery ends the pass for that subscription
// alone. RunDue returns how many deliveries it made and the errors of the failed ones.
func (f *Fake) RunDue(ctx context.Context) (int, error) { return f.relay(ctx, "") }

// Drive delivers one event of its topic to each live subscriber under ctx, and then, for a
// second at most, what those handlers emitted. What a handler answers is its own matter.
func (f *Fake) Drive(ctx context.Context) error {
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	subscribers := slices.DeleteFunc(slices.Collect(maps.Values(f.live)), func(s *live) bool { return s.tree != "" && s.tree != h.Tenant() })
	f.mu.Unlock()
	slices.SortFunc(subscribers, func(a, b *live) int { return cmp.Or(cmp.Compare(a.topic, b.topic), cmp.Compare(a.scope, b.scope)) })
	var errs []error
	for _, s := range subscribers {
		within, cancel := calllog.Entry(ctx)
		if called, _ := s.deliver(within, stored{handle: h, event: events.Event{ID: "driven", Topic: s.topic, Seq: 1, Payload: []byte(calllog.Text(ctx))}}); !called {
			errs = append(errs, fmt.Errorf("the subscriber of %q was not called: %w", s.topic, kernel.ErrInactive))
		}
		cancel()
	}
	within, cancel := calllog.Entry(ctx)
	defer cancel()
	_, _ = f.relay(within, h.Tenant())
	return errors.Join(errs...)
}

// relay is a pass of the relay for one tenant, or for each with "".
func (f *Fake) relay(ctx context.Context, tenant string) (int, error) {
	f.mu.Lock()
	f.subscribeAll()
	var due []subscriptionKey
	for k := range f.acks {
		if f.subscriber(k) != nil && (tenant == "" || k.tenant == tenant) {
			due = append(due, k)
		}
	}
	f.mu.Unlock()
	slices.SortFunc(due, func(a, b subscriptionKey) int {
		return cmp.Or(cmp.Compare(a.tenant, b.tenant), cmp.Compare(a.scope, b.scope), cmp.Compare(a.topic, b.topic))
	})
	n := 0
	var errs []error
	for _, k := range due {
		for ctx.Err() == nil {
			f.mu.Lock()
			row, waits := f.head(k)
			s := f.subscriber(k)
			f.mu.Unlock()
			if !waits || s == nil {
				break
			}
			called, err := s.deliver(ctx, row)
			if called {
				n++
			}
			if !called || err != nil {
				errs = append(errs, err)
				break
			}
			f.mu.Lock()
			if f.acks[k] != nil { // purged since
				f.acks[k][row.event.Seq] = true
			}
			f.mu.Unlock()
		}
	}
	return n, errors.Join(append(errs, ctx.Err())...)
}

// deliver calls the handler once, under a lease on the subscriber's fiber and the handle
// of the event's tenant, none for the platform. called is false once the fiber is unloading.
func (s *live) deliver(ctx context.Context, row stored) (called bool, err error) {
	leave, ok := s.c.Enter()
	if !ok {
		return false, nil
	}
	defer leave()
	ctx, cancel := context.WithCancel(events.Delivered(tenants.With(ctx, row.handle)))
	defer cancel()
	defer context.AfterFunc(s.c.Std(), cancel)()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("events fake: the handler of %s for %s panicked: %v", s.scope, s.topic, p)
		}
	}()
	event := row.event
	event.Payload = slices.Clone(event.Payload)
	called = true
	return called, s.h(ctx, event)
}

// Purge drops the subscriptions of a scope in one tenant with their acknowledgements, as
// the reconciler of a provider does. A live subscriber stays known for every tenant. Any
// other waits on in the tenants where it still has a subscription, and in no other. The
// events that the scope emitted stay.
func (f *Fake) Purge(tenant, scope string) error {
	if tenant == "" {
		return events.ErrTenantRequired
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.acks {
		if k.tenant == tenant && k.scope == scope {
			delete(f.acks, k)
		}
	}
	for k := range f.known {
		if k.scope == scope && !slices.ContainsFunc(slices.Collect(maps.Keys(f.live)), func(l liveKey) bool { return l.topicKey == k }) {
			delete(f.known, k)
		}
	}
	return nil
}

// Residue counts the subscriptions of a scope in one tenant and their acknowledgements.
func (f *Fake) Residue(tenant, scope string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for k, acked := range f.acks {
		if k.tenant == tenant && k.scope == scope {
			n += 1 + len(acked)
		}
	}
	return n
}

// Rows counts the events that the tenant policy shows a caller: those of one tenant.
func (f *Fake) Rows(tenant string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.outbox[tenant])
}
