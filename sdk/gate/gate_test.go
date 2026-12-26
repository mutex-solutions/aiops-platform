// SPDX-License-Identifier: Apache-2.0

package gate_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type verdict string

const allow, raise, deny verdict = "allow", "raise", "deny"

type request struct{ Digest string }

type (
	owner struct{}
	trees struct{}
)

var (
	ownerKey = kernel.NewKey[owner]("approval", 0, kernel.ProviderBound())
	treesKey = kernel.NewKey[trees]("trees", 0)
	tree     = kernel.NewScope[string](treesKey)
	gates    = gate.New[request, verdict]("approval/gates", ownerKey, []verdict{allow, raise, deny}, "window", "policy")
	ackPath  = gate.New[request, verdict]("http/request", ownerKey, []verdict{allow, deny}).ProcessOnly()
)

type hook = gate.Gate[request, verdict]

type listener = func(context.Context, request) (verdict, error)

func says(v verdict) listener {
	return func(context.Context, request) (verdict, error) { return v, nil }
}

// site is an owner of the two gates on fakes, with the trees of two tenants.
type site struct {
	t         testing.TB
	root      *kernel.Root
	rows      *compositionfake.Reader
	metrics   *metricsfake.Fake
	owner     *kernel.Fiber
	gates     gate.Checker[request, verdict]
	ackPath   gate.Checker[request, verdict]
	trees     map[string]*kernel.Context
	treeOf    map[string]kernel.Audience
	disabled  map[string]bool // "<tenant> <row>"
	mu        sync.Mutex
	log       bytes.Buffer
	committed []mounted
}

type mounted struct {
	row   composition.Row
	fiber *kernel.Fiber
}

// Enabled is the tenants key as a gate reads it.
func (s *site) Enabled(ctx context.Context, row string) bool {
	h, ok := tenants.FromContext(ctx)
	return ok && !s.disabled[h.Tenant()+" "+row]
}

func (s *site) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.Write(p)
}

func (s *site) logged() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.String()
}

// newSite opens a site and commits an empty generation.
func newSite(t testing.TB) *site {
	t.Helper()
	s := open(t)
	s.commit()
	return s
}

func open(t testing.TB) *site {
	t.Helper()
	s := &site{t: t, treeOf: map[string]kernel.Audience{}, disabled: map[string]bool{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s, nil) }))
	var rows, series kernel.Plugin
	s.rows, rows = compositionfake.New()
	s.metrics, series = metricsfake.New()
	s.active(s.root.Plugin(rows, nil))
	s.active(s.root.Plugin(series, nil))
	s.trees = s.grow(s.root.Context())
	s.owner = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/owner", Provides: []kernel.AnyKey{ownerKey},
		Inject: []kernel.Dep{kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			if err := ownerKey.Provide(c, owner{}); err != nil {
				return err
			}
			s.gates = gates.Bind(c, s, composition.Key.Of(c))
			s.ackPath = ackPath.Bind(c, s, composition.Key.Of(c))
			return nil
		}}), nil)
	s.active(s.owner)
	if err := s.root.Settle(t.Context()); err != nil { // the metrics are bound
		t.Fatal(err)
	}
	return s
}

// grow mounts a provider of the trees at a context and returns the tree of each tenant.
func (s *site) grow(at *kernel.Context) map[string]*kernel.Context {
	s.t.Helper()
	out := map[string]*kernel.Context{}
	s.active(at.Plugin(kernel.Define(kernel.Plugin{ID: "test/trees", Provides: []kernel.AnyKey{treesKey}, Apply: func(c *kernel.Context, _ any) error {
		if err := treesKey.Provide(c, trees{}); err != nil {
			return err
		}
		for _, id := range []string{"one", "two"} {
			var err error
			if out[id], err = tree.With(c, id); err != nil {
				return err
			}
			if s.treeOf[id], err = tree.Audience(c, func(v string) bool { return v == id }); err != nil {
				return err
			}
		}
		return nil
	}}), nil))
	return out
}

