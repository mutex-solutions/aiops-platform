// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the incidents definition (07-c4-plugin-sdk.md section 8.2):
// what is open is found by its key and its alerts, for its tenant alone, and no run starts while a listener
// of the gate denies or an expected one is absent. A person ends, merges and rates one, and asks for a run
// on every key but a storm. It imports the standard library, sdk/kernel, definitions and their fakes only.
package conformance

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Seed is an incident that the provider has before a case starts.
type Seed struct {
	Tenant       string
	Key          entity.Ref
	Fingerprints []string // of its alerts, one at least
	Resolved     bool
	Alerts       []incidents.Alert // the row and the source id of the first of Fingerprints; no sender told of the others
	Changes      []string          // that were proposed for it, and are over
}

// Env is the provider under test on its root.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Investigate has the provider ask the gate about an incident of the tenant of ctx, as before a
	// run, on a root with Composition. It is nil for a provider that starts no run, which passes the
	// half obligations alone.
	Investigate func(ctx context.Context, in incidents.Incident) incidents.Verdict
	Composition *compositionfake.Reader
	Changes     map[string]string // the ids of the changes of the seeds, where the ledger gave other ones
}

// behind asks for the alerts behind the change of a seed and returns them as "<row> <source id>", sorted.
func (e *Env) behind(ctx context.Context, v incidents.Incidents, change string) (out []string, err error) {
	list, err := v.Behind(ctx, cmp.Or(e.Changes[change], change))
	return named(list), err
}

func named(list []incidents.Alert) (out []string) {
	for _, a := range list {
		out = append(out, a.Row+" "+a.SourceID)
	}
	slices.Sort(out)
	return out
}

// Mount mounts the provider under test with the seeds on a root of its own. Run calls it once per
// case.
type Mount func(t *testing.T, seeds []Seed) *Env

