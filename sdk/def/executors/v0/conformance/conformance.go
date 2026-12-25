// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the executors definition (07-c4-plugin-sdk.md section 8.2;
// 00-decisions.md section 2.2; ADR-066 decisions 1, 8 and 9). The obligations half is what an
// executor owes: a plan writes nothing, one token is one write, a write uses the lease and nothing
// else, and what was written can be read back and undone as the catalogue says. The guard half is
// what the dispatcher owes, the real one and the fake: nothing is applied but an approved change,
// on the plan that was approved, with a token that the ledger takes, and the ledger hears how it
// ended.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, sdk/entity and definitions with their fakes only.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	world *World
}

// Site is what stands around a dispatcher under test. The root holds the three fakes.
type Site struct {
	Tenants *tenantsfake.Fake
	Changes *changesfake.Fake
	Leases  *credentialsfake.Fake
	// Run has the dispatcher do its job for the change id of the tenant, as after the event that
	// the change is approved, and returns once it is done with it, whether it applied it or not.
	Run func(t *testing.T, tenant, id string)
}

// World is the far end of an executor, with a recording sandbox around it, as its test reaches it.
type World struct {
	// Requests holds one request or more for each action, each on a target of its own that is
	// there and has none of what the action writes. They are of acme.
	Requests []executors.PlanRequest
	// Unfit holds requests whose parameters are outside the schema of their action.
	Unfit []executors.PlanRequest
	// Traffic returns how many requests reached the far end until now, and how many of them write.
	Traffic func() (all, writes int)
	// Break has the next write do a part of its work and fail, and Blind, while on, has every read
	// of the far end fail.
	Break func()
	Blind func(on bool)
	// Stall has each request that the far end gets hang, until release is called.
	Stall func() (release func())
	// Lease returns a lease that the far end takes for the call.
	Lease func(c changes.Claims) credentials.Lease
}

// Dispatcher names the fiber of a dispatcher under test, which provides executors.Key: Run runs
// the guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of an executor under test, mounted on a root where nothing provides
// executors.Key: Run runs the obligations half on it and mounts the fake as its dispatcher. The
// test of an executor gives its world, of which there is one or none. plugin check has none, and
// then only the cases run that need no far end.
func Contribution(f *kernel.Fiber, world ...World) Subject {
	s := Subject{fiber: f}
	if len(world) > 0 {
		s.world = &world[0]
	}
	return s
}