func (s *site) active(f *kernel.Fiber) {
	s.t.Helper()
	if err := f.Await(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
}

// mount mounts a plugin of the name plugin as the row id from the context at, with one
// listener for each stage of g, and returns its fiber.
func (s *site) mount(at *kernel.Context, g *hook, plugin, id string, fn listener, stages ...string) *kernel.Fiber {
	p := kernel.Plugin{ID: plugin, Apply: func(c *kernel.Context, _ any) error {
		for _, stage := range stages {
			g.On(c, stage, fn)
		}
		return nil
	}}
	for _, stage := range stages {
		p.Hooks = append(p.Hooks, g.Use(stage))
	}
	return at.Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(kernel.Define(p), nil)
}

// listen mounts one listener on gates as the row id, which the committed generation holds.
func (s *site) listen(at *kernel.Context, id, stage string, fn listener) *kernel.Fiber {
	s.t.Helper()
	plugin := "test/" + id[strings.Index(id, "/")+1:] // the copy of a row runs its plugin
	f := s.mount(at, gates, plugin, id, fn, stage)
	s.active(f)
	s.commit(mounted{composition.Row{ID: id, Plugin: plugin, Hooks: []string{gates.Name()}}, f})
	return f
}

// commit adds rows to the committed generation: those of a tree are mounted and not of the
// composition, as the loader has it, and a row with no fiber is Scoped or PENDING.
func (s *site) commit(add ...mounted) {
	s.t.Helper()
	s.committed = append(s.committed, add...)
	g := composition.Generation{Scope: composition.ScopeProcess}
	var live []composition.Row
	for _, m := range s.committed {
		r := m.row
		if r.State = kernel.Pending; m.fiber != nil {
			r.State, _ = m.fiber.State(s.t.Context())
			live = append(live, r)
		}
		switch {
		case r.Scoped:
			g.Unmounted = append(g.Unmounted, r)
		case !strings.HasPrefix(r.ID, "@"):
			g.Rows = append(g.Rows, r)
		}
	}
	s.rows.Commit(g)
	s.rows.Mount(composition.ScopeProcess, live)
}

// audience is what the tenants key builds for the tenant.
func (s *site) audience(tenant string) []kernel.Audience {
	return []kernel.Audience{kernel.Unscoped, s.rows.Artifacts(), s.treeOf[tenant]}
}

func (s *site) as(tenant string) context.Context {
	ctx, cancel := context.WithTimeout(tenantsfake.As(s.t.Context(), tenant), time.Minute)
	s.t.Cleanup(cancel)
	return ctx
}

func (s *site) check(tenant string) gate.Decision[verdict] {
	return s.gates.Check(s.as(tenant), s.audience(tenant), request{Digest: "d"})
}

// faults is the value of the one metric.
func (s *site) faults() (n float64) {
	for _, m := range s.metrics.Series() {
		if m.Name == gate.MetricFaults {
			n += m.Value
		}
	}
	return n
}

// wants fails unless d is v with the votes, each "<row> <verdict>", or "<row> <verdict>: <cause>".
func wants(t testing.TB, d gate.Decision[verdict], v verdict, votes ...string) {
	t.Helper()
	var got []string
	for _, o := range d.Votes {
		s := o.Row + " " + string(o.Verdict)
		var f *gate.Fault
		if errors.As(o.Err, &f) {
			s += ": " + f.Cause.Error()
		}
		got = append(got, s)
	}
	if d.Verdict != v || !slices.Equal(got, votes) {
		t.Errorf("decision = %s %q, want %s %q", d.Verdict, got, v, votes)
	}
}

// errOf is the error of the vote i, nil where there is none.
func errOf(d gate.Decision[verdict], i int) error {
	if i < len(d.Votes) {
		return d.Votes[i].Err
	}
	return nil
}

const absent = "the expected listener is absent"

func TestStrictestWinsWhateverTheOrder(t *testing.T) {
	for _, order := range [][]verdict{{allow, raise, deny}, {deny, raise, allow}, {raise, deny, allow}, {raise, allow, allow}, {allow, allow, allow}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			s := newSite(t)
			want := allow
			var votes []string
			for i, v := range order {
				s.listen(s.root.Context(), fmt.Sprint("row-", i), "window", says(v))
				votes = append(votes, fmt.Sprintf("row-%d %s", i, v))
				if v == deny || v == raise && want == allow {
					want = v
				}
			}
			wants(t, s.check("one"), want, votes...)
			if s.faults() != 0 || strings.Contains(s.logged(), "ERROR") {
				t.Errorf("a verdict of a listener is counted as a fault: %v, %s", s.faults(), s.logged())
			}
		})
	}
}

func TestNoListenerGivesTheLoosest(t *testing.T) {
	s := newSite(t)
	wants(t, s.check("one"), allow)
	// A row that declares another hook, and one that is disabled, are not expected.
	s.commit(mounted{composition.Row{ID: "other", Hooks: []string{"change/pre-dispatch"}}, nil})
	g, _ := s.rows.Committed(composition.ScopeProcess)
	g.Unmounted = []composition.Row{{ID: "off", Hooks: []string{gates.Name()}, State: kernel.Pending}}
	s.rows.Commit(g)
	wants(t, s.check("one"), allow)
}

