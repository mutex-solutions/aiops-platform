// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording provider of the credentials definition: it keeps the rules that
// the provider owes, asks the provider of changes on the same root about each token, and records
// every lease. With no provider of changes it refuses every token. NewMechanism is a mechanism for
// every kind of target, for the test of a dispatcher of executors. The guard has fixed limits, for
// each tenant and row: a call may take one second, four may be in flight, and three failures in a
// row open the breaker, which lets a trial call through each 100 ms. It imports the standard
// library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Leased is one recorded lease.
type Leased struct {
	Tenant string
	Claims changes.Claims
	Ended  bool
}

// Fake records what its plugin does, over every activation. Its methods act on the current one.
type Fake struct {
	calllog.Log
	rows   calllog.Rows
	ledger atomic.Pointer[changes.Changes]

	mu     sync.Mutex
	cur    *activation
	mechs  map[changes.TargetKind]credentials.Mechanism // those that have left included
	leases map[leaseOf]*held
	order  []*Leased
}

// held is what the fake knows of a token: made is false until the mechanism is asked, and left
// says that an End failed.
type held struct {
	*Leased
	made, left bool
}

type leaseOf struct {
	tenant string
	token  changes.ChangeToken
}

type activation struct {
	f     *Fake
	act   *kernel.Context
	table *tenants.Table[credentials.Mechanism]
	guard callguard.Guard
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin. A row is enabled for a tenant unless Disable or a provider
// of tenants on the same root says otherwise.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{mechs: map[changes.TargetKind]credentials.Mechanism{}, leases: map[leaseOf]*held{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/credentials-fake", Provides: []kernel.AnyKey{credentials.Key, credentials.MechanismKey},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			c.When([]kernel.Dep{kernel.Need(changes.Key)}, func(w *kernel.Context) error {
				led := changes.Key.Of(w)
				f.ledger.Store(&led)
				w.Defer("fake:changes", func(context.Context) error { f.ledger.CompareAndSwap(&led, nil); return nil })
				return nil
			})
			a := &activation{f: f, act: c, table: tenants.NewTable[credentials.Mechanism](c, credentials.MechanismKey, &f.rows, &f.rows)}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			if err := credentials.Key.Provide(c, leases{a}); err != nil {
				return err
			}
			return credentials.MechanismKey.Provide(c, registry{a})
		}})
}

// Disable makes row not enabled for the tenant. The row is its composed id, and "" is the row that
// a test mounts with no loader.
func (f *Fake) Disable(row, tenant string) { f.rows.Disable(row, tenant) }

func (f *Fake) current() *activation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// Registrations is Registry.Inventory of the current activation.
func (f *Fake) Registrations() []credentials.Registration {
	if a := f.current(); a != nil {
		return a.table.Inventory()
	}
	return nil
}

// Inventory lists the kinds that have a mechanism, sorted.
func (f *Fake) Inventory() []string {
	var out []string
	for _, r := range f.Registrations() {
		out = append(out, r.Name)
	}
	return out
}

// Kinds returns the kinds of target that have a mechanism for the tenant of ctx, sorted.
func (f *Fake) Kinds(ctx context.Context) (out []changes.TargetKind) {
	if a := f.current(); a != nil {
		for _, e := range a.table.All(ctx) {
			out = append(out, changes.TargetKind(e.Name))
		}
	}
	return out
}

// Contribution returns the mechanism last registered for kind, so a test can call it after its
// fiber is released.
func (f *Fake) Contribution(kind changes.TargetKind) (credentials.Mechanism, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.mechs[kind]
	return m, ok
}

// Leases returns every lease so far, in order, of every activation.
func (f *Fake) Leases() (out []Leased) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.order {
		out = append(out, *l)
	}
	return out
}

// Sweep ends the credentials of the calls of the tenant of ctx that never came back: those of the
// changes that the ledger holds as lost, and what an End that failed left.
func (f *Fake) Sweep(ctx context.Context) error {
	a, led := f.current(), f.ledger.Load()
	if a == nil || led == nil {
		return kernel.ErrInactive
	}
	all, err := (*led).List(ctx, changes.Filter{States: []changes.State{changes.Uncertain}})
	errs := []error{err}
	for _, c := range all {
		if c.Reason == changes.ExecutorLost {
			errs = append(errs, a.end(ctx, changes.Claims{ChangeID: c.ID, Action: c.Plan.Action, Target: c.Plan.Target, Rollback: c.Plan.RollbackOf != ""}))
		}
	}
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	var left []*held
	for at, of := range f.leases {
		if at.tenant == h.Tenant() && of.left && !of.Ended {
			left = append(left, of)
		}
	}
	f.mu.Unlock()
	for _, of := range left {
		errs = append(errs, a.finish(ctx, of))
	}
	return errors.Join(errs...)
}

