// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the verifiers definition (07-c4-plugin-sdk.md section 8.2).
// The obligations half is what a verifier owes: it answers its own question, the same for one
// change each time, and stops with its context and its row. The guard half is what the ledger of
// changes owes, the real one and the fake: the verdict that Judge gives and no other, once for each
// change, whatever a verifier does.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel and definitions with their fakes only.
package conformance

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	known map[verifiers.Finding]changes.Change
}

// Site is what stands around a dispatcher under test.
type Site struct {
	// Tenants is the fake of tenants that the root holds.
	Tenants *tenantsfake.Fake
	// Round has the dispatcher check a change of the tenant that was applied, once, in the last
	// round of its window where last is true, and returns the change as the ledger holds it then.
	// Each call is about a change of its own, whose plan has parameters, and calls may be made at once.
	Round func(ctx context.Context, tenant string, last bool) (changes.Change, error)
}

// Dispatcher names the fiber of a dispatcher under test, which provides verifiers.Key: Run runs
// the guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of a verifier under test, mounted on a root where nothing provides
// verifiers.Key: Run runs the obligations half on it and mounts the fake as its dispatcher. known,
// of which there is one or none, holds for each finding of the verifier a change of acme on which
// it has to find that. plugin check has none, and the cases then ask about a made-up change.
func Contribution(f *kernel.Fiber, known ...map[verifiers.Finding]changes.Change) Subject {
	s := Subject{fiber: f}
	if len(known) > 0 {
		s.known = known[0]
	}
	return s
}

// Mount mounts the implementation under test on a root of its own and returns it with the root
// (ADR-059 decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a mount of its own;
// the first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards(), (*env).guard
	if s.site == nil {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "verifiers", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "verifiers/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, Subject: s}
			setup(e)
			c.run(e)
		})
	}
}

var obligations = []check{
	{"verifiers/register", func(e *env) {
		if labels, _ := e.fiber.Effects(e.t.Context()); !slices.Contains(labels, verifiers.Label(e.name)) {
			e.fail("the verifier's fiber does not hold the registration %q in its ledger: %v", verifiers.Label(e.name), labels)
		}
	}},
	{"verifiers/finds", func(e *env) {
		for want, c := range e.known {
			for range 2 {
				if got, err := e.v.Verify(e.as("acme"), c); err != nil || got != want {
					e.fail("Verify of a change on which the verifier has to find %s = %q, %v", want, got, err)
				}
			}
		}
	}},
	{"verifiers/answers", func(e *env) {
		// The fake takes what is no answer to the question for a failure.
		for _, last := range []bool{false, true} {
			for _, c := range append(slices.Collect(maps.Values(e.known)), changes.Change{ID: "change-0"}) {
				if _, _, _, err := e.rec.Round(e.as("acme"), c, last); err != nil {
					e.fail("Round = %v", err)
				}
			}
		}
		for _, a := range e.rec.Asked() {
			if a.Err != nil && a.ChangeID != "change-0" || errors.Is(a.Err, fake.ErrAnswer) {
				e.fail("Verify of %s is no answer to %s: %v", a.ChangeID, a.Answer.Question, a.Err)
			}
		}
	}},
	{"verifiers/disabled", func(e *env) {
		e.rec.Disable("", "globex")
		for tenant, want := range map[string]bool{"globex": false, "acme": true} {
			before := len(e.rec.Asked())
			if _, _, _, err := e.rec.Round(e.as(tenant), changes.Change{ID: "change-0"}, true); err != nil || (len(e.rec.Asked()) > before) != want {
				e.fail("a verifier that is disabled for globex was asked for %s: %v (%v)", tenant, !want, err)
			}
		}
	}},
	{"verifiers/ended", func(e *env) {
		ctx, cancel := context.WithCancel(e.as("acme"))
		cancel()
		if f, err := e.v.Verify(ctx, changes.Change{ID: "change-0"}); f != "" || !errors.Is(err, context.Canceled) {
			e.fail("Verify under an ended context = %q, %v; want context.Canceled", f, err)
		}
	}},
	{"verifiers/release", func(e *env) {
		deftest.Dispose(e.t, e.root, e.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the verifier's fiber", got)
		}
		if f, err := e.v.Verify(e.as("acme"), changes.Change{ID: "change-0"}); f != "" || !errors.Is(err, kernel.ErrInactive) {
			e.fail("Verify after the verifier's fiber was disposed = %q, %v; want kernel.ErrInactive", f, err)
		}
	}},
}

