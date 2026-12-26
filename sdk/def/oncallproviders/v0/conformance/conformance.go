// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the oncallProviders definition (07-c4-plugin-sdk.md section 8.2;
// ADR-055 part 2, decision 4). The obligations half is what a provider owes: one page for an incident,
// an acknowledgement and an end that hold, a status that tells what happened outside the platform, and
// an escalation to the next person. The guard half, in guard.go, is what the dispatcher owes, paging and
// the fake.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports the
// standard library, sdk/kernel and definitions with their fakes only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Known is what the suite knows of a provider under test. Without a Policy the cases that page are left
// out, and without Lapse or Answer the ones that need them.
type Known struct {
	// Policy is one that acme and globex have, and that asks the people of Steps one after the other.
	Policy string
	Steps  []string
	// Lapse has the time of the step pass with nobody answering, Answer acknowledges the page with the
	// system of the provider itself, and Rang returns whom it asked so far, in order.
	Lapse  func(tenant, incident string)
	Answer func(tenant, incident, by string)
	Rang   func(tenant, incident string) []string
}

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	known Known
}

// Contribution names the fiber of a provider under test, mounted on a root where nothing provides
// oncallproviders.Key: Run runs the obligations half on it and mounts the fake as its dispatcher.
func Contribution(f *kernel.Fiber, known ...Known) Subject {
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

// Run runs the half that the subject of the first mount asks for, each case on a mount of its own; the
// first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards(), (*env).guard
	if s.site == nil {
		cases, setup = obligations(s.known), (*env).obligation
	}
	rec := deftest.Ran(t, "oncallproviders", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "oncallproviders/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, Subject: s}
			setup(e)
			c.run(e)
		})
	}
}

