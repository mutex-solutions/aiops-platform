// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the oncallProviders definition (07-c4-plugin-sdk.md
// section 8.1). It is a dispatcher that a test tells what happens to the incidents of a tenant, and
// that lets time pass when the test says so. Pager, in pager.go, is a provider with escalation, for the
// test of a dispatcher. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	limit    = time.Second      // of one call of a provider
	attempts = 5                // of one page
	timeout  = 10 * time.Minute // of the beat
)

// Told is one event that the dispatcher wrote.
type Told struct {
	Tenant, Topic string
	Payload       any // a PageEvent or a WatchEvent
}

// state is what the fake keeps of a tenant.
type state struct {
	bindings  map[string]oncallproviders.Binding
	incidents map[string]*held
	duty      map[string]oncallproviders.Duty // by match
	watch     oncallproviders.Watch
	since     time.Time // from when silence counts, zero for a tenant that is not watched
}

type held struct {
	event incidents.Event
	ended bool
	page  *oncallproviders.Page
	owes  map[string]bool // what the provider was not told yet: ack, resolve
	tried int             // how often it was told in vain, of a page with no reference
	lines []string
}

// Fake keeps pages, over every activation. Its methods act on the current one.
type Fake struct {
	calllog.Log
	rows calllog.Rows

	mu        sync.Mutex
	cur       *activation
	providers map[string]oncallproviders.Provider // by name, those that have left included
	tenants   map[string]*state
	told      []Told
	ahead     time.Duration // of the time that passed
}

type activation struct {
	f     *Fake
	act   *kernel.Context
	table *tenants.Table[oncallproviders.Provider]
	guard callguard.Guard
}

// New returns the fake and its plugin. A row is enabled for a tenant unless Disable or a provider of
// tenants on the same root says otherwise.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{providers: map[string]oncallproviders.Provider{}, tenants: map[string]*state{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/oncallproviders-fake", Provides: []kernel.AnyKey{oncallproviders.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			a := &activation{f: f, act: c, table: tenants.NewTable[oncallproviders.Provider](c, oncallproviders.Key, &f.rows, &f.rows),
				guard: callguard.Guard{Now: func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now() }}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return oncallproviders.Key.Provide(c, registry{a})
		}})
}

// Disable makes row not enabled for the tenant. The row is its composed id, and "" is the row that a
// test mounts with no loader.
func (f *Fake) Disable(row, tenant string) { f.rows.Disable(row, tenant) }

func (f *Fake) current() *activation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// Inventory lists the registered names, sorted.
func (f *Fake) Inventory() (out []string) {
	if a := f.current(); a != nil {
		for _, r := range a.table.Inventory() {
			out = append(out, r.Name)
		}
	}
	return out
}

// Contribution returns the provider last registered under name, so a test can call it after its fiber
// is released.
func (f *Fake) Contribution(name string) (oncallproviders.Provider, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.providers[name]
	return p, ok
}

// Told returns every event so far, in order.
func (f *Fake) Told() []Told {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.told)
}

// Lines returns what the timeline of the incident says.
func (f *Fake) Lines(tenant, incident string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in := f.of(tenant).incidents[incident]; in != nil {
		return slices.Clone(in.lines)
	}
	return nil
}

func (f *Fake) now() time.Time { return time.Now().UTC().Add(f.ahead) }

// of is the state of the tenant. The caller holds the lock.
func (f *Fake) of(tenant string) *state {
	s := f.tenants[tenant]
	if s == nil {
		s = &state{bindings: map[string]oncallproviders.Binding{}, incidents: map[string]*held{}, duty: map[string]oncallproviders.Duty{}}
		f.tenants[tenant] = s
	}
	return s
}

func (in *held) says(line string) {
	if !slices.Contains(in.lines, line) {
		in.lines = append(in.lines, line)
	}
}

func (s *state) list() []oncallproviders.Binding {
	return slices.SortedFunc(maps.Values(s.bindings), func(a, b oncallproviders.Binding) int { return cmp.Compare(a.Match, b.Match) })
}

