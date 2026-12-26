// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the tools definition (07-c4-plugin-sdk.md section 8.2). The
// obligations half is what a tool owes: it says what it takes and serves that, it writes nothing
// that it does not declare, it tells a call that it refuses from one that it could not serve, and it
// is offered where its prerequisites hold. The guard half is what the dispatcher owes, the real one
// and the fake: a run gets the read tools of its pillar that its actor may use and no other, no
// listener lets more through, and every answer is scrubbed, cut and on record.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, definitions and the fakes of tools, pii and tenants only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	world *World
}

// Site is what stands around a dispatcher under test. The composition of the root has a committed
// generation with no row, and its pii knows the identifiers of the fake of pii.
type Site struct {
	// Tenants is the fake of tenants and authz that the root holds, which the dispatcher asks.
	Tenants *tenantsfake.Fake
	// ScrubFails has every scrub fail with err from now on, and none after nil. A test over a real
	// provider of pii, which it cannot break, gives none, and leaves out the case that needs it.
	ScrubFails func(err error)
	// Records returns the audit records of the tenant that the dispatcher wrote, in order.
	Records func(t *testing.T, tenant string) []audit.Record
}

// World is the far end of a plugin that registers tools, with a recording sandbox around it, as its
// test reaches it. A field that is nil leaves out the cases that need it.
type World struct {
	// Calls holds one call or more for each operation of each tool, which the tool serves.
	Calls []tools.InvokeRequest
	// Refused holds calls whose arguments fit the spec and that the tool refuses, as one past a
	// bound that a schema cannot say.
	Refused []tools.InvokeRequest
	// Traffic returns how many requests reached the far end until now, and how many of them write.
	Traffic func() (all, writes int)
	// Break has every request of the far end fail from now on, and Stall has each hang until release
	// is called.
	Break func()
	Stall func() (release func())
	// Lack takes the prerequisites of every tool that has some from the tenant.
	Lack func(tenant string)
}

// Dispatcher names the fiber of a dispatcher under test, which provides tools.Key: Run runs the
// guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of a plugin under test that registers tools, mounted on a root where
// nothing provides tools.Key: Run runs the obligations half on it and mounts the fake as its
// dispatcher. The test of a tool gives its world, of which there is one or none. plugin check has
// none, and then only the cases run that need no far end.
func Contribution(f *kernel.Fiber, world ...World) Subject {
	s := Subject{fiber: f, world: &World{}}
	if len(world) > 0 {
		s.world = &world[0]
	}
	return s
}

// Mount mounts the implementation under test on a root of its own, with a world of its own, and
// returns it with the root (ADR-059 decision 32). Run calls it once per case.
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
	rec := deftest.Ran(t, "tools", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "tools/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, Subject: s}
			setup(e)
			c.run(e)
		})
	}
}

// longest is far above the deadline that a dispatcher sets for a call.
const longest = time.Minute