func obligations(k Known) []check {
	out := []check{
		{"oncallproviders/register", func(e *env) {
			if labels, _ := e.fiber.Effects(e.t.Context()); !slices.Contains(labels, oncallproviders.Label(e.name)) {
				e.fail("the provider's fiber does not hold the registration %q in its ledger: %v", oncallproviders.Label(e.name), labels)
			}
		}},
		{"oncallproviders/ended", func(e *env) {
			ctx, cancel := context.WithCancel(e.as("acme"))
			cancel()
			e.refuses(ctx, context.Canceled, "under an ended context")
		}},
		{"oncallproviders/release", func(e *env) {
			deftest.Dispose(e.t, e.root, e.fiber)
			if got := e.rec.Inventory(); len(got) != 0 {
				e.fail("the registrations %v outlived the provider's fiber", got)
			}
			e.refuses(e.as("acme"), kernel.ErrInactive, "after its fiber was disposed")
		}},
		{"oncallproviders/heartbeat", func(e *env) {
			hb, ok := e.p.(oncallproviders.Heartbeater)
			if !ok {
				return // it has no monitor of its own
			}
			for range 2 {
				if target, err := hb.Heartbeat(e.as("acme")); err != nil || target.Check() != nil {
					e.fail("Heartbeat = %+v, %v", target, err)
				}
			}
		}},
	}
	if k.Policy == "" {
		return out
	}
	out = append(out,
		check{"oncallproviders/who", func(e *env) {
			got, err := e.p.WhoIsOnCall(e.as("acme"), &oncallproviders.WhoRequest{Policy: e.known.Policy})
			if err != nil || got.Check() != nil || len(e.known.Steps) > 0 && (len(got.Responders) == 0 || got.Responders[0].Subject != e.known.Steps[0]) {
				e.fail("WhoIsOnCall = %+v, %v; want %v at the front", got, err, e.known.Steps)
			}
			if got, err := e.p.WhoIsOnCall(e.as("acme"), &oncallproviders.WhoRequest{Policy: e.known.Policy + "-none"}); !errors.Is(err, oncallproviders.ErrUnknownPolicy) {
				e.fail("WhoIsOnCall of a policy that is not there = %+v, %v; want ErrUnknownPolicy", got, err)
			}
		}},
		check{"oncallproviders/page-once", func(e *env) {
			first := e.pages("acme", "i-1")
			if again := e.pages("acme", "i-1"); again != first {
				e.fail("Page asked again for one incident = %+v, want the same page %+v", again, first)
			}
			if other := e.pages("acme", "i-2"); other.Ref == first.Ref {
				e.fail("two incidents have the one page %q", first.Ref)
			}
			e.is("acme", first, oncallproviders.PageOpen, "")
			if e.known.Rang != nil {
				if got := e.known.Rang("acme", "i-1"); len(got) != 1 || got[0] != e.known.Steps[0] {
					e.fail("asked twice for one page the provider asked %v, want %s once", got, e.known.Steps[0])
				}
			}
		}},
		check{"oncallproviders/no-policy", func(e *env) {
			if ref, err := e.p.Page(e.as("acme"), request("i-1", e.known.Policy+"-none")); !errors.Is(err, oncallproviders.ErrUnknownPolicy) {
				e.fail("Page by a policy that is not there = %+v, %v; want ErrUnknownPolicy", ref, err)
			}
			// So the incident has no page, and there is nothing to end, now or at the next time that it is asked.
			none := &oncallproviders.PageAction{Page: oncallproviders.PageRef{IncidentID: "i-1"}, Policy: e.known.Policy + "-none"}
			e.must("Ack with no reference by a policy that is not there", e.p.Ack(e.as("acme"), none))
			e.must("Resolve with no reference by a policy that is not there", e.p.Resolve(e.as("acme"), none))
		}},
		check{"oncallproviders/ack-resolve", func(e *env) {
			ref := e.pages("acme", "i-1")
			for range 2 {
				e.must("Ack", e.p.Ack(e.as("acme"), &oncallproviders.PageAction{Page: ref, By: "amy", Via: string(oncallproviders.ViaAPI)}))
				e.is("acme", ref, oncallproviders.PageAcked, "")
			}
			if again := e.pages("acme", "i-1"); again != ref {
				e.fail("Page asked again after the acknowledgement = %+v, want %+v", again, ref)
			}
			e.is("acme", ref, oncallproviders.PageAcked, "")
			for range 2 {
				e.must("Resolve", e.p.Resolve(e.as("acme"), &oncallproviders.PageAction{Page: ref}))
				e.is("acme", ref, oncallproviders.PageResolved, "")
			}
			e.must("Ack", e.p.Ack(e.as("acme"), &oncallproviders.PageAction{Page: ref, By: "amy", Via: string(oncallproviders.ViaAPI)}))
			e.is("acme", ref, oncallproviders.PageResolved, "")
			open := e.pages("acme", "i-2")
			e.must("Resolve", e.p.Resolve(e.as("acme"), &oncallproviders.PageAction{Page: open}))
			e.is("acme", open, oncallproviders.PageResolved, "")
		}},
		check{"oncallproviders/no-answer", func(e *env) {
			// The caller never had the answer of Page: it ends what may be there by the incident alone.
			ref := e.pages("acme", "i-1")
			lost := &oncallproviders.PageAction{Page: oncallproviders.PageRef{IncidentID: "i-1"}, Policy: e.known.Policy}
			e.must("Ack with no reference", e.p.Ack(e.as("acme"), lost))
			e.is("acme", ref, oncallproviders.PageAcked, "")
			for range 2 {
				e.must("Resolve with no reference", e.p.Resolve(e.as("acme"), lost))
				e.is("acme", ref, oncallproviders.PageResolved, "")
			}
			none := &oncallproviders.PageAction{Page: oncallproviders.PageRef{IncidentID: "i-2"}, Policy: e.known.Policy}
			e.must("Resolve for an incident with no page", e.p.Resolve(e.as("acme"), none))
			e.is("acme", e.pages("acme", "i-2"), oncallproviders.PageOpen, "") // it made none, and the first one is open
		}},
		check{"oncallproviders/two-tenants", func(e *env) {
			a, g := e.pages("acme", "i-1"), e.pages("globex", "i-1")
			e.must("Resolve", e.p.Resolve(e.as("acme"), &oncallproviders.PageAction{Page: a}))
			e.is("globex", g, oncallproviders.PageOpen, "")
			b := e.pages("acme", "i-2")
			_ = e.p.Ack(e.as("globex"), &oncallproviders.PageAction{Page: b, By: "eve"})
			e.is("acme", b, oncallproviders.PageOpen, "")
			if st, err := e.p.Status(e.as("globex"), &b); err == nil {
				e.fail("another tenant reads the page as %+v", st)
			}
		}})
	if k.Answer != nil {
		out = append(out, check{"oncallproviders/outside", func(e *env) {
			ref := e.pages("acme", "i-1")
			e.known.Answer("acme", "i-1", "bob")
			e.is("acme", ref, oncallproviders.PageAcked, "bob")
		}})
	}
	if k.Lapse != nil && k.Rang != nil {
		out = append(out, check{"oncallproviders/escalate", func(e *env) {
			ref := e.pages("acme", "i-1")
			acked := e.pages("acme", "i-2")
			e.must("Ack", e.p.Ack(e.as("acme"), &oncallproviders.PageAction{Page: acked, By: "amy"}))
			for i := range e.known.Steps {
				if got := e.known.Rang("acme", "i-1"); !slices.Equal(got, e.known.Steps[:i+1]) {
					e.fail("at the step %d the provider asked %v, want %v", i+1, got, e.known.Steps[:i+1])
				}
				if st := e.is("acme", ref, oncallproviders.PageOpen, ""); st.Unanswered {
					e.fail("at the step %d of %d the page counts as unanswered", i+1, len(e.known.Steps))
				}
				e.known.Lapse("acme", "i-1")
				e.known.Lapse("acme", "i-2")
			}
			if st := e.is("acme", ref, oncallproviders.PageOpen, ""); !st.Unanswered {
				e.fail("after the last step the page does not say that nobody is asked any more")
			}
			if got := e.known.Rang("acme", "i-2"); !slices.Equal(got, e.known.Steps[:1]) {
				e.fail("an acknowledged page went on to %v", got)
			}
		}})
	}
	return out
}