// Tell is an event of an incident of the tenant of ctx. What it asks for is done before it returns.
func (f *Fake) Tell(ctx context.Context, topic string, e incidents.Event) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	in := f.of(h.Tenant()).incidents[e.Incident]
	if in == nil {
		in = &held{owes: map[string]bool{}}
		f.of(h.Tenant()).incidents[e.Incident] = in
	}
	in.event = e
	b, bound := oncallproviders.For(f.of(h.Tenant()).list(), e.Key)
	threshold := cmp.Or(b.MinPriority, oncallproviders.DefaultPriority)
	f.mu.Unlock()
	if topic == incidents.TopicResolved || topic == incidents.TopicMerged {
		f.mu.Lock()
		if in.ended = true; in.page != nil && in.page.Status != oncallproviders.Resolved {
			in.owes["resolve"] = in.page.Ref != "" || in.page.Attempts > 0 // whose answer may be lost
			if in.page.Status != oncallproviders.Failed {
				in.page.Status = oncallproviders.Resolved
			}
		}
		f.mu.Unlock()
		a.settle(ctx, in)
		return ctx.Err()
	}
	if oncallproviders.Wants(topic, e, threshold) {
		a.asks(ctx, in, b, bound)
	}
	return ctx.Err()
}

// asks makes the page of the incident where it has none, or says why there is none.
func (a *activation) asks(ctx context.Context, in *held, b oncallproviders.Binding, bound bool) error {
	providers := a.table.All(ctx)
	_, err := a.table.Lookup(ctx, cmp.Or(b.Provider, "none"))
	none := len(providers) == 0 && !errors.Is(err, tenants.ErrNotMounted) || bound && (errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled))
	a.f.mu.Lock()
	if in.page != nil || in.ended {
		a.f.mu.Unlock()
		return nil
	}
	if none || !bound {
		says, err := oncallproviders.SaysNoPolicy, oncallproviders.ErrNoPolicy
		if none {
			says, err = oncallproviders.SaysNoProvider, oncallproviders.ErrNoProvider
		}
		in.says(says)
		a.f.mu.Unlock()
		return err
	}
	in.page = &oncallproviders.Page{Incident: in.event.Incident, Provider: b.Provider, Policy: b.Policy, Status: oncallproviders.Pending, Asked: a.f.now()}
	a.f.mu.Unlock()
	a.page(ctx, in)
	return nil
}

// page is one attempt to have the provider accept the page.
func (a *activation) page(ctx context.Context, in *held) {
	a.f.mu.Lock()
	p := *in.page
	req := oncallproviders.PageRequest{IncidentID: p.Incident, Policy: p.Policy, Key: in.event.Key.String(), Priority: in.event.Priority, Title: in.event.Priority + ": " + in.event.Key.String()}
	a.f.mu.Unlock()
	if p.Status != oncallproviders.Pending {
		return
	}
	var ref oncallproviders.PageRef
	err := a.call(ctx, p.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
		got, err := x.Page(ctx, &req)
		if err == nil {
			err = got.Check(req.IncidentID)
		}
		if err == nil {
			ref = *got
		}
		return err
	})
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	in.page.Attempts++
	switch {
	case err == nil:
		in.page.Ref, in.page.Sent = ref.Ref, a.f.now()
		if in.page.Status == oncallproviders.Pending {
			in.page.Status = oncallproviders.Sent
		} else { // somebody was faster
			in.owes["ack"], in.owes["resolve"] = in.page.Status == oncallproviders.Acked, in.page.Status == oncallproviders.Resolved
		}
		in.says("One page is out by the provider " + p.Provider)
	case in.page.Attempts >= attempts:
		in.page.Status = oncallproviders.Failed
		in.says("The page has failed: the provider " + p.Provider + " did not accept it")
		a.f.tells(ctx, oncallproviders.TopicFailed, in.pageEvent("", ""))
	default:
		in.says("The page is pending: the provider " + p.Provider + " does not accept it yet")
	}
}

func (in *held) pageEvent(by string, via oncallproviders.Via) oncallproviders.PageEvent {
	return oncallproviders.PageEvent{Incident: in.event.Incident, Key: in.event.Key, Pillar: in.event.Pillar, Priority: in.event.Priority, Provider: in.page.Provider, By: by, Via: via}
}

// tells keeps an event. The caller holds the lock.
func (f *Fake) tells(ctx context.Context, topic string, payload any) {
	h, _ := tenants.FromContext(ctx)
	f.told = append(f.told, Told{h.Tenant(), topic, payload})
}

