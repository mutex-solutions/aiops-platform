// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/scopetest"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own over an empty store. The
// provider sweeps on its own every sweepEvery, or as it does by default when that is 0.
type Mount func(t *testing.T, sweepEvery time.Duration) *Env

// Env is one mounted provider with what the cases need around it. A real provider gives
// the transactions of its own database, since it refuses any other (ADR-064 decision 22).
type Env struct {
	Provider *Provider
	// Consumer mounts a row of one of the plugins below, under the artifact origin or alone.
	Consumer func(t *testing.T, plugin, origin string) *Consumer
	// Purge asks the reconciler that the provider declared for the entries of scope and of
	// the tenant of ctx to be dropped.
	Purge func(ctx context.Context, scope string) error
	// Advance moves the provider's clock by d; a provider on the wall clock waits instead.
	Advance func(d time.Duration)
	// CallerRows counts the entries that the role of the provider's caller path sees under
	// the handle of ctx, which may hold none.
	CallerRows func(ctx context.Context) (int, error)
	// ReadOutside reads a table of another plugin with the role of the provider's sweep, and
	// returns the refusal: that role reaches no table outside the namespace.
	ReadOutside func(ctx context.Context) error
}

// The plugins that use kv. One and Two each own a schema with the table of TableSQL. Pack is
// instantiable: it owns none, and its rows mount under artifacts.
const (
	One  = "conformance/one"
	Two  = "conformance/two"
	Pack = "conformance/pack"
)

// Consumer is one mounted row that uses kv.
type Consumer struct {
	Context *kernel.Context
	KV      kv.KV
	// InTx is a transaction of the row's sql view under the handle of ctx, or of no tenant
	// without one. Write does one typed write of the row in it, and Written counts those
	// that committed under the handle of ctx.
	InTx    func(ctx context.Context, fn func(sql.Tx) error) error
	Write   func(ctx context.Context, tx sql.Tx, name string) error
	Written func(ctx context.Context) (int64, error)
}

// TableSQL is the schema of One and of Two, and Catalog is their catalog.
const TableSQL = `CREATE TABLE conformance_state (tenant_id text NOT NULL, name text NOT NULL, PRIMARY KEY (tenant_id, name));`

type stateRow struct {
	Name string `sql:"name"`
}

type allRows struct{}

var (
	putState   = sql.Insert[stateRow, stateRow]("put_state", "conformance_state")
	countState = sql.Count[allRows]("count_state", "conformance_state", nil)
	// Catalog holds the operations that Typed uses.
	Catalog = sql.Catalog{Operations: []sql.OperationDecl{putState, countState}}
)

// Typed sets InTx, Write and Written of c to those of db, a view of a schema of TableSQL.
func (c *Consumer) Typed(db sql.DB) {
	c.InTx = db.InTx
	c.Write = func(ctx context.Context, tx sql.Tx, name string) error {
		_, err := sql.Exec(ctx, tx, putState, stateRow{Name: name})
		return err
	}
	c.Written = func(ctx context.Context) (n int64, err error) {
		err = db.InTx(ctx, func(tx sql.Tx) error {
			n, err = sql.Exec(ctx, tx, countState, allRows{})
			return err
		})
		return n, err
	}
}

// Site is what surrounds a provider on a root: the rows that use it, each with its entry
// and its origin, a durable that keeps the reconciler of kv, and transactions that only
// run their callbacks.
type Site struct {
	root   *kernel.Root
	scopes *scopetest.Scopes

	mu         sync.Mutex
	plugins    map[string]kernel.Plugin
	reconciler durable.Reconciler
	once       sync.Once
	declared   chan struct{}    // closed once reconciler is set
	written    map[string]int64 // by tenant, in memory
}

// NewSite prepares root, on which nothing else provides loader.Key.
func NewSite(t *testing.T, root *kernel.Root) *Site {
	s := &Site{root: root, scopes: scopetest.New(t, root), plugins: map[string]kernel.Plugin{}, declared: make(chan struct{}), written: map[string]int64{}}
	for _, id := range []string{One, Two, Pack} {
		s.plugins[id] = kernel.Define(kernel.Plugin{ID: id})
	}
	return s
}

// Table answers for the rows of the site, and for any other entry as the provider own.
func (s *Site) Table(own string) func(kernel.Entry, string) (launch.ModuleInfo, bool) {
	return s.scopes.Table(own, kv.Key.Name())
}

// Entry returns the entry of One, Two or Pack before a row of it mounts.
func (s *Site) Entry(plugin string) kernel.Entry { return s.scopes.Entry(s.plugins[plugin]) }

