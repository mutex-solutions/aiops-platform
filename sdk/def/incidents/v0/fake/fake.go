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
	incidents.Record
	Fingerprints []string          // of its alerts, in the order in which they came
	Resolved     bool              // it has ended
	Opening      incidents.Opening // of one that Open made
	Reason       string            // that Resolve was given
	Lines        []incidents.Entry
	changes      []string          // of Tie
	behind       []incidents.Alert // of the changes
}

// Fake keeps incidents, over every activation.
type Fake struct {
	calllog.Log
	rows calllog.Rows
	comp calllog.Followed[composition.Reader]

	mu   sync.Mutex
	kept map[string][]*Kept // by tenant
	fail error
	gate *gate.Checker[incidents.Investigation, incidents.Verdict]
}

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{kept: map[string][]*Kept{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/incidents-fake", Provides: []kernel.AnyKey{incidents.Key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			f.comp.Follow(c, composition.Key)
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
		in = f.opens(tenant, incidents.Record{Incident: incidents.Incident{Key: p.Key}, Title: "Alerts on " + p.Key.String(), Pillar: "incident", Basis: p.Basis, Policy: p.Policy}, p.Rule)
	}
	if !slices.Contains(in.Fingerprints, p.Fingerprint) {
		in.joins(incidents.Alert{Fingerprint: p.Fingerprint, Name: p.Fingerprint, Firing: true, Joined: time.Now(), Seen: time.Now()})
	}
	in.Priority = correlator.Higher(in.Priority, p.Priority)
	return *in
}

// opens adds an open incident of the tenant. The caller holds the lock.
func (f *Fake) opens(tenant string, r incidents.Record, rule string) *Kept {
	r.ID, r.State, r.Opened, r.Updated = fmt.Sprintf("%s-%d", tenant, len(f.kept[tenant])+1), incidents.Open, time.Now(), time.Now()
	in := &Kept{Record: r}
	in.line(incidents.TopicOpened, "", rule, "The incident opens")
	f.kept[tenant] = append(f.kept[tenant], in)
	return in
}

func (k *Kept) joins(a incidents.Alert) {
	k.Fingerprints, k.Members = append(k.Fingerprints, a.Fingerprint), append(k.Members, a)
	k.Total++
	k.Firing++
	if len(k.Runs) > 0 && !k.Runs[0].Started.IsZero() {
		k.Runs[0].AlertsAfter++
	}
}

func (k *Kept) line(kind, actor, rule, text string) {
	l := incidents.Entry{Seq: len(k.Lines) + 1, At: time.Now(), Kind: kind, Actor: actor, Rule: rule, Text: text}
	if e, tells := k.Tells(l); tells {
		if len(k.Runs) > 0 && (kind == incidents.TopicCompleted || kind == incidents.TopicJoined) {
			e.Run, e.Uncovered = k.Runs[0].ID, k.Runs[0].Uncovered() != ""
		}
		l.Detail = e.Marks(nil)
	}
	k.Lines = append(k.Lines, l)
}

func (k *Kept) ends(state incidents.State, kind, actor, text string) {
	k.State, k.Resolved, k.Closed = state, true, time.Now()
	if len(k.Runs) > 0 && !k.Runs[0].Over() {
		k.Runs[0].State = incidents.RunCancelled
	}
	k.line(kind, actor, "", text)
}

// Resolve ends the incident of the tenant.
func (f *Fake) Resolve(tenant, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in := f.find(tenant, func(k *Kept) bool { return k.ID == id }); in != nil {
		in.ends(incidents.Resolved, incidents.TopicResolved, "", "Every alert has cleared")
	}
}

// Finish ends the last run of the incident as r says, whose start is now where it has none: what
// joins later is not covered by it.
func (f *Fake) Finish(tenant, id string, r incidents.Run) {
	f.mu.Lock()
	defer f.mu.Unlock()
	in := f.find(tenant, func(k *Kept) bool { return k.ID == id })
	if in == nil || len(in.Runs) == 0 {
		return
	}
	r.ID, r.By, r.Asked = in.Runs[0].ID, in.Runs[0].By, in.Runs[0].Asked
	if r.Started.IsZero() {
		r.Started = time.Now()
	}
	in.Runs[0], in.State = r, incidents.Open
	in.line(incidents.TopicCompleted, "", "", "The investigation ends")
}

// Tie makes the change one of the incident of the tenant, with alerts as the ones that it has now.
func (f *Fake) Tie(tenant, id, changeID string, alerts ...incidents.Alert) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.kept[tenant] {
		if k.ID == id {
			k.changes, k.behind = append(k.changes, changeID), alerts
		}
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

// reader is the composition of the root, and with none, or before its first commit, a generation of no
// row.
type reader struct {
	composition.Reader
	f *Fake
}

func (r reader) Committed(s composition.Scope) (composition.Generation, bool) {
	if c := r.f.comp.Get(); c != nil {
		if g, ok := (*c).Committed(s); ok {
			return g, true
		}
	}
	return composition.Generation{Scope: s}, true
}

func (r reader) Mounted(s composition.Scope) []composition.Row {
	if c := r.f.comp.Get(); c != nil {
		return (*c).Mounted(s)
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

func (v view) Behind(ctx context.Context, changeID string) (out []incidents.Alert, err error) {
	err = v.ask(ctx, "Behind", changeID, func(tenant string) error {
		for _, k := range v.f.kept[tenant] {
			if slices.Contains(k.changes, changeID) {
				for out = slices.Clone(k.behind); k.Into != ""; { // which has the alerts of k beside its own
					k = v.f.kept[tenant][slices.IndexFunc(v.f.kept[tenant], func(o *Kept) bool { return o.ID == k.Into })]
					out = append(out, k.behind...)
				}
				return nil
			}
		}
		return incidents.ErrNotFound
	})
	return out, err
}