// settle tells the provider what the page owes it.
func (a *activation) settle(ctx context.Context, in *held) {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if in.page == nil {
		return
	}
	act := oncallproviders.PageAction{Policy: in.page.Policy, Page: oncallproviders.PageRef{IncidentID: in.page.Incident, Ref: in.page.Ref}, By: in.page.AckedBy, Via: string(in.page.AckedVia)}
	for _, what := range []string{"ack", "resolve"} {
		if !in.owes[what] {
			continue
		}
		name := in.page.Provider
		a.f.mu.Unlock()
		told := false
		err := a.call(ctx, name, func(ctx context.Context, x oncallproviders.Provider) error {
			told = true
			if what == "ack" {
				return x.Ack(ctx, &act)
			}
			return x.Resolve(ctx, &act)
		})
		a.f.mu.Lock()
		in.owes[what] = err != nil && !errors.Is(err, oncallproviders.ErrGone)
		if in.owes[what] && told && in.page.Ref == "" {
			if in.tried++; in.tried >= attempts {
				in.owes[what], in.tried = false, 0
				in.says("The provider " + name + " may still ask somebody: it could not be told what became of its page, and is asked no more")
			}
		}
	}
}

// call makes one call of the provider name for the tenant of ctx, under the guard. That a page is gone, or that
// there is no such policy, is an answer and no failure.
func (a *activation) call(ctx context.Context, name string, do func(context.Context, oncallproviders.Provider) error) error {
	h, _ := tenants.FromContext(ctx)
	e, err := a.table.Lookup(ctx, name)
	if err != nil {
		return err
	}
	var says error
	err = a.guard.Do(ctx, h.Tenant(), cmp.Or(e.Row, e.Name), limit, e.Std, e.Enter, func(ctx context.Context) error {
		err := do(ctx, e.Value)
		if errors.Is(err, oncallproviders.ErrGone) || errors.Is(err, oncallproviders.ErrUnknownPolicy) {
			says, err = err, nil
		}
		return err
	})
	return cmp.Or(err, says)
}

// Later lets d pass for the tenant of ctx, and does what a dispatcher does in that time: it asks again
// for the pages that are pending and where the open ones stand, then who is on call, and looks whether
// a beat came.
func (f *Fake) Later(ctx context.Context, d time.Duration) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	f.ahead += d
	s := f.of(h.Tenant())
	open, bindings := slices.Collect(maps.Values(s.incidents)), s.list()
	f.mu.Unlock()
	for _, in := range open {
		f.mu.Lock()
		page := in.page
		f.mu.Unlock()
		if page != nil {
			a.page(ctx, in)
			a.reads(ctx, in)
			a.settle(ctx, in)
		}
	}
	for _, b := range bindings {
		var got oncallproviders.OnCall
		err := a.call(ctx, b.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
			o, err := x.WhoIsOnCall(ctx, &oncallproviders.WhoRequest{Policy: b.Policy})
			if err == nil {
				err = o.Check()
			}
			if err == nil {
				got = *o
			}
			return err
		})
		if err == nil {
			f.mu.Lock()
			s.duty[b.Match] = oncallproviders.Duty{Binding: b, OnCall: got, At: f.now()}
			f.mu.Unlock()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.since.IsZero() || s.watch.Missed || f.now().Sub(s.since) < timeout {
		return ctx.Err()
	}
	s.watch.Missed = true
	if !a.keeps(ctx, bindings) {
		f.tells(ctx, oncallproviders.TopicMissed, oncallproviders.WatchEvent{Beat: s.watch.Beat, Since: s.since})
	}
	return ctx.Err()
}

// keeps reports whether a bound provider has a monitor of its own.
func (a *activation) keeps(ctx context.Context, bindings []oncallproviders.Binding) bool {
	return slices.ContainsFunc(bindings, func(b oncallproviders.Binding) bool {
		e, err := a.table.Lookup(ctx, b.Provider)
		_, beats := e.Value.(oncallproviders.Heartbeater)
		return err == nil && beats
	})
}