func ref(t *testing.T, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	cart, a, b := ref(t, "service:prod/shop/cart"), ref(t, "unmapped:a"), ref(t, "unmapped:b")
	seeds := []Seed{
		{Tenant: "acme", Key: cart, Fingerprints: []string{"old"}, Resolved: true, Alerts: []incidents.Alert{{Row: "ingest", SourceID: "old"}}, Changes: []string{"change-old"}},
		{Tenant: "acme", Key: cart, Fingerprints: []string{"one", "two"}, Alerts: []incidents.Alert{{Row: "ingest", SourceID: "one"}, {Row: "other", SourceID: "two"}}, Changes: []string{"change-1", "change-2"}},
		{Tenant: "acme", Key: a, Fingerprints: []string{"a"}, Changes: []string{"change-3"}}, {Tenant: "acme", Key: b, Fingerprints: []string{"b"}, Resolved: true}, {Tenant: "globex", Key: b, Fingerprints: []string{"b"}},
	}
	start := func(t *testing.T) (*Env, incidents.Incidents) {
		e := mount(t, seeds)
		if err := e.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		deftest.Active(t, e.Provider)
		_, _, v := deftest.Consume(t, e.Root, incidents.Key)
		return e, v
	}
	halves := []string{"obligations"}
	dispatches := mount(t, seeds).Investigate != nil
	if dispatches {
		halves = append(halves, "guard")
	}
	rec := deftest.Ran(t, "incidents", halves...)
	rec.Run(t, "open", func(t *testing.T) {
		_, v := start(t)
		acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
		on, err := v.On(acme, cart)
		if err != nil || on.ID == "" || on.Key != cart {
			t.Fatalf("incidents/open: the incident on %s is %+v, %v", cart, on, err)
		}
		for _, fp := range []string{"one", "two"} {
			if got, err := v.Holding(acme, fp); err != nil || got != on {
				t.Errorf("incidents/open: the incident with the alert %q is %+v, %v; want %+v", fp, got, err, on)
			}
		}
		for what, call := range map[string]func() (incidents.Incident, error){
			"the alert of a resolved incident":   func() (incidents.Incident, error) { return v.Holding(acme, "old") },
			"the key of a resolved incident":     func() (incidents.Incident, error) { return v.On(acme, b) },
			"an alert that another tenant has":   func() (incidents.Incident, error) { return v.Holding(globex, "one") },
			"a key that another tenant has":      func() (incidents.Incident, error) { return v.On(globex, cart) },
			"an alert that nobody has":           func() (incidents.Incident, error) { return v.Holding(acme, "none") },
			"an alert that was never identified": func() (incidents.Incident, error) { return v.Holding(acme, "") },
		} {
			if got, err := call(); !errors.Is(err, incidents.ErrNotFound) || got != (incidents.Incident{}) {
				t.Errorf("incidents/open: %s gives %+v, %v; want ErrNotFound", what, got, err)
			}
		}
		for _, c := range []struct {
			ctx  context.Context
			kind entity.Kind
			want int
		}{{acme, entity.Unmapped, 1}, {acme, entity.Service, 1}, {acme, entity.Storm, 0}, {globex, entity.Unmapped, 1}, {globex, entity.Service, 0}} {
			if n, err := v.CountOpen(c.ctx, c.kind); err != nil || n != c.want {
				t.Errorf("incidents/open: %d are open with a key of the kind %s, %v; want %d", n, c.kind, err, c.want)
			}
		}
	})
	rec.Run(t, "behind", func(t *testing.T) {
		e, v := start(t)
		none := [][2]string{{"acme", "change-none"}, {"acme", ""}} // of no incident of the tenant
		for _, s := range seeds {
			for _, id := range s.Changes {
				if got, err := e.behind(tenantsfake.As(t.Context(), "acme"), v, id); err != nil || !slices.Equal(got, named(s.Alerts)) {
					t.Errorf("incidents/behind: the alerts behind %s are %v, %v; want %v", id, got, err, named(s.Alerts))
				}
				none = append(none, [2]string{"globex", id})
			}
		}
		for _, of := range none {
			if got, err := e.behind(tenantsfake.As(t.Context(), of[0]), v, of[1]); !errors.Is(err, incidents.ErrNotFound) || len(got) != 0 {
				t.Errorf("incidents/behind: behind the change %q the tenant %s has %v, %v; want ErrNotFound", of[1], of[0], got, err)
			}
		}
	})
	rec.Run(t, "condition", func(t *testing.T) { e, v := start(t); condition(t, e, v) })
	rec.Run(t, "record", func(t *testing.T) { _, v := start(t); record(t, v) })
	rec.Run(t, "people", func(t *testing.T) { _, v := start(t); people(t, v) })
	rec.Run(t, "merge", func(t *testing.T) { e, v := start(t); merge(t, e, v) })
	rec.Run(t, "refusals", func(t *testing.T) {
		e, v := start(t)
		each := func(what string, ctx context.Context, want error) {
			t.Helper()
			_, err := v.Holding(ctx, "one")
			_, err2 := v.On(ctx, cart)
			_, err3 := v.CountOpen(ctx, entity.Service)
			_, err4 := v.Get(ctx, "none")
			_, err5 := v.List(ctx, incidents.Filter{})
			_, err6 := v.Timeline(ctx, "none", 0)
			_, err7 := v.Investigate(ctx, amy, "none")
			_, err8 := v.Behind(ctx, "none")
			for _, err := range []error{err, err2, err3, err4, err5, err6, err7, err8, v.Note(ctx, "none", "a page"), v.Close(ctx, amy, "none", ""), v.Merge(ctx, amy, "none", "other"),
				v.Rate(ctx, amy, "none", incidents.Feedback{Rating: incidents.Wrong})} {
				if !errors.Is(err, want) {
					t.Errorf("incidents/refusals: %s: %v, want %v", what, err, want)
				}
			}
		}
		each("a call with no handle", t.Context(), tenants.ErrNoTenant)
		ended, cancel := context.WithCancel(tenantsfake.As(t.Context(), "acme"))
		cancel()
		each("a call under an ended context", ended, context.Canceled)
		deftest.Dispose(t, e.Root, e.Provider)
		each("a call after the provider was disposed", tenantsfake.As(t.Context(), "acme"), kernel.ErrInactive)
	})
	if !dispatches {
		return
	}
	rec.Run(t, "gate", func(t *testing.T) {
		e, v := start(t)
		acme := tenantsfake.As(t.Context(), "acme")
		in, err := v.On(acme, cart)
		if err != nil {
			t.Fatal(err)
		}
		row := composition.Row{ID: "storm", Plugin: "conformance/listener", State: kernel.Active, Hooks: []string{incidents.Investigate.Name()}}
		expect := func(rows ...composition.Row) {
			e.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
		}
		is := func(what string, want incidents.Verdict) {
			t.Helper()
			if got := e.Investigate(acme, in); got != want {
				t.Errorf("incidents/gate: with %s the gate says %s, want %s", what, got, want)
			}
		}
		expect()
		is("no listener", incidents.Allow)
		expect(row)
		is("an expected listener that is absent", incidents.Deny)
		said, asked := incidents.Allow, incidents.Investigation{}
		listener := deftest.Plugin(row.Plugin, nil, nil, []kernel.HookUse{incidents.Investigate.Use(kernel.DefaultStage)}, func(c *kernel.Context) error {
			incidents.Investigate.On(c, kernel.DefaultStage, func(_ context.Context, i incidents.Investigation) (incidents.Verdict, error) {
				asked = i
				return said, nil
			})
			return nil
		})
		f := e.Root.Context().Intercept(composition.Key, composition.RowInfo{ID: row.ID}).Plugin(listener, nil)
		deftest.Active(t, f)
		is("a listener that allows", incidents.Allow)
		if asked.Incident != in {
			t.Errorf("incidents/gate: the listener was asked about %+v, want %+v", asked.Incident, in)
		}
		said = incidents.Deny
		is("a listener that denies", incidents.Deny)
		row.State = kernel.Failed
		expect(row)
		said = incidents.Allow
		deftest.Dispose(t, e.Root, f)
		is("an expected listener that failed", incidents.Deny)
	})
}