// Drive has each mechanism of the tenant of ctx make a credential and end it, for the generated
// two-tenant test. An answer that holds what another tenant sent fails, as does a mechanism that
// is not called.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		within, cancel := calllog.Entry(ctx)
		if leave, ok := e.Enter(); !ok {
			errs = append(errs, fmt.Errorf("the mechanism for %q was not called: %w", e.Name, kernel.ErrInactive))
		} else {
			c := changes.Claims{ChangeID: "driven", Action: calllog.Text(ctx), Target: Target(changes.TargetKind(e.Name)), Expires: time.Now().Add(time.Minute)}
			l, err := e.Value.Write(within, c)
			errs = append(errs, calllog.Check(ctx, e.Name, fmt.Sprint(string(l.Value()), err)), calllog.Check(ctx, e.Name, fmt.Sprint(e.Value.End(within, c))))
			leave()
		}
		cancel()
	}
	return errors.Join(errs...)
}

// Target returns a target of kind.
func Target(kind changes.TargetKind) entity.Ref {
	if form, ok := strings.CutPrefix(string(kind), string(entity.Host)+":"); ok {
		r, err := entity.New(entity.Host, form, "prod")
		if err != nil {
			r, _ = entity.New(entity.Host, form, "prod", "node-1")
		}
		return r
	}
	r, _ := entity.Parse(map[changes.TargetKind]string{"service": "service:prod/shop/web", "cluster": "cluster:prod", "namespace": "namespace:prod/shop",
		"workload": "workload:prod/shop/Deployment/web", "datastore": "datastore:orders", "device": "device:sw-1"}[kind])
	return r
}

func (a *activation) lookup(ctx context.Context, target entity.Ref) (tenants.Entry[credentials.Mechanism], error) {
	e, err := a.table.Lookup(ctx, string(changes.KindOf(target)))
	if err != nil && !errors.Is(err, kernel.ErrInactive) {
		err = fmt.Errorf("%w: %w", credentials.ErrNoMechanism, err)
	}
	return e, err
}

func (a *activation) call(ctx context.Context, target entity.Ref, do func(context.Context, credentials.Mechanism) error) error {
	e, err := a.lookup(ctx, target)
	if err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	return a.guard.Do(ctx, h.Tenant(), cmp.Or(e.Row, e.Name), time.Second, e.Std, e.Enter, func(ctx context.Context) error { return do(ctx, e.Value) })
}

func (a *activation) end(ctx context.Context, c changes.Claims) error {
	return a.call(ctx, c.Target, func(ctx context.Context, m credentials.Mechanism) error { return m.End(ctx, c) })
}

// finish has the mechanism end the lease of, once.
func (a *activation) finish(ctx context.Context, of *held) error {
	err := a.end(ctx, of.Claims)
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	of.Ended, of.left = err == nil, err != nil
	return err
}

// leases is what the plugin provides under Key: the methods of credentials.Leases and no other.
type leases struct{ a *activation }

// enter takes the lease of a call and returns the tenant of its handle.
func (l leases) enter(ctx context.Context) (tenant string, leave func(), err error) {
	leave, ok := l.a.act.Enter()
	if !ok {
		return "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if tenant, err = h.Tenant(), ctx.Err(); tenant == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return "", nil, err
	}
	return tenant, leave, nil
}