// A row that admission detached is expected until an operator disables it, whichever gate it
// names where nothing says which; one that names another gate, or none, is not.
func TestARowThatAdmissionDetachedIsExpected(t *testing.T) {
	s := newSite(t)
	const detached = ": " + absent + ": admission detached the row"
	for _, c := range []struct {
		row  composition.Row
		want string // the vote on gates, "" for none
		ack  bool   // the same on the ack path
	}{
		{composition.Row{ID: "a", Denied: true, Hooks: []string{gates.Name()}}, "a deny" + detached, false},
		{composition.Row{ID: "a", Denied: true}, "a deny" + detached, true},
		{composition.Row{ID: "a", Denied: true, Scoped: true}, "@one/a deny" + detached, false},
		{composition.Row{ID: "a", Denied: true, Hooks: []string{}}, "", false},
		{composition.Row{ID: "a", Denied: true, Hooks: []string{"change/pre-dispatch"}}, "", false},
		{composition.Row{ID: "a"}, "", false},
	} {
		s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{c.row}})
		if c.want == "" {
			wants(t, s.check("one"), allow)
		} else {
			wants(t, s.check("one"), deny, c.want)
		}
		if d := s.ackPath.Check(s.as("one"), s.audience("one")[:2], request{}); (d.Verdict == deny) != c.ack {
			t.Errorf("the ack path on %+v = %+v", c.row, d)
		}
	}
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "a", Denied: true}}})
	s.disabled["one a"] = true
	wants(t, s.check("one"), allow)
}

func TestAFailureIsTheStrictest(t *testing.T) {
	boom := errors.New("boom")
	for name, c := range map[string]struct {
		fn    listener
		cause string
		is    error
	}{
		"error":              {func(context.Context, request) (verdict, error) { return allow, boom }, "boom", boom},
		"panic":              {func(context.Context, request) (verdict, error) { panic(boom) }, "hook listener panicked: boom", boom},
		"unknown verdict":    {says("maybe"), "the answer is no verdict of the gate: maybe", gate.ErrVerdict},
		"no verdict":         {says(""), "the answer is no verdict of the gate: ", gate.ErrVerdict},
		"one it has no word": {says("deny "), "the answer is no verdict of the gate: deny ", gate.ErrVerdict},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.listen(s.root.Context(), "a", "window", c.fn)
			s.listen(s.root.Context(), "b", "window", says(allow))
			d := s.check("one")
			wants(t, d, deny, "a deny: "+c.cause, "b allow")
			if !errors.Is(errOf(d, 0), c.is) {
				t.Errorf("the error %v does not match %v", errOf(d, 0), c.is)
			}
		})
	}
}

// lagging is a context whose deadline passes while its timer has not run yet, as on a busy host.
type lagging struct {
	context.Context
	end time.Time
}

func (l lagging) Deadline() (time.Time, bool) { return l.end, true }