var obligations = []check{
	{"tools/register", func(e *env) {
		labels, _ := e.fiber.Effects(e.t.Context())
		for name := range e.specs {
			if !slices.Contains(labels, tools.Label(name)) {
				e.fail("the fiber of the tool does not hold the registration %q in its ledger: %v", tools.Label(name), labels)
			}
		}
	}},
	{"tools/describe", func(e *env) {
		for name, s := range e.specs {
			// With no tenant, and for one that has the prerequisites.
			for _, ctx := range []context.Context{e.t.Context(), as(e.t, "acme")} {
				if again, err := e.tool(name).Describe(e.within(ctx)); err != nil && !(errors.Is(err, tools.ErrPrerequisite) && len(s.Prerequisites) > 0 && e.world.Lack == nil) || err == nil && !reflect.DeepEqual(again, s) {
					e.fail("Describe of %s = %+v and then %+v, %v", name, s, again, err)
				}
			}
			for _, o := range operations(s) {
				if e.world.Calls != nil && !slices.ContainsFunc(e.world.Calls, func(r tools.InvokeRequest) bool { return r.Name == name && s.Operation(r.Args) == o }) {
					e.fail("the world has no call for the operation %q of %s", o, name)
				}
			}
		}
	}},
	{"tools/prerequisites", func(e *env) {
		// Prerequisites decide whether a tenant is offered the tool, and nothing else does.
		if e.world.Lack == nil {
			return
		}
		e.world.Lack("globex")
		for name, s := range e.specs {
			_, err := e.tool(name).Describe(e.within(as(e.t, "globex")))
			if len(s.Prerequisites) > 0 != errors.Is(err, tools.ErrPrerequisite) {
				e.fail("%s has the prerequisites %q, and Describe for a tenant that lacks each = %v", name, s.Prerequisites, err)
			}
			for tenant, want := range map[string]bool{"acme": s.Effects == tools.Read, "globex": s.Effects == tools.Read && len(s.Prerequisites) == 0} {
				specs, err := e.rec.Specs(as(e.t, tenant), e.run())
				if got := slices.ContainsFunc(specs, func(o tools.ToolSpec) bool { return o.Name == name }); err != nil || got != want {
					e.fail("%s is offered to %s: %v, %v; want %v", name, tenant, got, err, want)
				}
			}
		}
	}},
	{"tools/invoke", func(e *env) {
		e.each(e.world.Calls, func(req tools.InvokeRequest) {
			r := e.answers(req, tools.OK)
			if r.Body == "" {
				e.fail("the answer to %s is empty; one that found nothing says so", show(req))
			}
			if s := e.specs[req.Name]; s.Signal == tools.Metrics || s.Signal == tools.Logs || s.Signal == tools.Traces || s.Signal == tools.Profiles {
				if r.Reference == nil {
					e.fail("the answer to %s has no reference, which an RCA cites", show(req))
				}
			}
		})
	}},
	{"tools/effects", func(e *env) {
		// What the sandbox saw is never more than what the tool declares.
		if e.world.Traffic == nil {
			return
		}
		for _, reqs := range [][]tools.InvokeRequest{e.world.Calls, e.world.Refused} {
			e.each(reqs, func(req tools.InvokeRequest) {
				_, before := e.world.Traffic()
				if _, err := e.tool(req.Name).Invoke(e.within(as(e.t, "acme")), &req); err != nil {
					e.fail("Invoke of %s = %v", show(req), err)
				}
				if _, after := e.world.Traffic(); after != before && e.specs[req.Name].Effects != tools.Write {
					e.fail("%s declares that it reads, and %s makes %d writes", req.Name, show(req), after-before)
				}
			})
		}
	}},
	{"tools/refuses", func(e *env) {
		// A call past a bound is a fault of the call and not of the tool.
		e.each(e.world.Refused, func(req tools.InvokeRequest) {
			if r := e.answers(req, tools.Refused); r.Body == "" {
				e.fail("the tool refuses %s and does not say why", show(req))
			}
		})
	}},
	{"tools/fails", func(e *env) {
		if e.world.Break == nil {
			return
		}
		e.world.Break()
		e.each(e.world.Calls, func(req tools.InvokeRequest) {
			r, err := e.tool(req.Name).Invoke(e.within(as(e.t, "acme")), &req)
			if got := tools.Answer(r, err); !got.Status.Failure() {
				e.fail("with a far end that fails the answer to %s is %s: %q; want a failure of the tool", show(req), got.Status, got.Body)
			}
		})
	}},
	{"tools/cancelled", func(e *env) {
		if e.world.Stall == nil {
			return
		}
		release := e.world.Stall()
		defer release()
		e.each(e.world.Calls, func(req tools.InvokeRequest) {
			ctx, cancel := context.WithTimeout(as(e.t, "acme"), 50*time.Millisecond)
			defer cancel()
			ended := make(chan error, 1)
			go func() { _, err := e.tool(req.Name).Invoke(ctx, &req); ended <- err }()
			select {
			case err := <-ended:
				if ctx.Err() == nil || !errors.Is(err, context.DeadlineExceeded) {
					e.fail("Invoke of %s with a far end that hangs = %v, want the error of its context", show(req), err)
				}
			case <-time.After(10 * time.Second):
				e.fail("Invoke of %s goes on after its context ended", show(req))
			}
		})
	}},
	{"tools/disabled", func(e *env) {
		e.rec.Disable("", "globex")
		if specs, err := e.rec.Specs(as(e.t, "globex"), e.run()); err != nil || len(specs) != 0 {
			e.fail("globex, for which the row is disabled, is offered %v, %v", specs, err)
		}
	}},
	{"tools/release", func(e *env) {
		e.dispose(e.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the fiber of the tool", got)
		}
		e.each(e.world.Calls, func(req tools.InvokeRequest) {
			if r, err := e.tool(req.Name).Invoke(e.within(as(e.t, "acme")), &req); !errors.Is(err, kernel.ErrInactive) {
				e.fail("Invoke after the fiber of the tool was disposed = %+v, %v; want kernel.ErrInactive", r, err)
			}
		})
	}},
}