func guards() []check {
	out := []check{
		{"verifiers/guard-register", func(e *env) {
			f := e.finds("a", verifiers.Condition, verifiers.Cleared)
			g := e.finds("b", verifiers.Write, verifiers.Written)
			la, _ := f.Effects(e.t.Context())
			lb, _ := g.Effects(e.t.Context())
			if !slices.Contains(la, verifiers.Label("a")) || slices.Contains(la, verifiers.Label("b")) || !slices.Contains(lb, verifiers.Label("b")) {
				e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
			}
			ok := says(func(context.Context, changes.Change) (verifiers.Finding, error) { return verifiers.Cleared, nil })
			for _, c := range []struct {
				name string
				q    verifiers.Question
				v    verifiers.Verifier
				want error
			}{{"", verifiers.Write, ok, tenants.ErrName}, {"a", verifiers.Write, ok, tenants.ErrName}, {"none", verifiers.Write, nil, verifiers.ErrVerifier}, {"what", "colour", ok, verifiers.ErrVerifier}} {
				f := e.root.Plugin(files(c.name, c.q, c.v), nil)
				if err := f.Await(e.t.Context()); !errors.Is(err, c.want) {
					e.fail("Register(%q, %q) = %v, want %v", c.name, c.q, err, c.want)
				}
			}
			if got := e.names(); !slices.Equal(got, []string{"a", "b"}) {
				e.fail("after refused registrations Inventory = %v, want a and b", got)
			}
		}},
		{"verifiers/guard-verdict", func(e *env) {
			var condition, write atomic.Value // what the two verifiers find; "" is an error
			read := func(v *atomic.Value) says {
				return func(context.Context, changes.Change) (verifiers.Finding, error) {
					if f := v.Load().(verifiers.Finding); f != "" {
						return f, nil
					}
					return "", deftest.ErrFar
				}
			}
			e.mount(files("condition", verifiers.Condition, read(&condition)))
			e.mount(files("write", verifiers.Write, read(&write)))
			for _, c := range []struct {
				condition, write verifiers.Finding
				last             bool
				want             changes.Verdict
				reason           string
			}{
				{verifiers.Cleared, "", false, changes.VerdictCleared, ""}, {verifiers.Cleared, verifiers.Written, true, changes.VerdictCleared, ""},
				{verifiers.NotYet, verifiers.NotWritten, false, "", ""}, // too early to say that the write did not take
				{verifiers.NotYet, verifiers.Written, true, changes.VerdictStillPresent, ""}, {verifiers.NotYet, verifiers.NotWritten, true, changes.VerdictFailed, ""},
				{verifiers.NotYet, verifiers.Unreadable, true, changes.VerdictUncertain, changes.Unreadable}, {verifiers.NotYet, "", true, changes.VerdictUncertain, changes.Unreadable},
				{verifiers.Unreadable, verifiers.Written, true, changes.VerdictUncertain, changes.NoData}, {verifiers.Written, verifiers.Written, true, changes.VerdictUncertain, changes.NoData},
				{verifiers.NotYet, verifiers.Cleared, true, changes.VerdictUncertain, changes.Unreadable},
			} {
				condition.Store(c.condition)
				write.Store(c.write)
				got := e.round("acme", c.last)
				if got.Verdict != c.want || c.reason != "" && got.Reason != c.reason || c.want != "" && got.State != c.want.State() || c.want == "" && got.State != changes.Verifying {
					e.fail("with the condition %q and the write %q, in the last round %v, the change is %s with the verdict %q and the reason %q; want %q and %q",
						c.condition, c.write, c.last, got.State, got.Verdict, got.Reason, c.want, c.reason)
				}
			}
		}},
		{"verifiers/guard-none", func(e *env) {
			// Nothing looked: nobody can tell.
			if got := e.round("acme", true); got.Verdict != changes.VerdictUncertain || got.Reason != changes.Unreadable {
				e.fail("with no verifier the verdict is %q for the reason %q; want uncertain, unreadable", got.Verdict, got.Reason)
			}
		}},
		{"verifiers/guard-asked", func(e *env) {
			var saw atomic.Value
			var writes atomic.Int32
			e.mount(files("condition", verifiers.Condition, says(func(ctx context.Context, c changes.Change) (verifiers.Finding, error) {
				h, _ := tenants.FromContext(ctx)
				saw.Store(h.Tenant() + " " + c.ID)
				if len(c.Plan.Params) > 0 {
					c.Plan.Params[0] = 'X'
				}
				return verifiers.NotYet, nil
			})))
			e.mount(files("write", verifiers.Write, says(func(_ context.Context, c changes.Change) (verifiers.Finding, error) {
				if writes.Add(1); len(c.Plan.Params) == 0 || c.Plan.Params[0] == 'X' {
					return verifiers.NotWritten, nil
				}
				return verifiers.Written, nil
			})))
			got := e.round("acme", false)
			if saw.Load() != "acme "+got.ID {
				e.fail("the verifier was asked about %v, want the change %s of acme", saw.Load(), got.ID)
			}
			if writes.Load() != 0 {
				e.fail("the read-back is asked before the window ends: a write that takes its time would count as failed")
			}
			if last := e.round("acme", true); writes.Load() != 1 || last.Verdict != changes.VerdictStillPresent {
				e.fail("the read-back is asked %d times in the last round, and the verdict is %q; want once, with a change that no other verifier wrote to", writes.Load(), last.Verdict)
			}
		}},
		{"verifiers/guard-disabled", func(e *env) {
			e.site.Tenants.Disable("", "globex")
			var asked atomic.Int32
			e.mount(files("a", verifiers.Write, says(func(context.Context, changes.Change) (verifiers.Finding, error) {
				asked.Add(1)
				return verifiers.Written, nil
			})))
			if got := e.round("globex", true); asked.Load() != 0 || got.Reason != changes.Unreadable {
				e.fail("a verifier that is disabled for globex was asked %d times for it, and the change is uncertain for %q", asked.Load(), got.Reason)
			}
			if e.round("acme", true); asked.Load() != 1 {
				e.fail("a verifier that is enabled for acme was asked %d times", asked.Load())
			}
		}},
		{"verifiers/guard-tree", func(e *env) {
			// A verifier in the tree of a tenant is asked about the changes of that tenant alone.
			_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
			for tenant, f := range map[string]verifiers.Finding{"acme": verifiers.Cleared, "globex": verifiers.NotYet} {
				h, _ := tenants.FromContext(tenantsfake.As(e.t.Context(), tenant))
				tree, err := roots.Tree(h)
				if err != nil {
					e.fail("Tree(%s): %v", tenant, err)
				}
				e.active(tree.Plugin(files("own", verifiers.Condition, says(func(context.Context, changes.Change) (verifiers.Finding, error) { return f, nil })), nil), "the verifier in the tree of "+tenant)
			}
			if a, g, d := e.round("acme", false), e.round("globex", false), e.round("default", false); a.Verdict != changes.VerdictCleared || g.Verdict != "" || d.Verdict != "" {
				e.fail("the verdicts are %q for acme, %q for globex and %q for a tenant with no verifier; want cleared for acme alone", a.Verdict, g.Verdict, d.Verdict)
			}
		}},
	}
	for _, c := range deftest.GuardCases {
		if c.Name != "cancelled" { // a round has no caller that could leave
			out = append(out, check{"verifiers/guard-" + c.Name, func(e *env) { c.Run(e.guarded(), e.t.Context()) }})
		}
	}
	return append(out, []check{
		{"verifiers/guard-dispose", func(e *env) {
			f := e.finds("a", verifiers.Condition, verifiers.Cleared)
			deftest.Dispose(e.t, e.root, f)
			if got := e.round("acme", false); len(e.names()) != 0 || got.Verdict != "" {
				e.fail("after the verifier's fiber was disposed Inventory = %v and the verdict is %q", e.names(), got.Verdict)
			}
			h, late, _ := deftest.Consume(e.t, e.root, verifiers.Key)
			deftest.Dispose(e.t, e.root, h)
			if err := e.reg.Register(late, "late", verifiers.Write, says(nil)); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
				e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
			}
		}},
		{"verifiers/guard-release", func(e *env) {
			e.finds("a", verifiers.Condition, verifiers.Cleared)
			old := e.reg
			var live *kernel.Context
			e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
			if err := e.fiber.Update(e.t.Context(), nil); err != nil {
				e.fail("restart: %v", err)
			}
			e.settle()
			e.active(e.fiber, "the restarted dispatcher")
			if err := old.Register(live, "x", verifiers.Write, says(nil)); !errors.Is(err, kernel.ErrInactive) || len(old.Inventory()) != 0 {
				e.fail("on the first activation, with the second one ACTIVE, Register = %v and Inventory = %v; want kernel.ErrInactive and nothing", err, old.Inventory())
			}
			_, _, e.reg = deftest.Consume(e.t, e.root, verifiers.Key)
			if got := e.round("acme", false); got.Verdict != changes.VerdictCleared || !slices.Equal(e.names(), []string{"a"}) { // the verifier registered again
				e.fail("after a restart of the dispatcher Inventory = %v and the verdict is %q", e.names(), got.Verdict)
			}
		}},
		{"verifiers/guard-side-door", func(e *env) {
			if doors := deftest.SideDoors[verifiers.Registry](e.reg); len(doors) > 0 {
				e.fail("the provided registry has methods outside verifiers.Registry: %v", doors)
			}
		}},
	}...)
}