// Consumer is Env.Consumer with transactions in memory.
func (s *Site) Consumer(t *testing.T, plugin, origin string) *Consumer {
	t.Helper()
	c := &Consumer{InTx: inTx}
	c.Write = func(_ context.Context, tx sql.Tx, _ string) error {
		tx.AfterCommit(func() { s.mu.Lock(); defer s.mu.Unlock(); s.written[plugin+"/"+tx.Tenant().Tenant()]++ })
		return nil
	}
	c.Written = func(ctx context.Context) (int64, error) {
		h, _ := tenants.FromContext(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.written[plugin+"/"+h.Tenant()], nil
	}
	c.Context, c.KV = scopetest.Mount(s.scopes, kv.Key, s.plugins[plugin], origin)
	return c
}

// SQLConsumer is Env.Consumer with the transactions of the sql view that a row of One or
// Two gets on the root.
func (s *Site) SQLConsumer(t *testing.T, plugin, origin string) *Consumer {
	t.Helper()
	if plugin == Pack { // it owns no schema, so it has no view
		return s.Consumer(t, plugin, origin)
	}
	c, p := &Consumer{}, s.plugins[plugin]
	p.Inject = []kernel.Dep{kernel.Need(sql.Key)}
	p.Apply = func(cc *kernel.Context, _ any) error { c.Typed(sql.Key.Of(cc)); return nil }
	c.Context, c.KV = scopetest.Mount(s.scopes, kv.Key, p, origin)
	return c
}

// Durable is a plugin that provides durable and keeps the reconciler of kv for Purge.
func (s *Site) Durable() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/durable", Provides: []kernel.AnyKey{durable.Key},
		Apply: func(c *kernel.Context, _ any) error { return durable.Key.Provide(c, recorder{s: s}) }})
}

// Purge is Env.Purge through the reconciler that Durable keeps.
func (s *Site) Purge(ctx context.Context, scope string) error {
	select {
	case <-s.declared:
	case <-time.After(patience):
		return errors.New("conformance: the provider declared no reconciler of kv")
	}
	s.mu.Lock()
	r := s.reconciler
	s.mu.Unlock()
	return r(ctx, durable.OpPurge, scope)
}

type recorder struct {
	durable.Durable // no other method is called
	s               *Site
}

func (r recorder) Declare(_ *kernel.Context, kind durable.Kind, fn durable.Reconciler) error {
	if kind != durable.KindKV {
		return errors.New("conformance: a provider of kv declares the kind kv")
	}
	r.s.mu.Lock()
	r.s.reconciler = fn
	r.s.mu.Unlock()
	r.s.once.Do(func() { close(r.s.declared) })
	return nil
}

// Provider is the mounted provider under test.
type Provider struct {
	Root    *kernel.Root
	Fiber   *kernel.Fiber
	Context *kernel.Context

	drained *launchfake.Registration
}

// Provider mounts p with cfg and waits for it. launcher is the fake that p registers its
// Drained() with.
func (s *Site) Provider(t *testing.T, launcher *launchfake.Launcher, p kernel.Plugin, cfg any) *Provider {
	t.Helper()
	out := &Provider{Root: s.root, drained: launcher.Registration()}
	apply := p.Apply // the copy keeps the entry of p
	p.Apply = func(c *kernel.Context, cfg any) error {
		out.Context = c
		return apply(c, cfg)
	}
	out.Fiber = s.root.Plugin(p, cfg)
	deftest.Active(t, out.Fiber)
	return out
}

// Drained asks the function that the provider registered, also after it left.
func (p *Provider) Drained(ctx context.Context) (bool, error) { return p.drained.Drained(ctx) }

// Disposed disposes the provider and returns what Drained() answered in the disposer of its
// registration, where the launcher asks it: a store that the provider opened later is
// closed by then.
func (p *Provider) Disposed(t *testing.T) (bool, error) {
	t.Helper()
	deftest.Dispose(t, p.Root, p.Fiber)
	return p.drained.Disposed()
}

type memTx struct {
	tenant          tenants.Handle
	after, rollback []func()
}

func (t *memTx) Tenant() tenants.Handle { return t.tenant }
func (t *memTx) AfterCommit(fn func())  { t.after = append(t.after, fn) }
func (t *memTx) OnRollback(fn func())   { t.rollback = append(t.rollback, fn) }

func inTx(ctx context.Context, fn func(sql.Tx) error) error {
	h, _ := tenants.FromContext(ctx)
	tx := &memTx{tenant: h}
	if err := fn(tx); err != nil {
		for _, undo := range slices.Backward(tx.rollback) {
			undo()
		}
		return err
	}
	for _, done := range tx.after {
		done()
	}
	return nil
}
