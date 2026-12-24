// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the incidents definition (07-c4-plugin-sdk.md section
// 8.1). A test hands it the alerts that were placed, and it opens, joins and raises incidents as
// 05-c3-pillars.md section 5.2 says. Its gate asks the listeners that it finds and expects those of
// the composition of the root, where there is one. It imports the standard library, sdk/kernel,
// sdk/gate and definitions only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Kept is an incident as the fake keeps it.
type Kept struct {
	incidents.Incident
	Policy, Priority string
	Fingerprints     []string // of its alerts, in the order in which they came
	Resolved         bool
	Opening          incidents.Opening // of one that Open made
	Reason           string            // that Resolve was given
}

// Fake keeps incidents, over every activation.
type Fake struct {
	calllog.Log
	rows calllog.Rows

	mu   sync.Mutex
	kept map[string][]*Kept // by tenant
	fail error
	comp composition.Reader
	gate *gate.Checker[incidents.Investigation, incidents.Verdict]
}

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{kept: map[string][]*Kept{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/incidents-fake", Provides: []kernel.AnyKey{incidents.Key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			c.When([]kernel.Dep{kernel.Need(composition.Key)}, func(w *kernel.Context) error {
				f.set(func() { f.comp = composition.Key.Of(w) })
				w.Defer("fake:composition", func(context.Context) error { f.set(func() { f.comp = nil }); return nil })
				return nil
			})
			g := incidents.Investigate.Bind(c, &f.rows, reader{f: f})
			f.set(func() { f.gate = &g })
			return incidents.Key.Provide(c, view{f, c})
		}})
}

func (f *Fake) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

// Fail makes each call fail with err, until Fail(nil).
func (f *Fake) Fail(err error) { f.set(func() { f.fail = err }) }

// Inventory is empty: the definition registers nothing.
func (*Fake) Inventory() []string { return nil }

// Apply does with an alert of the tenant what its placement says, and returns the incident that has
// it, the zero one for none. As the owner of incidents does, it judges anew what the placement
// said of the incident: only the key and the fingerprint decide.
func (f *Fake) Apply(tenant string, p signals.Placement) Kept {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Key == (entity.Ref{}) {
		return Kept{}
	}
	in := f.find(tenant, func(k *Kept) bool { return slices.Contains(k.Fingerprints, p.Fingerprint) })
	if in == nil && p.Rule == correlator.Ended {
		return Kept{}
	}
	if in == nil {
		in = f.find(tenant, func(k *Kept) bool { return k.Key == p.Key })
	}
	if in == nil {
		in = &Kept{Incident: incidents.Incident{ID: fmt.Sprintf("%s-%d", tenant, len(f.kept[tenant])+1), Key: p.Key}, Policy: p.Policy}
		f.kept[tenant] = append(f.kept[tenant], in)
	}
	if !slices.Contains(in.Fingerprints, p.Fingerprint) {
		in.Fingerprints = append(in.Fingerprints, p.Fingerprint)
	}
	in.Priority = correlator.Higher(in.Priority, p.Priority)
	return *in
}

// Resolve ends the incident of the tenant.
func (f *Fake) Resolve(tenant, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in := f.find(tenant, func(k *Kept) bool { return k.ID == id }); in != nil {
		in.Resolved = true
	}
}

// Kept returns the incidents of the tenant, the oldest first.
func (f *Fake) Kept(tenant string) (out []Kept) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.kept[tenant] {
		out = append(out, *k)
	}
	return out
}

// find is the first open incident of the tenant that is as asked. The caller holds the lock.
func (f *Fake) find(tenant string, is func(*Kept) bool) *Kept {
	if i := slices.IndexFunc(f.kept[tenant], func(k *Kept) bool { return !k.Resolved && is(k) }); i >= 0 {
		return f.kept[tenant][i]
	}
	return nil
}

// Investigate asks the gate about an incident of the tenant of ctx, as the job of a run does.
func (f *Fake) Investigate(ctx context.Context, in incidents.Incident) incidents.Verdict {
	f.mu.Lock()
	g := f.gate
	f.mu.Unlock()
	if g == nil {
		return incidents.Deny
	}
	within, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return g.Check(within, []kernel.Audience{kernel.Unscoped}, incidents.Investigation{Incident: in}).Verdict
}

// Drive asks the listeners of the gate about an incident.
func (f *Fake) Drive(ctx context.Context) error {
	within, cancel := calllog.Entry(ctx)
	defer cancel()
	key, err := entity.New(entity.Host, "ext", "driven")
	if err == nil && f.Investigate(within, incidents.Incident{ID: calllog.Text(ctx), Key: key}) != incidents.Allow {
		err = fmt.Errorf("incidents fake: a listener denies an incident on %s", key)
	}
	return err
}

// reader is the composition of the root, and with none a generation of no row.
type reader struct {
	composition.Reader
	f *Fake
}

func (r reader) now() composition.Reader {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.f.comp
}

func (r reader) Committed(s composition.Scope) (composition.Generation, bool) {
	if c := r.now(); c != nil {
		return c.Committed(s)
	}
	return composition.Generation{Scope: s}, true
}

func (r reader) Mounted(s composition.Scope) []composition.Row {
	if c := r.now(); c != nil {
		return c.Mounted(s)
	}
	return nil
}

type view struct {
	f *Fake
	c *kernel.Context
}

// ask runs fn under the lock for the tenant of ctx.
func (v view) ask(ctx context.Context, method, what string, fn func(tenant string) error) error {
	v.f.AddTenant(ctx, method, []byte(what))
	leave, ok := v.c.Enter()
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
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if v.f.fail != nil {
		return v.f.fail
	}
	return fn(h.Tenant())
}

func (v view) open(ctx context.Context, method, what string, is func(*Kept) bool) (in incidents.Incident, err error) {
	err = v.ask(ctx, method, what, func(tenant string) error {
		k := v.f.find(tenant, is)
		if k == nil {
			return incidents.ErrNotFound
		}
		in = k.Incident
		return nil
	})
	return in, err
}

func (v view) Holding(ctx context.Context, fingerprint string) (incidents.Incident, error) {
	return v.open(ctx, "Holding", fingerprint, func(k *Kept) bool { return slices.Contains(k.Fingerprints, fingerprint) })
}

func (v view) On(ctx context.Context, key entity.Ref) (incidents.Incident, error) {
	return v.open(ctx, "On", key.String(), func(k *Kept) bool { return k.Key == key })
}

func (v view) CountOpen(ctx context.Context, kind entity.Kind) (n int, err error) {
	err = v.ask(ctx, "CountOpen", "", func(tenant string) error {
		for _, k := range v.f.kept[tenant] {
			if !k.Resolved && k.Key.Kind() == kind {
				n++
			}
		}
		return nil
	})
	return n, err
}