// env is what one case runs on.
type env struct {
	Subject
	t    *testing.T
	id   string
	root *kernel.Root
	reg  verifiers.Registry // the guard half
	rec  *fake.Fake         // the obligations half: the dispatcher that the suite mounted
	v    verifiers.Verifier // the obligations half: the verifier, and the name it has
	name string
}

// says is a verifier that answers what it returns.
type says func(context.Context, changes.Change) (verifiers.Finding, error)

func (s says) Verify(ctx context.Context, c changes.Change) (verifiers.Finding, error) {
	return s(ctx, c)
}

func files(name string, q verifiers.Question, v verifiers.Verifier) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/verifier-" + name, Inject: []kernel.Dep{kernel.Need(verifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error { return verifiers.Key.Of(c).Register(c, name, q, v) }})
}

// guarded is the guard cases on the read-back: a round whose read-back fails is unreadable.
func (e *env) guarded() deftest.Guarded {
	var calls [2]atomic.Int32
	made := 0
	return deftest.Guarded{Fail: e.fail,
		Mount: func(do func(context.Context) error) *kernel.Fiber {
			n := made
			made++
			return e.mount(files([]string{"a", "b"}[n], verifiers.Write, says(func(ctx context.Context, _ changes.Change) (verifiers.Finding, error) {
				calls[n].Add(1)
				return verifiers.Written, do(ctx)
			})))
		},
		Call: func(ctx context.Context, tenant string, second bool) error {
			before := calls[1].Load()
			c, err := e.site.Round(ctx, tenant, true)
			switch {
			case err != nil:
				return err
			case second && calls[1].Load() > before, !second && c.Reason == changes.NoData:
				return nil
			}
			return deftest.ErrFar
		}}
}