// reads asks the provider where an open page stands.
func (a *activation) reads(ctx context.Context, in *held) {
	a.f.mu.Lock()
	p := *in.page
	a.f.mu.Unlock()
	if p.Status != oncallproviders.Sent && p.Status != oncallproviders.Unacknowledged {
		return
	}
	var got oncallproviders.PageStatus
	if err := a.call(ctx, p.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
		st, err := x.Status(ctx, &oncallproviders.PageRef{IncidentID: p.Incident, Ref: p.Ref})
		if err == nil {
			err = st.Check()
		}
		if err == nil {
			got = *st
		}
		return err
	}); errors.Is(err, oncallproviders.ErrGone) {
		got.State = oncallproviders.PageResolved
	} else if err != nil {
		return
	}
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	if in.page.Status != p.Status { // somebody was faster
		return
	}
	switch {
	case got.State == oncallproviders.PageAcked:
		a.acked(ctx, in, got.By, oncallproviders.ViaProvider)
	case got.State == oncallproviders.PageResolved:
		in.page.Status = oncallproviders.Resolved
	case got.Unanswered && p.Status == oncallproviders.Sent:
		in.page.Status = oncallproviders.Unacknowledged
		in.says("Nobody acknowledged the page, and the provider " + p.Provider + " asks nobody any more")
		a.f.tells(ctx, oncallproviders.TopicUnacknowledged, in.pageEvent("", ""))
	}
}

// acked writes who acknowledged. The caller holds the lock.
func (a *activation) acked(ctx context.Context, in *held, by string, via oncallproviders.Via) {
	in.page.Status, in.page.AckedBy, in.page.AckedVia = oncallproviders.Acked, by, via
	in.says("The page is acknowledged by " + cmp.Or(by, "somebody") + ", by the way of " + string(via))
	a.f.tells(ctx, oncallproviders.TopicAcked, in.pageEvent(by, via))
}

// Beat is one beat of the dead-man watch of the tenant of ctx.
func (f *Fake) Beat(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	s := f.of(h.Tenant())
	bindings, was, since := s.list(), s.watch, s.since
	s.watch.Beat, s.watch.Missed, s.since = f.now(), false, f.now()
	f.mu.Unlock()
	if was.Missed && !a.keeps(ctx, bindings) {
		f.mu.Lock()
		f.tells(ctx, oncallproviders.TopicRecovered, oncallproviders.WatchEvent{Beat: was.Beat, Since: since})
		f.mu.Unlock()
	}
	target := ""
	for _, b := range bindings {
		if err := a.call(ctx, b.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
			hb, ok := x.(oncallproviders.Heartbeater)
			if !ok {
				return nil
			}
			got, err := hb.Heartbeat(ctx)
			if err == nil {
				err = got.Check()
			}
			if err == nil && got != nil && target == "" {
				target = got.URL
			}
			return err
		}); err != nil {
			return nil // the monitor of the provider says it
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s.watch.Target = target
	return ctx.Err()
}

// Drive has each provider of the tenant of ctx asked once, for the generated two-tenant test. An
// answer that holds what another tenant sent fails, as does a provider that is not called.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		within, cancel := calllog.Entry(ctx)
		leave, ok := e.Enter()
		if !ok {
			errs = append(errs, fmt.Errorf("the provider %q was not called: %w", e.Name, kernel.ErrInactive))
		} else {
			ref, err := e.Value.Page(within, &oncallproviders.PageRequest{IncidentID: calllog.Text(ctx), Policy: "driven", Key: "storm:driven", Priority: "P1", Title: "driven"})
			errs = append(errs, calllog.Check(ctx, e.Name, strings.TrimSpace(fmt.Sprint(ref, err))))
			leave()
		}
		cancel()
	}
	return errors.Join(errs...)
}

// registry is what the plugin provides: the methods of oncallproviders.Registry and no other.
type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, name string, p oncallproviders.Provider) error {
	if p == nil {
		return oncallproviders.ErrProvider
	}
	return c.Effect(oncallproviders.Label(name), func() (kernel.Disposer, error) {
		d, err := r.a.table.Add(c, name, p)
		if err == nil {
			r.a.f.mu.Lock()
			defer r.a.f.mu.Unlock()
			r.a.f.providers[name] = p
		}
		return d, err
	})
}

func (r registry) Inventory() []oncallproviders.Registration { return r.a.table.Inventory() }

