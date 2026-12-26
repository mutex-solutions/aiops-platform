// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the signals definition (07-c4-plugin-sdk.md section 8.2).
// The obligations half is what a contribution owes: its routes are valid, one payload always says
// the same, a thing that is well again has the id that it had, and what is no payload of the
// family is refused without a word of it. The guard half is what the dispatcher owes, the real one
// and the fake: nobody gets in without a token, nothing is written for a request that is not
// admitted, the acknowledgement comes before the parser, and no contribution sets a type or a key.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, definitions and the fakes of signals and tenants only.
package conformance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber    *kernel.Fiber
	site     *Site
	families []Family
}

// Site is what stands around a dispatcher under test. Its tenants are acme and globex.
type Site struct {
	// Do sends a request to the public listener.
	Do func(r *http.Request) *httptest.ResponseRecorder
	// Work runs the job of the group id of the tenant of ctx once, under ctx, and returns the
	// error of that attempt.
	Work func(ctx context.Context, group string) error
	// Busy empties the bucket of the tenant, or fills it.
	Busy func(tenant string, busy bool)
	// Secret sets what the tenant and the sender of the route at path share.
	Secret func(tenant, path string, key []byte)
	// Disable makes the row, "" for one that no loader mounted, not enabled for the tenant.
	Disable func(row, tenant string)
	// Shed is how many requests of the row got the busy answer, and Held how many payloads are
	// kept for the tenant.
	Shed func(row string) int
	Held func(tenant string) int
	// Now is the clock of the dispatcher.
	Now func() time.Time
}

// Dispatcher names the fiber of a dispatcher under test, which provides signals.Key: Run runs the
// guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of a contribution under test, mounted on a root where nothing
// provides signals.Key: Run runs the obligations half on it and mounts the fake as its dispatcher.
// There is a Family for each of its routes.
func Contribution(f *kernel.Fiber, families ...Family) Subject {
	return Subject{fiber: f, families: families}
}

// Family is what a sender sends to one route, as it was recorded from the sender.
type Family struct {
	Suffix string
	// Firing and Resolved are one thing that is wrong and then well again. A route with NoResolve
	// has the first alone.
	Firing, Resolved []byte
	// Truncated is a payload that was cut, and Omitted the number that it says is missing. A sender
	// that never cuts has none.
	Truncated []byte
	Omitted   int
	// Changes are payloads of a change with what each says that it landed on.
	Changes []Landed
	// Complete is a payload that lists all there is, of a sender of findings, and Partial the same
	// with its word that it does not.
	Complete, Partial []byte
	// Foreign are payloads of other families or versions.
	Foreign [][]byte
}

// Landed is a payload of a change, with its outcome and its targets as entity.Ref prints them.
type Landed struct {
	Body    []byte
	Outcome signals.Outcome
	Targets []string
}

// Mount mounts the implementation under test on a root of its own and returns it with the root
// (ADR-059 decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

// Obligations are the ids of the cases of the obligations half, in the order Run runs them.
var Obligations = ids(obligations)

func ids(cs []check) (out []string) {
	for _, c := range cs {
		out = append(out, c.id)
	}
	return out
}

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a mount of its own;
// the first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if s.site == nil {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "signals", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "signals/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