func (e *env) as(tenant string) context.Context {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(tenantsfake.As(e.t.Context(), tenant), time.Minute)
	e.t.Cleanup(cancel)
	return ctx
}

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) round(tenant string, last bool) changes.Change {
	e.t.Helper()
	c, err := e.site.Round(e.t.Context(), tenant, last)
	if err != nil {
		e.fail("a round of checks for %s: %v", tenant, err)
	}
	return c
}

func (e *env) names() (out []string) {
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

func (e *env) finds(name string, q verifiers.Question, f verifiers.Finding) *kernel.Fiber {
	e.t.Helper()
	return e.mount(files(name, q, says(func(context.Context, changes.Change) (verifiers.Finding, error) { return f, nil })))
}

func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	e.active(f, p.ID)
	return f
}

func (e *env) active(f *kernel.Fiber, what string) {
	e.t.Helper()
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", what, st, err)
	}
}

func (e *env) settle() {
	e.t.Helper()
	if err := e.root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
	}
}

// guard waits for the dispatcher and reads the registry through a consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.fiber, "the dispatcher")
	_, _, e.reg = deftest.Consume(e.t, e.root, verifiers.Key)
	e.settle()
}

// obligation mounts the fake under the verifier and reads its one registration.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.fiber, "the verifier")
	names := rec.Inventory()
	if len(names) != 1 {
		e.fail("the verifier registered %v, want one name", names)
	}
	e.rec, e.name = rec, names[0]
	e.v, _ = rec.Contribution(e.name)
}