func request(incident, policy string) *oncallproviders.PageRequest {
	return &oncallproviders.PageRequest{IncidentID: incident, Policy: policy, Key: "service:prod/shop/cart", Priority: "P1", Title: "P1: service:prod/shop/cart"}
}

// env is what one case runs on.
type env struct {
	Subject
	t    *testing.T
	id   string
	root *kernel.Root
	reg  oncallproviders.Registry // the guard half
	rec  *fake.Fake               // the obligations half: the dispatcher that the suite mounted
	p    oncallproviders.Provider // the obligations half: the provider, and the name it has
	name string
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

func (e *env) must(what string, err error) {
	e.t.Helper()
	if err != nil {
		e.fail("%s: %v", what, err)
	}
}

func (e *env) pages(tenant, incident string) oncallproviders.PageRef {
	e.t.Helper()
	ref, err := e.p.Page(e.as(tenant), request(incident, e.known.Policy))
	if err != nil || ref.Check(incident) != nil {
		e.fail("Page for %s = %+v, %v", incident, ref, err)
	}
	return *ref
}

// is holds the status of a page to the state, and to who acknowledged where by is not "".
func (e *env) is(tenant string, ref oncallproviders.PageRef, want oncallproviders.PageState, by string) oncallproviders.PageStatus {
	e.t.Helper()
	st, err := e.p.Status(e.as(tenant), &ref)
	if err != nil || st.Check() != nil || st.State != want || by != "" && st.By != by {
		e.fail("Status of %s = %+v, %v; want %s by %q", ref.IncidentID, st, err, want, by)
	}
	return *st
}

// refuses holds every method to an error that matches want.
func (e *env) refuses(ctx context.Context, want error, when string) {
	e.t.Helper()
	ref := oncallproviders.PageRef{IncidentID: "i-1", Ref: "r"}
	_, who := e.p.WhoIsOnCall(ctx, &oncallproviders.WhoRequest{Policy: "p"})
	_, page := e.p.Page(ctx, request("i-1", "p"))
	_, status := e.p.Status(ctx, &ref)
	calls := map[string]error{"WhoIsOnCall": who, "Page": page, "Status": status, "Ack": e.p.Ack(ctx, &oncallproviders.PageAction{Page: ref}), "Resolve": e.p.Resolve(ctx, &oncallproviders.PageAction{Page: ref})}
	if hb, ok := e.p.(oncallproviders.Heartbeater); ok {
		_, calls["Heartbeat"] = hb.Heartbeat(ctx)
	}
	for name, err := range calls {
		if !errors.Is(err, want) {
			e.fail("%s %s = %v, want %v", name, when, err, want)
		}
	}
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

// obligation mounts the fake under the provider and reads its one registration.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.fiber, "the provider")
	names := rec.Inventory()
	if len(names) != 1 {
		e.fail("the provider registered %v, want one name", names)
	}
	e.rec, e.name = rec, names[0]
	e.p, _ = rec.Contribution(e.name)
}

// tenantOf is the tenant of ctx.
func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}