func (l leases) Write(ctx context.Context, t changes.ChangeToken) (credentials.Lease, error) {
	f := l.a.f
	f.AddTenant(ctx, "Write")
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return credentials.Lease{}, err
	}
	defer leave()
	led := f.ledger.Load()
	if led == nil {
		return credentials.Lease{}, changes.ErrToken
	}
	claims, err := (*led).Check(ctx, t)
	if err != nil {
		return credentials.Lease{}, err
	}
	at, of := leaseOf{tenant, t}, &held{Leased: &Leased{Tenant: tenant, Claims: claims}}
	f.mu.Lock()
	had := f.leases[at] != nil
	var left []*held // of the calls of the change before this one, by which a mechanism knows no other
	if !had {
		for k, h := range f.leases {
			if k.tenant == tenant && h.made && !h.Ended && h.Claims.ChangeID == claims.ChangeID && h.Claims.Rollback == claims.Rollback {
				left = append(left, h)
			}
		}
		f.leases[at] = of // before the call, so that a second one finds it
	}
	f.mu.Unlock()
	if had {
		return credentials.Lease{}, credentials.ErrLeased
	}
	for _, h := range left {
		if err := l.a.finish(ctx, h); err != nil {
			f.mu.Lock()
			defer f.mu.Unlock()
			delete(f.leases, at)
			return credentials.Lease{}, fmt.Errorf("credentials fake: the credential of the call before does not end: %w", err)
		}
	}
	var lease credentials.Lease
	err = l.a.call(ctx, claims.Target, func(ctx context.Context, m credentials.Mechanism) (err error) {
		f.mu.Lock()
		of.made = true
		f.mu.Unlock()
		if lease, err = m.Write(ctx, claims); err == nil && !lease.Valid(time.Now()) {
			err = errors.New("credentials fake: the mechanism gave no lease that holds")
		}
		return err
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		if !of.made {
			delete(f.leases, at)
		}
		return credentials.Lease{}, err
	}
	f.order = append(f.order, of.Leased)
	return lease.Until(claims.Expires), nil
}

func (l leases) End(ctx context.Context, t changes.ChangeToken) error {
	f := l.a.f
	f.AddTenant(ctx, "End")
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	f.mu.Lock()
	of := f.leases[leaseOf{tenant, t}]
	over := of == nil || !of.made || of.Ended
	f.mu.Unlock()
	if over {
		return nil
	}
	return l.a.finish(ctx, of)
}

// registry is what the plugin provides under MechanismKey.
type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, kind changes.TargetKind, m credentials.Mechanism) error {
	if err := credentials.Check(kind, m); err != nil {
		return err
	}
	return c.Effect(credentials.Label(kind), func() (kernel.Disposer, error) {
		d, err := r.a.table.Add(c, string(kind), m)
		if err == nil {
			r.a.f.mu.Lock()
			defer r.a.f.mu.Unlock()
			r.a.f.mechs[kind] = m
		}
		return d, err
	})
}

func (r registry) Inventory() []credentials.Registration { return r.a.table.Inventory() }

// Keys are the credentials that a mechanism of NewMechanism made and that did not end.
type Keys struct{ open sync.Map }

// Admits reports whether the credential of l is good still, as the far end would.
func (k *Keys) Admits(l credentials.Lease) bool {
	_, ok := k.open.Load(string(l.Value()))
	return ok
}

// NewMechanism returns the plugin of a mechanism for every kind of target, whose credential is a
// text that names the tenant, the change and the call, and the keys that it hands out.
func NewMechanism() (*Keys, kernel.Plugin) {
	k := &Keys{}
	return k, kernel.Define(kernel.Plugin{ID: "aiops/credentials-fake-mechanism", Inject: []kernel.Dep{kernel.Need(credentials.MechanismKey)},
		Apply: func(c *kernel.Context, _ any) error {
			var errs []error
			for _, kind := range changes.TargetKinds() {
				errs = append(errs, credentials.MechanismKey.Of(c).Register(c, kind, mechanism{c, k}))
			}
			return errors.Join(errs...)
		}})
}

type mechanism struct {
	c *kernel.Context
	k *Keys
}

func (m mechanism) do(ctx context.Context, c changes.Claims, what func(credential string)) error {
	leave, ok := m.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	what(fmt.Sprintf("lease of %s %s %v", h.Tenant(), c.ChangeID, c.Rollback))
	return nil
}

func (m mechanism) Write(ctx context.Context, c changes.Claims) (l credentials.Lease, err error) {
	err = m.do(ctx, c, func(credential string) {
		m.k.open.Store(credential, true)
		l = credentials.Bare([]byte(credential), c.Expires)
	})
	return l, err
}

func (m mechanism) End(ctx context.Context, c changes.Claims) error {
	return m.do(ctx, c, func(credential string) { m.k.open.Delete(credential) })
}