// A listener that is late, or that ignores its context, does not hold the check, and what it
// says afterwards changes nothing.
func TestAMissedDeadlineIsTheStrictest(t *testing.T) {
	// Let the clock run only once the listener waits.
	timed := func(name string, check func(*testing.T)) {
		t.Run(name, func(t *testing.T) { synctest.Test(t, check) })
	}
	timed("honours its context", func(t *testing.T) {
		s := newSite(t)
		s.listen(s.root.Context(), "a", "window", func(ctx context.Context, _ request) (verdict, error) {
			<-ctx.Done()
			return allow, nil
		})
		ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), "one"), 20*time.Millisecond)
		defer cancel()
		d := s.gates.Check(ctx, s.audience("one"), request{})
		wants(t, d, deny, "a deny: the listener did not answer in time: context deadline exceeded")
		if !errors.Is(errOf(d, 0), context.DeadlineExceeded) || !errors.Is(errOf(d, 0), gate.ErrNoAnswer) {
			t.Errorf("err = %v", errOf(d, 0))
		}
	})
	t.Run("answers just after", func(t *testing.T) {
		s := newSite(t)
		end := make(chan context.CancelFunc, 1)
		s.listen(s.root.Context(), "a", "window", func(context.Context, request) (verdict, error) {
			(<-end)()
			return allow, nil
		})
		for range 200 {
			ctx, cancel := context.WithCancel(s.as("one"))
			end <- cancel
			if d := s.gates.Check(ctx, s.audience("one"), request{}); d.Verdict != deny {
				t.Fatalf("an answer after the end of the check counts: %+v", d)
			}
		}
	})
	timed("answers past the deadline of a context that has not heard of it", func(t *testing.T) {
		s := newSite(t)
		s.listen(s.root.Context(), "a", "window", func(ctx context.Context, _ request) (verdict, error) {
			end, _ := ctx.Deadline()
			time.Sleep(time.Until(end))
			return allow, nil
		})
		s.listen(s.root.Context(), "b", "window", says(allow))
		ctx := lagging{tenantsfake.As(t.Context(), "one"), time.Now().Add(20 * time.Millisecond)}
		d := s.gates.Check(ctx, s.audience("one"), request{})
		wants(t, d, deny, "a deny: the listener did not answer in time: context deadline exceeded",
			"b deny: the time ended before the listener was asked: context deadline exceeded")
		if !errors.Is(errOf(d, 0), context.DeadlineExceeded) || !errors.Is(errOf(d, 0), gate.ErrNoAnswer) {
			t.Errorf("err = %v", errOf(d, 0))
		}
		if ctx.Err() != nil || !errors.Is(errOf(d, 1), gate.ErrNotAsked) {
			t.Errorf("ctx = %v, second listener = %v", ctx.Err(), errOf(d, 1))
		}
	})
	t.Run("ignores its context", func(t *testing.T) {
		s := newSite(t)
		ctx, cancel := context.WithCancel(s.as("one"))
		release, left := make(chan struct{}), make(chan struct{})
		s.listen(s.root.Context(), "a", "window", says(allow))
		s.listen(s.root.Context(), "b", "window", func(context.Context, request) (verdict, error) {
			defer close(left)
			cancel()
			<-release
			return allow, nil
		})
		s.listen(s.root.Context(), "c", "window", says(allow))
		d := s.gates.Check(ctx, s.audience("one"), request{})
		want := []string{"a allow", "b deny: the listener did not answer in time: context canceled",
			"c deny: the time ended before the listener was asked: context canceled"}
		wants(t, d, deny, want...)
		close(release)
		if len(d.Votes) == 3 {
			<-left
		}
		s.active(s.owner)
		wants(t, d, deny, want...)
	})
}

// A check holds the lease on the fiber of the listener that it asks: the fiber is not disposed
// before the answer is there.
func TestAListenerStaysWhileItIsAsked(t *testing.T) {
	s := newSite(t)
	asked, free, gone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "a"}).Plugin(kernel.Define(kernel.Plugin{ID: "test/a", Hooks: []kernel.HookUse{gates.Use("window")},
		Apply: func(c *kernel.Context, _ any) error {
			c.Defer("gone", func(context.Context) error { close(gone); return nil })
			gates.On(c, "window", func(context.Context, request) (verdict, error) {
				close(asked)
				<-free
				return allow, nil
			})
			return nil
		}}), nil)
	s.active(f)
	s.commit(mounted{composition.Row{ID: "a", Plugin: "test/a", Hooks: []string{gates.Name()}}, f})
	answer := make(chan gate.Decision[verdict], 1)
	go func() { answer <- s.check("one") }()
	<-asked
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gone:
		t.Error("the fiber of the listener was disposed while a check waited in it")
	case <-time.After(200 * time.Millisecond):
	}
	close(free)
	wants(t, <-answer, allow, "a allow")
	<-gone
}