var obligations = []check{
	{"signals/register", func(e *env) {
		if labels, _ := e.s.fiber.Effects(e.t.Context()); !slices.Contains(labels, signals.Label(e.name)) {
			e.fail("the fiber of the contribution does not hold the registration %q in its ledger: %v", signals.Label(e.name), labels)
		}
	}},
	{"signals/routes", func(e *env) {
		for _, r := range e.routes.Routes {
			if e.family(r).Firing == nil && len(e.family(r).Changes) == 0 {
				e.fail("the test of the contribution has no payload for the route %q", r.Suffix)
			}
		}
		again, err := e.i.Routes(e.t.Context())
		if err != nil || !reflect.DeepEqual(again, e.routes) {
			e.fail("Routes gives %+v and then %+v, %v", e.routes, again, err)
		}
	}},
	{"signals/same", func(e *env) {
		// A retry of the sender says the same, and two workers may read at once.
		e.each(func(r signals.Route, f Family) {
			for _, body := range f.all() {
				first := e.parse(r, body)
				var wg sync.WaitGroup
				got := make([]*signals.Parsed, 8)
				for i := range got {
					wg.Go(func() { got[i], _ = e.i.Parse(e.as("globex"), raw(r, slices.Clone(body))) })
				}
				wg.Wait()
				for _, p := range got {
					if !reflect.DeepEqual(p, first) {
						e.fail("one payload of the route %q gives %+v and %+v", r.Suffix, first, p)
					}
				}
			}
		})
	}},
	{"signals/pair", func(e *env) {
		e.each(func(r signals.Route, f Family) {
			if f.Firing == nil {
				return
			}
			on := e.parse(r, f.Firing)
			if len(on.Signals) == 0 || on.Signals[0].State != signals.Firing {
				e.fail("the firing payload of the route %q gives %+v", r.Suffix, on.Signals)
			}
			if r.NoResolve != (f.Resolved == nil) {
				e.fail("the route %q says NoResolve %v, and the test has a resolved payload: %v", r.Suffix, r.NoResolve, f.Resolved != nil)
			}
			if r.NoResolve {
				return
			}
			off := e.parse(r, f.Resolved)
			for _, s := range on.Signals {
				i := slices.IndexFunc(off.Signals, func(o signals.Signal) bool { return o.SourceID == s.SourceID })
				if i < 0 || off.Signals[i].State != signals.Resolved || off.Signals[i].IdempotencyKey != s.IdempotencyKey || off.Signals[i].Kind != s.Kind {
					e.fail("the signal %q with the key %q of the route %q has no resolved one under both: %+v", s.SourceID, s.IdempotencyKey, r.Suffix, off.Signals)
				}
			}
		})
	}},
	{"signals/truncated", func(e *env) {
		e.each(func(r signals.Route, f Family) {
			if f.Truncated == nil {
				return
			}
			if p := e.parse(r, f.Truncated); p.Truncated != f.Omitted || f.Omitted == 0 {
				e.fail("a payload of the route %q that leaves out %d gives Truncated %d", r.Suffix, f.Omitted, p.Truncated)
			}
		})
	}},
	{"signals/changes", func(e *env) {
		e.each(func(r signals.Route, f Family) {
			for i, c := range f.Changes {
				p := e.parse(r, c.Body)
				if len(p.Signals) != 1 || p.Signals[0].Kind != signals.Change || p.Signals[0].Change.Outcome != c.Outcome {
					e.fail("change %d of the route %q gives %+v, want one with the outcome %s", i, r.Suffix, p.Signals, c.Outcome)
				}
				var got []string
				for _, t := range p.Signals[0].Targets {
					got = append(got, t.String())
				}
				if want := slices.Sorted(slices.Values(c.Targets)); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
					e.fail("change %d of the route %q landed on %v, want %v", i, r.Suffix, got, want)
				}
			}
		})
	}},
	{"signals/complete", func(e *env) {
		e.each(func(r signals.Route, f Family) {
			if f.Complete == nil {
				return
			}
			if p := e.parse(r, f.Complete); !p.CompleteSnapshot || p.Snapshot == nil {
				e.fail("a complete payload of the route %q gives %v and %+v", r.Suffix, p.CompleteSnapshot, p.Snapshot)
			}
			if p := e.parse(r, f.Partial); p.CompleteSnapshot || p.Snapshot == nil {
				e.fail("a payload of the route %q that says it is not complete gives %v and %+v", r.Suffix, p.CompleteSnapshot, p.Snapshot)
			}
		})
	}},
	{"signals/foreign", func(e *env) {
		const secret = "alice@example.com"
		e.each(func(r signals.Route, f Family) {
			bodies := append(slices.Clone(f.Foreign), nil, []byte("{"), []byte("null"), []byte("[]"), []byte(`"`+secret+`"`), []byte(`{"`+secret+`":"`+secret), []byte("\xff\x00"))
			for _, body := range f.all() {
				bodies = append(bodies, body[:len(body)/2])
			}
			for _, body := range bodies {
				p, err := e.i.Parse(e.as("acme"), raw(r, body))
				if !errors.Is(err, signals.ErrPayload) || p != nil {
					e.fail("Parse of what is no payload of the route %q, %.40q = %+v, %v; want ErrPayload", r.Suffix, body, p, err)
				}
				if strings.Contains(err.Error(), secret) {
					e.fail("the error of Parse says what the payload does: %v", err)
				}
			}
		})
	}},
	{"signals/disabled", func(e *env) {
		e.rec.Disable("", "globex")
		e.each(func(r signals.Route, f Family) {
			path := strings.TrimPrefix(r.Path(e.name), signals.Prefix)
			if _, err := e.rec.Deliver(e.as("globex"), path, f.all()[0]); err == nil {
				e.fail("a contribution that is disabled for globex reads its payload")
			}
			if g, err := e.rec.Deliver(e.as("acme"), path, f.all()[0]); err != nil || len(g.Signals) == 0 {
				e.fail("the contribution is enabled for acme, and Deliver = %+v, %v", g, err)
			}
		})
	}},
	{"signals/ended", func(e *env) {
		ctx, cancel := context.WithCancel(e.as("acme"))
		cancel()
		e.each(func(r signals.Route, f Family) {
			if p, err := e.i.Parse(ctx, raw(r, f.all()[0])); p != nil || !errors.Is(err, context.Canceled) {
				e.fail("Parse under an ended context = %+v, %v; want context.Canceled", p, err)
			}
		})
	}},
	{"signals/release", func(e *env) {
		e.dispose(e.s.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the fiber of the contribution", got)
		}
		e.each(func(r signals.Route, f Family) {
			if p, err := e.i.Parse(e.as("acme"), raw(r, f.all()[0])); p != nil || !errors.Is(err, kernel.ErrInactive) {
				e.fail("Parse after the fiber of the contribution was disposed = %+v, %v; want kernel.ErrInactive", p, err)
			}
			if w := e.rec.Do(httptest.NewRequest(http.MethodPost, r.Path(e.name), nil)); w.Code != http.StatusNotFound {
				e.fail("the route %s of a contribution that left answers %d", r.Path(e.name), w.Code)
			}
		})
	}},
}