// Mount mounts the implementation under test on a root of its own, with a world of its own, and
// returns it with the root (ADR-059 decision 32). Run calls it once per case.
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
	rec := deftest.Ran(t, "executors", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "executors/"), func(t *testing.T) {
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
	{"executors/register", func(e *env) {
		if labels, _ := e.fiber.Effects(e.t.Context()); !slices.Contains(labels, executors.Label(e.name)) {
			e.fail("the executor's fiber does not hold the registration %q in its ledger: %v", executors.Label(e.name), labels)
		}
	}},
	{"executors/describe", func(e *env) {
		again, err := e.x.Describe(e.as("acme"))
		if err != nil || !reflect.DeepEqual(again, e.spec) {
			e.fail("Describe = %+v and then %+v, %v", e.spec, again, err)
		}
		if e.world == nil {
			return
		}
		for _, a := range e.spec.Actions {
			if !slices.ContainsFunc(e.world.Requests, func(r executors.PlanRequest) bool { return r.Action == a.Name }) {
				e.fail("the world has no request for the action %q", a.Name)
			}
		}
	}},
	{"executors/plan", func(e *env) {
		e.each(func(a executors.ActionSpec, req executors.PlanRequest) {
			p := e.plans(a, req)
			if again := e.plans(a, req); again.Digest() != p.Digest() {
				e.fail("two plans of %q on one target differ: %+v and %+v", a.Name, p, again)
			}
			e.writes(0, "Plan")
		})
	}},
	{"executors/plan-refuses", func(e *env) {
		refuses := func(what string, req executors.PlanRequest, want error) {
			if p, err := e.x.Plan(e.as("acme"), &req); p != nil || !errors.Is(err, want) {
				e.fail("Plan of %s = %+v, %v; want %v", what, p, err, want)
			}
		}
		storm, _ := entity.Parse("control:c-1")
		for _, a := range e.spec.Actions {
			refuses("a key-only target", executors.PlanRequest{Executor: e.name, Action: a.Name, Target: storm}, executors.ErrTarget)
			for _, k := range changes.TargetKinds() {
				if !slices.Contains(a.Targets, k) {
					refuses(fmt.Sprintf("%q on a %s, which it does not declare", a.Name, k), executors.PlanRequest{Executor: e.name, Action: a.Name, Target: credentialsfake.Target(k)}, executors.ErrTarget)
				}
			}
		}
		refuses("an action outside the catalogue", executors.PlanRequest{Executor: e.name, Action: "conformance-none", Target: credentialsfake.Target(e.spec.Actions[0].Targets[0])}, executors.ErrAction)
		if e.world != nil {
			for _, req := range e.world.Unfit {
				refuses(fmt.Sprintf("%q with the parameters %s", req.Action, req.Params), req, executors.ErrParams)
			}
			e.writes(0, "a refused Plan")
		}
	}},
	{"executors/apply", func(e *env) {
		e.each(func(a executors.ActionSpec, req executors.PlanRequest) {
			p := e.plans(a, req)
			e.reads(p, executors.NotApplied, "before the write")
			before := e.wrote()
			call := e.call(p)
			e.applies(call)
			after := e.wrote()
			if after == before {
				e.fail("Apply of %q writes nothing that the sandbox sees", a.Name)
			}
			if e.leased == 0 {
				e.fail("Apply of %q writes without its lease", a.Name)
			}
			e.reads(p, executors.Applied, "after the write")
			e.applies(call) // the same token
			if n := e.wrote(); n != after {
				e.fail("a second Apply of %q with one token, or a read-back, writes: %d writes, then %d", a.Name, after-before, n-before)
			}
		})
	}},
	{"executors/no-lease", func(e *env) {
		e.each(func(a executors.ActionSpec, req executors.PlanRequest) {
			p := e.plans(a, req)
			call := e.call(p)
			call.Lease = func(context.Context) (credentials.Lease, error) {
				return credentials.Lease{}, credentials.ErrNoMechanism
			}
			if r, err := e.x.Apply(e.as("acme"), call); r != nil || !errors.Is(err, executors.ErrRefused) {
				e.fail("Apply of %q that gets no lease = %+v, %v; want executors.ErrRefused", a.Name, r, err)
			}
			if a.Rollback != changes.Noop {
				if r, err := e.x.Rollback(e.as("acme"), undo(call)); r != nil || !errors.Is(err, executors.ErrRefused) {
					e.fail("Rollback of %q that gets no lease = %+v, %v; want executors.ErrRefused", a.Name, r, err)
				}
			}
			e.writes(0, "a call with no lease")
		})
	}},
	{"executors/rollback", func(e *env) { e.undoes(false) }},
	{"executors/rollback-partial", func(e *env) { e.undoes(true) }},
	{"executors/unreadable", func(e *env) {
		e.each(func(a executors.ActionSpec, req executors.PlanRequest) {
			p := e.plans(a, req)
			e.world.Blind(true)
			e.reads(p, executors.Unreadable, "where the target cannot be read")
			e.world.Blind(false)
		})
	}},
	{"executors/cancelled", func(e *env) {
		e.each(func(a executors.ActionSpec, req executors.PlanRequest) {
			p := e.plans(a, req)
			release := e.world.Stall()
			defer release()
			for what, do := range map[string]func(context.Context) error{
				"Plan":  func(ctx context.Context) error { _, err := e.x.Plan(ctx, &req); return err },
				"Apply": func(ctx context.Context) error { _, err := e.x.Apply(ctx, e.call(p)); return err },
				"Verify": func(ctx context.Context) error {
					_, err := e.x.Verify(ctx, &executors.ReadbackRequest{Plan: p})
					return err
				},
			} {
				ctx, cancel := context.WithTimeout(e.as("acme"), short)
				done := make(chan error, 1)
				go func() { done <- do(ctx) }()
				select {
				case err := <-done:
					if !errors.Is(err, context.DeadlineExceeded) {
						e.fail("%s of %q whose far end hangs = %v, want the error of its context", what, a.Name, err)
					}
				case <-time.After(lostBound):
					e.fail("%s of %q goes on %s after its context ended", what, a.Name, lostBound)
				}
				cancel()
			}
		})
	}},
	{"executors/disabled", func(e *env) {
		_, _, reg := deftest.Consume(e.t, e.root, executors.Key)
		e.rec.Disable("", "globex")
		for tenant, want := range map[string]int{"globex": 0, "acme": len(e.spec.Actions)} {
			if all, err := reg.Catalogue(e.as(tenant)); err != nil || len(all) != want {
				e.fail("with the row disabled for globex the catalogue of %s has %d actions, %v; want %d", tenant, len(all), err, want)
			}
		}
	}},
	{"executors/ended", func(e *env) {
		ctx, cancel := context.WithCancel(e.as("acme"))
		cancel()
		for what, err := range e.all(ctx) {
			if !errors.Is(err, context.Canceled) {
				e.fail("%s under an ended context = %v, want context.Canceled", what, err)
			}
		}
		if e.world != nil {
			e.writes(0, "a call under an ended context")
		}
	}},
	{"executors/release", func(e *env) {
		deftest.Dispose(e.t, e.root, e.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the executor's fiber", got)
		}
		for what, err := range e.all(e.as("acme")) {
			if !errors.Is(err, kernel.ErrInactive) {
				e.fail("%s after the executor's fiber was disposed = %v, want kernel.ErrInactive", what, err)
			}
		}
		if e.world != nil {
			e.writes(0, "a call after the executor's fiber was disposed")
		}
	}},
}