func TestAnExpectedListenerThatIsNotThereDenies(t *testing.T) {
	expect := func(id string) composition.Row {
		return composition.Row{ID: id, Plugin: "test/" + id, Hooks: []string{gates.Name()}}
	}
	t.Run("absent", func(t *testing.T) { // ACTIVE, and nothing listens
		s := newSite(t)
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "a"}).Plugin(kernel.Define(kernel.Plugin{ID: "test/a", Hooks: []kernel.HookUse{gates.Use("window")},
			Apply: func(*kernel.Context, any) error { return nil }}), nil)
		s.active(f)
		s.commit(mounted{expect("a"), f})
		d := s.check("one")
		wants(t, d, deny, "a deny: "+absent)
		if got, want := fmt.Sprint(errOf(d, 0)), "gate approval/gates: row a is ACTIVE: "+absent; got != want {
			t.Errorf("err = %q, want %q", got, want)
		}
	})
	t.Run("pending", func(t *testing.T) {
		s := newSite(t)
		s.commit(mounted{expect("a"), nil})
		s.listen(s.root.Context(), "b", "window", says(allow))
		d := s.check("one")
		wants(t, d, deny, "b allow", "a deny: "+absent)
		var f *gate.Fault
		if !errors.As(errOf(d, 1), &f) || f.Gate != gates.Name() || f.Row != "a" || f.State != kernel.Pending || !errors.Is(f, gate.ErrAbsent) {
			t.Errorf("the denial names %+v", f)
		}
		if log := s.logged(); s.faults() != 1 || !strings.Contains(log, "level=ERROR") || !strings.Contains(log, "gate=approval/gates row=a state=PENDING") {
			t.Errorf("the denial is counted %v times and logged as %q", s.faults(), log)
		}
	})
	t.Run("loading", func(t *testing.T) { // it listens already, and is not ACTIVE
		s := newSite(t)
		listens, release := make(chan struct{}), make(chan struct{})
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "a"}).Plugin(kernel.Define(kernel.Plugin{
			ID: "test/a", Hooks: []kernel.HookUse{gates.Use("window")}, Apply: func(c *kernel.Context, _ any) error {
				gates.On(c, "window", says(allow))
				close(listens)
				<-release
				return nil
			}}), nil)
		<-listens
		s.commit(mounted{expect("a"), f})
		d := s.check("one")
		wants(t, d, deny, "a allow", "a deny: "+absent)
		if !strings.Contains(fmt.Sprint(errOf(d, 1)), "row a is LOADING") {
			t.Errorf("err = %v", errOf(d, 1))
		}
		close(release)
		s.active(f)
		s.commit()
		wants(t, s.check("one"), allow, "a allow")
	})
	t.Run("failed", func(t *testing.T) {
		s := newSite(t)
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "a"}).Plugin(kernel.Define(kernel.Plugin{ID: "test/a", Hooks: []kernel.HookUse{gates.Use("window")},
			Apply: func(c *kernel.Context, _ any) error {
				gates.On(c, "window", says(allow))
				return errors.New("no")
			}}), nil)
		_ = f.Await(t.Context())
		s.commit(mounted{expect("a"), f})
		d := s.check("one")
		wants(t, d, deny, "a deny: "+absent)
		if !strings.Contains(fmt.Sprint(errOf(d, 0)), "row a is FAILED") {
			t.Errorf("err = %v", errOf(d, 0))
		}
	})
	t.Run("unloading", func(t *testing.T) {
		s := newSite(t)
		release, entered := make(chan struct{}), make(chan struct{})
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "a"}).Plugin(kernel.Define(kernel.Plugin{ID: "test/a", Hooks: []kernel.HookUse{gates.Use("window")},
			Apply: func(c *kernel.Context, _ any) error {
				gates.On(c, "window", says(allow))
				c.Go("holds the unload", func(ctx context.Context) error {
					<-ctx.Done()
					close(entered)
					<-release
					return nil
				})
				return nil
			}}), nil)
		s.active(f)
		s.commit(mounted{expect("a"), f})
		wants(t, s.check("one"), allow, "a allow")
		gone := make(chan error, 1)
		go func() { gone <- f.Dispose(t.Context()) }()
		<-entered
		wants(t, s.check("one"), deny, "a deny: "+absent) // before the reader sees it
		s.commit()
		d := s.check("one")
		wants(t, d, deny, "a deny: "+absent)
		if !strings.Contains(fmt.Sprint(errOf(d, 0)), "row a is UNLOADING") {
			t.Errorf("err = %v", errOf(d, 0))
		}
		close(release)
		if err := <-gone; err != nil {
			t.Error(err)
		}
	})
	t.Run("one stage of two", func(t *testing.T) {
		s := newSite(t)
		f := s.mount(s.root.Context(), gates, "test/a", "a", says(allow), "window")
		s.active(f)
		r := expect("a")
		r.Hooks = append(r.Hooks, gates.Name()) // it declares both stages
		s.commit(mounted{r, f})
		wants(t, s.check("one"), deny, "a allow", "a deny: "+absent)
	})
	t.Run("no generation", func(t *testing.T) {
		s := open(t)
		wants(t, s.check("one"), deny, " deny: no generation is committed")
	})
}

func TestAListenerThatAllowsCannotLoosen(t *testing.T) {
	s := newSite(t)
	s.listen(s.root.Context(), "a", "window", says(deny))
	for _, id := range []string{"b", "c"} { // after it, and in the later stage
		s.listen(s.root.Context(), id, map[string]string{"b": "window", "c": "policy"}[id], says(allow))
	}
	wants(t, s.check("one"), deny, "a deny", "b allow", "c allow")
	s.commit(mounted{composition.Row{ID: "gone", Hooks: []string{gates.Name()}}, nil})
	wants(t, s.check("one"), deny, "a deny", "b allow", "c allow", "gone deny: "+absent)
}