// env is what one case runs on.
type env struct {
	Subject
	t    *testing.T
	id   string
	root *kernel.Root
	reg  tools.Registry // the guard half
	rec  *fake.Fake     // the obligations half: the dispatcher that the suite mounted
	// specs are, in the obligations half, those of the tools that the subject registered, by name.
	specs map[string]*tools.ToolSpec
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func show(req tools.InvokeRequest) string { return fmt.Sprintf("%s %s", req.Name, req.Args) }

// operations are the names of the operations of s, "" alone for a tool that has none.
func operations(s *tools.ToolSpec) (out []string) {
	for _, o := range s.Operations {
		out = append(out, o.Name)
	}
	if out == nil {
		out = []string{""}
	}
	return out
}

func (e *env) within(ctx context.Context) context.Context {
	ctx, cancel := context.WithTimeout(ctx, longest)
	e.t.Cleanup(cancel)
	return ctx
}

// tool is the contribution name of the obligations half.
func (e *env) tool(name string) tools.Tool {
	e.t.Helper()
	t, ok := e.rec.Contribution(name)
	if !ok {
		e.fail("the plugin registers no tool %q", name)
	}
	return t
}

// run is one that names every tool of the subject, so that the pillars of its rows do not matter.
func (e *env) run() tools.Run {
	r := tools.Run{ID: "r-1", Pillar: "conformance", Kind: "investigate", Actor: "conformance#alice"}
	for name := range e.specs {
		r.Tools = append(r.Tools, name)
	}
	return r
}

// each runs do for each request, whose arguments fit the spec of its tool.
func (e *env) each(reqs []tools.InvokeRequest, do func(tools.InvokeRequest)) {
	e.t.Helper()
	for _, req := range reqs {
		s := e.specs[req.Name]
		if s == nil {
			e.fail("the plugin registers no tool %q", req.Name)
		}
		if err := s.CheckArgs(req.Args); err != nil {
			e.fail("the arguments of the call %s of the world do not fit the spec: %v", show(req), err)
		}
		do(req)
	}
}

// answers fails the case unless the tool answers req with the status want, within the bounds.
func (e *env) answers(req tools.InvokeRequest, want tools.Status) *tools.InvokeResult {
	e.t.Helper()
	r, err := e.tool(req.Name).Invoke(e.within(as(e.t, "acme")), &req)
	if got := tools.Answer(r, err); got.Status != want {
		e.fail("the answer to %s is %s: %q; want %s", show(req), got.Status, got.Body, want)
	}
	return r
}

// obligation mounts the fake under the plugin and reads what it registered.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.fiber, "the plugin")
	e.rec, e.specs = rec, map[string]*tools.ToolSpec{}
	for _, name := range rec.Inventory() {
		s, err := e.tool(name).Describe(e.t.Context())
		if err != nil || s.Check() != nil || s.Name != name {
			e.fail("Describe of the tool %q with no tenant = %+v, %v", name, s, errors.Join(err, s.Check()))
		}
		e.specs[name] = s
	}
	if len(e.specs) == 0 {
		e.fail("the plugin registers no tool")
	}
}

// guard waits for the dispatcher and reads the registry through a consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.fiber, "the dispatcher")
	for _, tenant := range []string{"acme", "globex"} {
		e.site.Tenants.Bind(tenant, alice, tenants.Viewer)
	}
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/probe", Inject: []kernel.Dep{kernel.Need(tools.Key)},
		Apply: func(c *kernel.Context, _ any) error { e.reg = tools.Key.Of(c); return nil }}))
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

// mount mounts p and fails the case unless it is ACTIVE.
func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	e.active(f, p.ID)
	return f
}

// dispose disposes f and waits until it is.
func (e *env) dispose(f *kernel.Fiber) {
	e.t.Helper()
	deftest.Dispose(e.t, e.root, f)
}