// env is what one case runs on.
type env struct {
	Subject
	t    *testing.T
	id   string
	root *kernel.Root

	// The guard half: the registry and the ledger as consumers have them, and the credentials that
	// the mechanism of the suite made.
	reg    executors.Registry
	ledger changes.Changes
	keys   *credentialsfake.Keys

	// The obligations half: the dispatcher that the suite mounted, the executor with its name and
	// its catalogue, and how often its calls took a lease.
	rec    *fake.Fake
	x      executors.Executor
	name   string
	spec   *executors.Spec
	calls  int
	leased int
}

// each runs do for each request of the world, and nothing where there is none.
func (e *env) each(do func(executors.ActionSpec, executors.PlanRequest)) {
	e.t.Helper()
	if e.world == nil {
		return
	}
	for _, req := range e.world.Requests {
		a, err := e.spec.Action(req.Action)
		if err != nil {
			e.fail("the world has a request for %q: %v", req.Action, err)
		}
		req.Executor = e.name
		do(a, req)
	}
}

func (e *env) plans(a executors.ActionSpec, req executors.PlanRequest) changes.Plan {
	e.t.Helper()
	p, err := e.x.Plan(e.as("acme"), &req)
	if err != nil {
		e.fail("Plan of %q on %s = %v", a.Name, req.Target, err)
	}
	out, err := a.Plan(&req, p)
	if err != nil {
		e.fail("Plan of %q on %s gives no valid plan: %v", a.Name, req.Target, err)
	}
	return out
}

// call is a call for p with a token of its own.
func (e *env) call(p changes.Plan) *executors.ApplyRequest {
	e.calls++
	e.leased = 0
	c := changes.Claims{ChangeID: fmt.Sprint("change-", e.calls), Digest: p.Digest(), Action: p.Action, Target: p.Target, Rollback: p.RollbackOf != "", Expires: time.Now().Add(time.Minute)}
	return &executors.ApplyRequest{Token: changes.ChangeToken(fmt.Sprint("token-", e.calls)), ChangeID: c.ChangeID, Plan: p, Lease: func(context.Context) (credentials.Lease, error) {
		e.leased++
		if e.world == nil {
			return credentials.Bare([]byte("lease"), c.Expires), nil
		}
		return e.world.Lease(c), nil
	}}
}

// undo turns a call into the one of its rollback.
func undo(call *executors.ApplyRequest) *executors.RollbackRequest {
	back := executors.RollbackRequest(*call)
	back.Token += "-back"
	back.ChangeID += "-back"
	back.Plan.RollbackOf = call.ChangeID
	return &back
}

func (e *env) applies(call *executors.ApplyRequest) {
	e.t.Helper()
	if r, err := e.x.Apply(e.as("acme"), call); r == nil || err != nil {
		e.fail("Apply of %q = %+v, %v; want a receipt", call.Plan.Action, r, err)
	}
}