// The listeners of the tree of another tenant, and those of a row that is not enabled for the
// tenant, never run, whichever audience reaches them (ADR-065 decision 7).
func TestAnotherTenantsListenerIsNotAsked(t *testing.T) {
	s := newSite(t)
	var mu sync.Mutex
	asked := map[string]int{}
	hears := func(id string) listener {
		return func(ctx context.Context, _ request) (verdict, error) {
			mu.Lock()
			defer mu.Unlock()
			asked[id]++
			return allow, nil
		}
	}
	artifact, err := s.rows.Under("pack")
	if err != nil {
		t.Fatal(err)
	}
	s.listen(s.root.Context(), "plain", "window", hears("plain"))
	s.listen(artifact, "pack", "window", hears("pack"))
	both := s.grow(artifact.Isolate(treesKey))
	for _, tenant := range []string{"one", "two"} {
		id := "@" + tenant + "/freeze"
		s.listen(s.trees[tenant], id, "window", hears(id))
		// The copy of the row of an artifact holds both scopes, so two audiences reach it.
		id = "@" + tenant + "/copy"
		s.listen(both[tenant], id, "window", hears(id))
	}
	s.commit(
		mounted{composition.Row{ID: "freeze", Plugin: "test/freeze", Hooks: []string{gates.Name()}, Scoped: true}, nil},
		mounted{composition.Row{ID: "copy", Plugin: "test/copy", Origin: "pack", Hooks: []string{gates.Name()}, Scoped: true}, nil})
	if d := s.check("one"); d.Verdict != allow || len(d.Votes) != 4 {
		t.Errorf("decision = %+v", d)
	}
	want := map[string]int{"plain": 1, "pack": 1, "@one/freeze": 1, "@one/copy": 1}
	if fmt.Sprint(asked) != fmt.Sprint(want) {
		t.Errorf("tenant one asked %v, want %v", asked, want)
	}
	clear(asked)
	s.disabled["two plain"], s.disabled["two copy"] = true, true
	if d := s.check("two"); d.Verdict != allow || len(d.Votes) != 2 {
		t.Errorf("decision = %+v", d)
	}
	if want := map[string]int{"pack": 1, "@two/freeze": 1}; fmt.Sprint(asked) != fmt.Sprint(want) {
		t.Errorf("tenant two asked %v, want %v", asked, want)
	}
}

// Every tenant must have the copy of a row of tenant scope (ADR-065 decision 5).
func TestAMissingCopyInTheTreeDenies(t *testing.T) {
	s := newSite(t)
	s.listen(s.trees["one"], "@one/freeze", "window", says(allow))
	s.commit(mounted{composition.Row{ID: "freeze", Plugin: "test/freeze", Hooks: []string{gates.Name()}, Scoped: true}, nil})
	wants(t, s.check("one"), allow, "@one/freeze allow")
	d := s.check("two")
	wants(t, d, deny, "@two/freeze deny: "+absent)
	if !strings.Contains(fmt.Sprint(errOf(d, 0)), "row @two/freeze is PENDING") {
		t.Errorf("err = %v", errOf(d, 0))
	}
	s.disabled["two freeze"] = true
	wants(t, s.check("two"), allow)
}

func TestAForeignDispatcherIsErrNotOwner(t *testing.T) {
	s := newSite(t)
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/foreign", Inject: []kernel.Dep{kernel.Need(composition.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			gates.Bind(c, s, composition.Key.Of(c))
			return nil
		}}), nil)
	if err := f.Await(t.Context()); !errors.Is(err, kernel.ErrNotOwner) {
		t.Errorf("a bind of a fiber that does not provide the key = %v, want ErrNotOwner", err)
	}
}

// A check that cannot reach its listeners is refused before one is asked.
func TestACheckThatNamesTooLittleIsRefused(t *testing.T) {
	s := newSite(t)
	s.listen(s.root.Context(), "a", "window", func(context.Context, request) (verdict, error) {
		t.Error("a listener is asked")
		return allow, nil
	})
	timed, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	over, cancel := context.WithCancel(s.as("one"))
	cancel()
	for name, c := range map[string]struct {
		ctx context.Context
		aud []kernel.Audience
		is  error
	}{
		"empty audience": {s.as("one"), nil, gate.ErrNoAudience},
		"no deadline":    {tenantsfake.As(t.Context(), "one"), s.audience("one"), gate.ErrNoDeadline},
		"no handle":      {timed, s.audience("one"), tenants.ErrNoTenant},
		"empty handle":   {tenants.With(timed, tenants.Handle{}), s.audience("one"), tenants.ErrNoTenant},
		"ended context":  {over, s.audience("one"), context.Canceled},
	} {
		d := s.gates.Check(c.ctx, c.aud, request{})
		if d.Verdict != deny || len(d.Votes) != 1 || !errors.Is(errOf(d, 0), c.is) {
			t.Errorf("%s: %+v, want deny for %v", name, d, c.is)
		}
	}
	if s.faults() != 5 {
		t.Errorf("%v refusals are counted, want 5", s.faults())
	}
}