// all returns the payloads of the family that a sender sends.
func (f Family) all() (out [][]byte) {
	for _, b := range [][]byte{f.Firing, f.Resolved, f.Truncated, f.Complete, f.Partial} {
		if b != nil {
			out = append(out, b)
		}
	}
	for _, c := range f.Changes {
		out = append(out, c.Body)
	}
	return out
}

// received is when every payload of the suite came.
var received = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func raw(r signals.Route, body []byte) *signals.RawGroup {
	return &signals.RawGroup{Family: r.Family, Suffix: r.Suffix, Body: body, Received: received}
}

// env is what one case runs on.
type env struct {
	t    *testing.T
	id   string
	root *kernel.Root
	s    Subject

	reg signals.Registry // the guard half

	rec    *fake.Fake // the obligations half: the dispatcher that the suite mounted
	i      signals.Ingest
	name   string
	routes *signals.RouteList
}

// as returns a context of the tenant, for a minute.
func (e *env) as(tenant string) context.Context {
	ctx, cancel := context.WithTimeout(tenantsfake.As(e.t.Context(), tenant), time.Minute)
	e.t.Cleanup(cancel)
	return ctx
}

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) active(f *kernel.Fiber, what string) {
	e.t.Helper()
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", what, st, err)
	}
}

// mount mounts p and fails the case unless it is ACTIVE.
func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	e.active(f, p.ID)
	return f
}

func (e *env) settle() {
	e.t.Helper()
	if err := e.root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
	}
}

func (e *env) dispose(f *kernel.Fiber) { e.t.Helper(); deftest.Dispose(e.t, e.root, f) }

// obligation mounts the fake below the contribution, which waits for it.
func (e *env) obligation() {
	e.t.Helper()
	var p kernel.Plugin
	e.rec, p = fake.New()
	e.mount(p)
	e.settle()
	e.active(e.s.fiber, "the contribution")
	names := e.rec.Inventory()
	if len(names) != 1 {
		e.fail("the contribution registers %v, want one name", names)
	}
	e.name = names[0]
	e.i, _ = e.rec.Contribution(e.name)
	var err error
	if e.routes, err = e.i.Routes(e.t.Context()); err != nil {
		e.fail("Routes: %v", err)
	}
	if len(e.routes.Routes) != len(e.s.families) {
		e.fail("the contribution has %d routes and its test payloads for %d", len(e.routes.Routes), len(e.s.families))
	}
}

func (e *env) family(r signals.Route) Family {
	e.t.Helper()
	i := slices.IndexFunc(e.s.families, func(f Family) bool { return f.Suffix == r.Suffix })
	if i < 0 {
		e.fail("the test of the contribution has nothing for the route %q", r.Suffix)
	}
	return e.s.families[i]
}

func (e *env) each(do func(signals.Route, Family)) {
	e.t.Helper()
	for _, r := range e.routes.Routes {
		do(r, e.family(r))
	}
}

// parse reads a payload that the contribution has to take.
func (e *env) parse(r signals.Route, body []byte) *signals.Parsed {
	e.t.Helper()
	given := slices.Clone(body)
	p, err := e.i.Parse(e.as("acme"), raw(r, given))
	if err == nil {
		err = p.Check()
	}
	if err != nil {
		e.fail("Parse of a payload of the route %q: %v", r.Suffix, err)
	}
	if !slices.Equal(given, body) {
		e.fail("Parse changes the payload of the route %q", r.Suffix)
	}
	return p
}