func (e *env) wrote() int { _, writes := e.world.Traffic(); return writes }

func (e *env) writes(want int, what string) {
	e.t.Helper()
	if n := e.wrote(); n != want {
		e.fail("%s writes: the sandbox saw %d writes", what, n)
	}
}

func (e *env) reads(p changes.Plan, want executors.ReadState, when string) {
	e.t.Helper()
	if r, err := e.x.Verify(e.as("acme"), &executors.ReadbackRequest{Plan: p}); err != nil || r == nil || r.State != want {
		e.fail("Verify of %q %s = %+v, %v; want %s", p.Action, when, r, err, want)
	}
}

// undoes applies each request, or a part of it, and rolls it back.
func (e *env) undoes(partial bool) {
	e.t.Helper()
	e.each(func(a executors.ActionSpec, req executors.PlanRequest) {
		p := e.plans(a, req)
		call := e.call(p)
		if partial {
			e.world.Break()
			if r, err := e.x.Apply(e.as("acme"), call); r != nil || err == nil || errors.Is(err, executors.ErrRefused) {
				e.fail("Apply of %q that did a part of its work = %+v, %v; want an error that does not say that nothing was written", a.Name, r, err)
			}
		} else {
			e.applies(call)
		}
		back := undo(call)
		all, _ := e.world.Traffic()
		undoes := func() {
			e.t.Helper()
			if r, err := e.x.Rollback(e.as("acme"), back); r == nil || err != nil {
				e.fail("Rollback of %q = %+v, %v; want a receipt", a.Name, r, err)
			}
		}
		undoes()
		if a.Rollback == changes.Noop {
			if n, _ := e.world.Traffic(); n != all {
				e.fail("Rollback of %q, which is a noop, sends %d requests", a.Name, n-all)
			}
			return
		}
		e.reads(back.Plan, executors.Applied, "of its rollback")
		e.reads(p, executors.NotApplied, "after its rollback")
		after := e.wrote()
		undoes() // the same token
		if n := e.wrote(); n != after {
			e.fail("a second Rollback of %q with one token writes", a.Name)
		}
	})
}

// all calls each method once under ctx and returns its error by its name.
func (e *env) all(ctx context.Context) map[string]error {
	req := executors.PlanRequest{Executor: e.name, Action: e.spec.Actions[0].Name, Target: credentialsfake.Target(e.spec.Actions[0].Targets[0])}
	if e.world != nil && len(e.world.Requests) > 0 {
		req = e.world.Requests[0]
		req.Executor = e.name
	}
	p := changes.Plan{Executor: e.name, Action: req.Action, Target: req.Target, Params: req.Params, Rollback: "x"}
	call := e.call(p)
	_, describe := e.x.Describe(ctx)
	_, plan := e.x.Plan(ctx, &req)
	_, apply := e.x.Apply(ctx, call)
	_, rollback := e.x.Rollback(ctx, undo(call))
	_, verify := e.x.Verify(ctx, &executors.ReadbackRequest{Plan: p})
	return map[string]error{"Describe": describe, "Plan": plan, "Apply": apply, "Rollback": rollback, "Verify": verify}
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

// guard waits for the dispatcher, reads the registry and the ledger through consumers, and mounts a
// mechanism for every kind of target.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.fiber, "the dispatcher")
	_, _, e.reg = deftest.Consume(e.t, e.root, executors.Key)
	_, _, e.ledger = deftest.Consume(e.t, e.root, changes.Key)
	keys, p := credentialsfake.NewMechanism()
	e.keys = keys
	e.mount(p)
	e.settle()
}

// obligation mounts the fake under the executor and reads its one registration.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.fiber, "the executor")
	names := rec.Inventory()
	if len(names) != 1 {
		e.fail("the executor registered %v, want one name", names)
	}
	e.rec, e.name = rec, names[0]
	e.x, _ = rec.Contribution(e.name)
	var err error
	if e.spec, err = e.x.Describe(e.as("acme")); err == nil {
		err = e.spec.Check()
	}
	if err != nil {
		e.fail("Describe: %v", err)
	}
}

// schema is one of an object that takes everything.
var schema = json.RawMessage(`{"type":"object"}`)