// The order is the declared stage, then the plugin id, over all the audiences and whatever
// the order of registration.
func TestTheOrderIsStageThenPlugin(t *testing.T) {
	s := newSite(t)
	artifact, err := s.rows.Under("pack")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var heard []string
	add := func(at *kernel.Context, plugin, id, stage string) {
		f := s.mount(at, gates, plugin, id, func(context.Context, request) (verdict, error) {
			mu.Lock()
			defer mu.Unlock()
			heard = append(heard, id)
			return allow, nil
		}, stage)
		s.active(f)
		s.commit(mounted{composition.Row{ID: id, Plugin: plugin, Hooks: []string{gates.Name()}}, f})
	}
	add(s.root.Context(), "test/a", "z4", "policy")
	add(s.root.Context(), "test/c", "z3", "window")
	add(artifact, "test/b", "z2", "window")
	add(s.root.Context(), "test/a", "z1", "window")
	d := s.check("one")
	want := []string{"z1", "z2", "z3", "z4"}
	if !slices.Equal(heard, want) {
		t.Errorf("the listeners ran in the order %v, want %v", heard, want)
	}
	wants(t, d, allow, "z1 allow", "z2 allow", "z3 allow", "z4 allow")
}

// A gate of the ack path never waits for a tree: a row of a tree cannot listen on it, and one
// of tenant scope is not expected (07-c4-plugin-sdk.md §3.4).
func TestTheAckPathAdmitsProcessRowsOnly(t *testing.T) {
	s := newSite(t)
	f := s.mount(s.trees["one"], ackPath, "test/limit", "@one/limit", says(allow), kernel.DefaultStage)
	if err := f.Await(t.Context()); !errors.Is(err, gate.ErrProcessOnly) {
		t.Errorf("a listener in a tree = %v, want ErrProcessOnly", err)
	}
	p := s.mount(s.root.Context(), ackPath, "test/rate", "rate", says(allow), kernel.DefaultStage)
	s.active(p)
	s.commit(mounted{composition.Row{ID: "limit", Hooks: []string{ackPath.Name()}, Scoped: true}, nil},
		mounted{composition.Row{ID: "rate", Hooks: []string{ackPath.Name()}}, p})
	wants(t, s.ackPath.Check(s.as("one"), s.audience("one")[:2], request{}), allow, "rate allow")
}

// A check dies with the activation that bound it, one that waits for a listener too.
func TestACheckOfALeavingOwnerDenies(t *testing.T) {
	s := newSite(t)
	entered := make(chan struct{})
	s.listen(s.root.Context(), "a", "window", func(ctx context.Context, _ request) (verdict, error) {
		close(entered)
		<-ctx.Done()
		return allow, nil
	})
	got := make(chan gate.Decision[verdict], 1)
	go func() { got <- s.check("one") }()
	select {
	case <-entered:
	case d := <-got:
		t.Fatalf("no listener is asked: %+v", d)
	}
	if err := s.owner.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := <-got; d.Verdict != deny || !errors.Is(errOf(d, 0), kernel.ErrInactive) {
		t.Errorf("a check whose owner leaves = %+v", d)
	}
	if err := s.owner.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := s.check("one"); d.Verdict != deny || !errors.Is(errOf(d, 0), kernel.ErrInactive) {
		t.Errorf("a check of an owner that left = %+v", d)
	}
}

// The kernel ends the directory of a site before it ends the owner that needs it. A check in between
// has nobody who turned a listener off, so the row is expected as before (ADR-066 decision 6).
func TestADirectoryThatLeftTurnsNoListenerOff(t *testing.T) {
	s := newSite(t)
	s.commit(mounted{row: composition.Row{ID: "a", Plugin: "test/a", Hooks: []string{gates.Name()}}})
	_, dir := tenantsfake.New()
	left := s.root.Plugin(dir, nil)
	s.active(left)
	var k gate.Checker[request, verdict]
	if err := errors.Join(s.owner.Dispose(t.Context()), s.owner.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	var held tenants.Tenants
	s.active(s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error { held = tenants.Key.Of(c); return nil }}), nil))
	s.active(s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/owner", Provides: []kernel.AnyKey{ownerKey},
		Inject: []kernel.Dep{kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			k = gates.Bind(c, held, composition.Key.Of(c))
			return ownerKey.Provide(c, owner{})
		}}), nil))
	check := func() gate.Decision[verdict] {
		return k.Check(s.as("acme"), []kernel.Audience{kernel.Unscoped}, request{})
	}
	wants(t, check(), deny, "a deny: "+absent)
	if err := errors.Join(left.Dispose(t.Context()), left.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	wants(t, check(), deny, "a deny: "+absent)
}