// ask runs fn for the tenant of ctx, under the lock.
func (r registry) ask(ctx context.Context, method, what string, fn func(tenant string, s *state) error) error {
	r.a.f.AddTenant(ctx, method, []byte(what))
	leave, ok := r.a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.a.f.mu.Lock()
	defer r.a.f.mu.Unlock()
	return fn(h.Tenant(), r.a.f.of(h.Tenant()))
}

func (r registry) Providers(ctx context.Context) (out []string, err error) {
	err = r.ask(ctx, "Providers", "", func(string, *state) error {
		for _, e := range r.a.table.All(ctx) {
			out = append(out, e.Name)
		}
		return nil
	})
	return out, err
}

func (r registry) Bindings(ctx context.Context) (out []oncallproviders.Binding, err error) {
	err = r.ask(ctx, "Bindings", "", func(_ string, s *state) error { out = s.list(); return nil })
	return out, err
}

func (r registry) Bind(ctx context.Context, by identities.Caller, b oncallproviders.Binding) error {
	return r.ask(ctx, "Bind", b.Match+b.Provider+b.Policy, func(tenant string, s *state) error {
		_, err := oncallproviders.Who(tenant, by)
		if err == nil {
			b, err = b.Check()
		}
		if err == nil {
			_, err = r.a.table.Lookup(ctx, b.Provider)
		}
		if errors.Is(err, tenants.ErrNotMounted) {
			err = nil
		}
		if err == nil {
			if s.bindings[b.Match] != b {
				delete(s.duty, b.Match)
			}
			s.bindings[b.Match] = b
		}
		return err
	})
}

func (r registry) Unbind(ctx context.Context, by identities.Caller, match string) error {
	return r.ask(ctx, "Unbind", match, func(tenant string, s *state) error {
		_, err := oncallproviders.Who(tenant, by)
		if err == nil {
			delete(s.bindings, match)
			delete(s.duty, match)
		}
		return err
	})
}

func (r registry) WhoIsOnCall(ctx context.Context) (out []oncallproviders.Duty, err error) {
	err = r.ask(ctx, "WhoIsOnCall", "", func(_ string, s *state) error {
		for _, b := range s.list() {
			d := s.duty[b.Match]
			d.Binding, d.Known = b, !d.At.IsZero() && r.a.f.now().Sub(d.At) <= oncallproviders.Stale
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

func (r registry) Page(ctx context.Context, by identities.Caller, incident string) error {
	var in *held
	var b oncallproviders.Binding
	var bound bool
	if err := r.ask(ctx, "Page", incident, func(tenant string, s *state) error {
		if _, err := oncallproviders.Who(tenant, by); err != nil {
			return err
		}
		if in = s.incidents[incident]; in == nil || in.ended {
			return incidents.ErrNotFound
		}
		b, bound = oncallproviders.For(s.list(), in.event.Key)
		return nil
	}); err != nil {
		return err
	}
	return r.a.asks(ctx, in, b, bound)
}

func (r registry) Ack(ctx context.Context, by identities.Caller, via oncallproviders.Via, incident string) error {
	var in *held
	if err := r.ask(ctx, "Ack", incident, func(tenant string, s *state) error {
		who, err := oncallproviders.Who(tenant, by)
		if err != nil {
			return err
		}
		if in = s.incidents[incident]; in == nil || in.page == nil || in.page.Status == oncallproviders.Resolved || in.page.Status == oncallproviders.Failed {
			return oncallproviders.ErrNoPage
		}
		if in.page.Status != oncallproviders.Acked {
			in.owes["ack"] = in.page.Ref != "" || in.page.Attempts > 0
			r.a.acked(ctx, in, who, via)
		}
		return nil
	}); err != nil {
		return err
	}
	r.a.settle(ctx, in)
	return nil
}

func (r registry) Pages(ctx context.Context, incident string) (out []oncallproviders.Page, err error) {
	err = r.ask(ctx, "Pages", incident, func(_ string, s *state) error {
		if in := s.incidents[incident]; in != nil && in.page != nil {
			out = append(out, *in.page)
		}
		return nil
	})
	return out, err
}

func (r registry) Watch(ctx context.Context) (out oncallproviders.Watch, err error) {
	err = r.ask(ctx, "Watch", "", func(_ string, s *state) error { out = s.watch; return nil })
	return out, err
}