func TestABadDeclarationPanics(t *testing.T) {
	for name, declare := range map[string]func(){
		"one verdict":      func() { gate.New[request, verdict]("a/b", ownerKey, []verdict{deny}) },
		"repeated verdict": func() { gate.New[request, verdict]("a/b", ownerKey, []verdict{allow, deny, allow}) },
		"no owner":         func() { gate.New[request, verdict]("a/b", nil, []verdict{allow, deny}) },
		"repeated stage":   func() { gate.New[request, verdict]("a/b", ownerKey, []verdict{allow, deny}, "x", "x") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			declare()
		}()
	}
	var h kernel.AnyHook = gates // a Gate stands where a hook of the kernel does
	if sealed, ok := kernel.HookSealed(h); sealed || !ok || h.Name() != "approval/gates" || gates.Owner().Name() != ownerKey.Name() {
		t.Errorf("the gate is the hook %s of %s, sealed %v, %v", h.Name(), gates.Owner().Name(), sealed, ok)
	}
}

// A refused registration fails the fiber, as one of a kernel.Event does.
func TestABadRegistrationIsRefused(t *testing.T) {
	s := newSite(t)
	for name, c := range map[string]struct {
		apply func(*kernel.Context)
		is    error
	}{
		"nil listener":     {func(c *kernel.Context) { gates.On(c, "window", nil) }, kernel.ErrHook},
		"nil context":      {func(*kernel.Context) { gates.On(nil, "window", says(allow)) }, kernel.ErrHook},
		"undeclared stage": {func(c *kernel.Context) { gates.On(c, "policy", says(allow)) }, kernel.ErrHookUndeclared},
		"unknown stage":    {func(c *kernel.Context) { gates.On(c, "last", says(allow)) }, kernel.ErrStage},
	} {
		f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/bad", Hooks: []kernel.HookUse{gates.Use("window")},
			Apply: func(ctx *kernel.Context, _ any) error { c.apply(ctx); return nil }}), nil)
		if err := f.Await(t.Context()); !errors.Is(err, c.is) {
			t.Errorf("%s = %v, want %v", name, err, c.is)
		}
	}
}

// A listener that joins a gate never loosens it, whatever it answers.
func FuzzStrictestIsMonotonic(f *testing.F) {
	for _, seed := range []string{"", "\x00", "\x02\x00", "\x00\x01\x02\x03\x04\x05\x06\x07", "\x05\x00\x00", "\x81\x80\x02"} {
		f.Add([]byte(seed))
	}
	rank := map[verdict]int{allow: 0, raise: 1, deny: 2}
	f.Fuzz(func(t *testing.T, answers []byte) {
		if len(answers) > 12 {
			answers = answers[:12]
		}
		s := newSite(t)
		last, strictest := 0, 0
		if d := s.check("one"); d.Verdict != allow {
			t.Fatalf("a gate with no listener gives %q", d.Verdict)
		}
		for i, b := range answers {
			// The low bits are the answer: the verdicts, one unknown, an error, a panic, a row
			// that is absent and a row that is off for the tenant. The high bit is the stage.
			stage, id, want := "window", fmt.Sprintf("row-%02d", i), 2
			if b&0x80 != 0 {
				stage = "policy"
			}
			switch b % 8 {
			case 0, 1, 2:
				want = int(b % 8)
				s.listen(s.root.Context(), id, stage, says([]verdict{allow, raise, deny}[want]))
			case 3:
				s.listen(s.root.Context(), id, stage, says("loosest"))
			case 4:
				s.listen(s.root.Context(), id, stage, func(context.Context, request) (verdict, error) { return allow, errors.New("no") })
			case 5:
				s.listen(s.root.Context(), id, stage, func(context.Context, request) (verdict, error) { panic("no") })
			case 6:
				s.commit(mounted{composition.Row{ID: id, Hooks: []string{gates.Name()}}, nil})
			case 7:
				want, s.disabled["one "+id] = 0, true
				s.listen(s.root.Context(), id, stage, says(deny))
			}
			strictest = max(strictest, want)
			got, ok := rank[s.check("one").Verdict]
			if !ok || got < last || got != strictest {
				t.Fatalf("after %v the verdict has rank %d, was %d, the strictest answer is %d", answers[:i+1], got, last, strictest)
			}
			last = got
		}
	})
}
