// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the credentials definition (07-c4-plugin-sdk.md section 8.2;
// ADR-019 decisions 3, 4 and 9). The obligations half is what a mechanism owes: a credential for the
// one call that it was asked for, which ends when it is told to, also by whoever knows no more than
// the change. The guard half is what the provider owes, the real one and the fake: no lease without
// a token that the ledger takes, one for each token, no longer than the token, and the end of each.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel and definitions with their fakes only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	far   *Far
}

// Site is what stands around a provider under test. The root holds both fakes.
type Site struct {
	Tenants *tenantsfake.Fake
	Changes *changesfake.Fake
	// Sweep has the provider end the credentials of the calls of the tenant that never came back.
	Sweep func(t *testing.T, tenant string)
	// Said returns all that the provider wrote until now, to its log and to its audit rows.
	Said func() string
}

// Far is the far end of a mechanism, as its test reaches it.
type Far struct {
	// Claims is a call that the mechanism makes a credential for, and Other one on another target.
	Claims, Other changes.Claims
	// Use does what c names with l at the far end, and returns nil where that lets it.
	Use func(ctx context.Context, l credentials.Lease, c changes.Claims) error
}

// Dispatcher names the fiber of a provider under test, which provides credentials.Key and
// credentials.MechanismKey: Run runs the guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of a mechanism under test, mounted on a root where nothing provides
// credentials.MechanismKey: Run runs the obligations half on it and mounts the fake as its
// dispatcher. The test of a mechanism gives the far end, of which there is one or none. plugin
// check cannot reach it, and then only the cases run that need no credential.
func Contribution(f *kernel.Fiber, far ...Far) Subject {
	s := Subject{fiber: f}
	if len(far) > 0 {
		s.far = &far[0]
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
	rec := deftest.Ran(t, "credentials", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "credentials/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, Subject: s}
			setup(e)
			c.run(e)
		})
	}
}

// endWait is how long the far end may take to refuse a credential that ended (ADR-019 decision 4),
// and longest the life of a lease that is not minutes any more.
const (
	endWait = 15 * time.Second
	longest = time.Hour
)

var obligations = []check{
	{"credentials/register", func(e *env) {
		labels, _ := e.fiber.Effects(e.t.Context())
		for _, kind := range e.kinds {
			if !slices.Contains(labels, credentials.Label(kind)) {
				e.fail("the mechanism's fiber does not hold the registration %q in its ledger: %v", credentials.Label(kind), labels)
			}
		}
	}},
	{"credentials/write", func(e *env) {
		e.known(func(m credentials.Mechanism, far *Far) {
			l := e.writes(m, "acme", far.Claims)
			if left := time.Until(l.Expires); left > longest {
				e.fail("a lease lasts %s, want minutes", left)
			}
			if err := far.Use(e.as("acme"), l, far.Claims); err != nil {
				e.fail("the far end refuses the lease of the call: %v", err)
			}
		})
	}},
	{"credentials/one-action", func(e *env) {
		// Only where the lease keeps its credential can the mechanism hold it to the one target.
		e.known(func(m credentials.Mechanism, far *Far) {
			if l := e.writes(m, "acme", far.Claims); l.Client() != nil && far.Use(e.as("acme"), l, far.Other) == nil {
				e.fail("the client of a lease for %s sends a request for %s", far.Claims.Target, far.Other.Target)
			}
		})
	}},
	{"credentials/end", func(e *env) {
		e.known(func(m credentials.Mechanism, far *Far) {
			back := far.Claims
			back.Rollback = true
			l, other := e.writes(m, "acme", far.Claims), e.writes(m, "acme", back)
			// Who ends it knows the change and what it was to do, and nothing of the token.
			bare := changes.Claims{ChangeID: far.Claims.ChangeID, Action: far.Claims.Action, Target: far.Claims.Target}
			for range 2 {
				if err := m.End(e.as("acme"), bare); err != nil {
					e.fail("End = %v", err)
				}
			}
			for until := time.Now().Add(endWait); far.Use(e.as("acme"), l, far.Claims) == nil; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(until) {
					e.fail("the far end takes a lease that ended %s ago", endWait)
				}
			}
			if err := far.Use(e.as("acme"), other, back); err != nil {
				e.fail("the end of the lease of an apply ends the one of its rollback: %v", err)
			}
			bare.ChangeID = "change-never"
			if err := m.End(e.as("acme"), bare); err != nil {
				e.fail("End of a call that never had a credential = %v", err)
			}
		})
	}},
	{"credentials/tenants", func(e *env) {
		e.known(func(m credentials.Mechanism, far *Far) {
			l := e.writes(m, "acme", far.Claims)
			if err := m.End(e.as("globex"), far.Claims); err != nil {
				e.fail("End for another tenant = %v", err)
			}
			if err := far.Use(e.as("acme"), l, far.Claims); err != nil {
				e.fail("another tenant ends the lease of a change of the same name: %v", err)
			}
		})
	}},
	{"credentials/expires", func(e *env) {
		e.known(func(m credentials.Mechanism, far *Far) {
			short := far.Claims
			short.Expires = time.Now().Add(time.Minute)
			l, err := m.Write(e.as("acme"), short)
			if err != nil || !l.Valid(time.Now()) || l.Expires.After(short.Expires) {
				e.fail("Write for a token that ends in a minute = %v, %v; want a lease no later than %s", l, err, short.Expires)
			}
			past := far.Claims
			past.Expires = time.Now().Add(-time.Hour)
			if l, err := m.Write(e.as("acme"), past); err == nil || l.Valid(time.Now()) {
				e.fail("Write for a token that has ended = %v, %v; want an error and no lease", l, err)
			}
		})
	}},
	{"credentials/disabled", func(e *env) {
		e.rec.Disable("", "globex")
		for tenant, want := range map[string]int{"globex": 0, "acme": len(e.kinds)} {
			if got := e.rec.Kinds(e.as(tenant)); len(got) != want {
				e.fail("with the row disabled for globex %s has a mechanism for %v, want %d kinds", tenant, got, want)
			}
		}
	}},
	{"credentials/ended", func(e *env) {
		ctx, cancel := context.WithCancel(e.as("acme"))
		cancel()
		for _, kind := range e.kinds {
			m, _ := e.rec.Contribution(kind)
			if l, err := m.Write(ctx, e.claims(kind)); !errors.Is(err, context.Canceled) || l.Valid(time.Now()) {
				e.fail("Write under an ended context = %v, %v; want context.Canceled", l, err)
			}
		}
	}},
	{"credentials/release", func(e *env) {
		deftest.Dispose(e.t, e.root, e.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the mechanism's fiber", got)
		}
		for _, kind := range e.kinds {
			m, _ := e.rec.Contribution(kind)
			l, err := m.Write(e.as("acme"), e.claims(kind))
			if end := m.End(e.as("acme"), e.claims(kind)); !errors.Is(err, kernel.ErrInactive) || !errors.Is(end, kernel.ErrInactive) || l.Valid(time.Now()) {
				e.fail("after the mechanism's fiber was disposed Write = %v, %v and End = %v; want kernel.ErrInactive twice", l, err, end)
			}
		}
	}},
}

const secret = "conformance-secret"

func guards() []check {
	out := []check{
		{"credentials/guard-register", func(e *env) {
			f := e.adds("host:ext", &maker{})
			g := e.adds("host:agent", &maker{})
			la, _ := f.Effects(e.t.Context())
			lb, _ := g.Effects(e.t.Context())
			if !slices.Contains(la, credentials.Label("host:ext")) || slices.Contains(la, credentials.Label("host:agent")) || !slices.Contains(lb, credentials.Label("host:agent")) {
				e.fail("each registration is not an effect of its own fiber: %v and %v", la, lb)
			}
			for _, c := range []struct {
				kind changes.TargetKind
				m    credentials.Mechanism
				want error
			}{{"", &maker{}, credentials.ErrMechanism}, {"host", &maker{}, credentials.ErrMechanism}, {"storm", &maker{}, credentials.ErrMechanism}, {"workload", nil, credentials.ErrMechanism}, {"host:ext", &maker{}, tenants.ErrName}} {
				if err := e.root.Plugin(files(c.kind, c.m), nil).Await(e.t.Context()); !errors.Is(err, c.want) {
					e.fail("Register(%q) = %v, want %v", c.kind, err, c.want)
				}
			}
			if got := e.names(); !slices.Equal(got, []string{"host:agent", "host:ext"}) {
				e.fail("after refused registrations Inventory = %v", got)
			}
		}},
		{"credentials/guard-write", func(e *env) {
			m := &maker{life: longest}
			e.adds("workload", m)
			id, t := e.token("acme")
			l, err := e.leases.Write(e.as("acme"), t)
			if err != nil || string(l.Value()) != secret {
				e.fail("Write for a valid token = %v, %v; want the credential of the mechanism", l, err)
			}
			claims, _ := e.ledger.Check(e.as("acme"), t)
			if l.Expires.After(claims.Expires) {
				e.fail("the lease ends at %s, after its token, which ends at %s", l.Expires, claims.Expires)
			}
			if got := m.calls(); len(got) != 1 || got[0] != (made{"acme", "write", claims}) || claims.ChangeID != id {
				e.fail("the mechanism was asked for %+v, want once for %+v of acme", got, claims)
			}
		}},
		{"credentials/guard-token", func(e *env) {
			m := &maker{}
			e.adds("workload", m)
			_, t := e.token("acme")
			_, spent := e.token("acme")
			if err := e.ledger.Report(e.as("acme"), spent, changes.Outcome{Result: changes.ResultLost}); err != nil {
				e.fail("Report = %v", err)
			}
			refuses := func(what, tenant string, t changes.ChangeToken) {
				if l, err := e.leases.Write(e.as(tenant), t); !errors.Is(err, changes.ErrToken) || l.Valid(time.Now()) {
					e.fail("Write for %s = %v, %v; want changes.ErrToken and no lease", what, l, err)
				}
			}
			refuses("no token", "acme", "")
			refuses("a forged token", "acme", t+"x")
			refuses("a spent token", "acme", spent)
			refuses("a token of another tenant", "globex", t)
			e.site.Changes.Expire()
			refuses("an expired token", "acme", t)
			if l, err := e.leases.Write(e.t.Context(), t); !errors.Is(err, tenants.ErrNoTenant) || l.Valid(time.Now()) {
				e.fail("Write under no handle = %v, %v; want tenants.ErrNoTenant", l, err)
			}
			if got := m.calls(); len(got) != 0 {
				e.fail("for tokens that are not valid the mechanism was asked for %+v", got)
			}
		}},
		{"credentials/guard-once", func(e *env) {
			m := &maker{}
			e.adds("workload", m)
			_, t := e.token("acme")
			var got atomic.Int32
			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					if _, err := e.leases.Write(e.as("acme"), t); err == nil {
						got.Add(1)
					} else if !errors.Is(err, credentials.ErrLeased) {
						got.Add(100)
					}
				})
			}
			wg.Wait()
			if got.Load() != 1 || len(m.calls()) != 1 {
				e.fail("16 calls of Write for one token gave %d leases, with %d calls of the mechanism; want one, and credentials.ErrLeased", got.Load(), len(m.calls()))
			}
			e.ends("acme", t)
			if _, err := e.leases.Write(e.as("acme"), t); !errors.Is(err, credentials.ErrLeased) {
				e.fail("Write for a token whose lease ended = %v, want credentials.ErrLeased", err)
			}
		}},
		{"credentials/guard-kind", func(e *env) {
			// The kind of the target picks the mechanism, and none of another kind steps in.
			e.adds("cluster", &maker{})
			_, t := e.token("acme")
			if l, err := e.leases.Write(e.as("acme"), t); !errors.Is(err, credentials.ErrNoMechanism) || l.Valid(time.Now()) {
				e.fail("Write for a workload with a mechanism for clusters alone = %v, %v; want credentials.ErrNoMechanism", l, err)
			}
		}},
		{"credentials/guard-empty", func(e *env) {
			for what, m := range map[string]*maker{"that ended": {life: -time.Minute}, "with nothing in it": {empty: true}} {
				f := e.adds("workload", m)
				_, t := e.token("acme")
				if l, err := e.leases.Write(e.as("acme"), t); err == nil || l.Valid(time.Now()) {
					e.fail("Write through a mechanism that gives a lease %s = %v with no error", what, l)
				}
				deftest.Dispose(e.t, e.root, f)
			}
		}},
		{"credentials/guard-end", func(e *env) {
			m := &maker{}
			e.adds("workload", m)
			_, t := e.token("acme")
			e.ends("acme", t) // no lease yet
			if len(m.calls()) != 0 {
				e.fail("End of a token with no lease reaches the mechanism")
			}
			if _, err := e.leases.Write(e.as("acme"), t); err != nil {
				e.fail("Write = %v", err)
			}
			claims, _ := e.ledger.Check(e.as("acme"), t)
			e.ends("globex", t)
			e.site.Changes.Expire() // the call may outlast its token
			if len(m.calls()) != 1 {
				e.fail("another tenant ends a lease")
			}
			m.fails.Store(true)
			if err := e.leases.End(e.as("acme"), t); err == nil {
				e.fail("End through a mechanism that fails gives no error")
			}
			m.fails.Store(false)
			e.ends("acme", t)
			e.ends("acme", t)
			got := m.calls()
			if len(got) != 3 || got[2].what != "end" || got[2].tenant != "acme" || !same(got[2].claims, claims) {
				e.fail("the mechanism was asked for %+v; want the write, the end that failed and one more end of %+v", got, claims)
			}
		}},
		{"credentials/guard-late", func(e *env) {
			// The mechanism made the credential, and its answer never came.
			m := &maker{hangs: true}
			e.adds("workload", m)
			_, t := e.token("acme")
			if l, err := e.leases.Write(e.as("acme"), t); err == nil || l.Valid(time.Now()) {
				e.fail("Write through a mechanism that outlives its time = %v with no error", l)
			}
			if _, err := e.leases.Write(e.as("acme"), t); !errors.Is(err, credentials.ErrLeased) {
				e.fail("a second Write for that token = %v, want credentials.ErrLeased", err)
			}
			claims, _ := e.ledger.Check(e.as("acme"), t)
			m.fails.Store(true)
			if err := e.leases.End(e.as("acme"), t); err == nil {
				e.fail("End through a mechanism that fails gives no error")
			}
			m.fails.Store(false)
			e.site.Sweep(e.t, "acme") // which ends what an End did not
			got := m.calls()
			if len(got) != 3 || got[0].what != "write" || got[1].what != "end" || got[2].what != "end" || !same(got[1].claims, claims) || !same(got[2].claims, claims) {
				e.fail("the mechanism was asked for %+v; want the write, the end that failed and the one of the sweep, of %+v", got, claims)
			}
		}},
		{"credentials/guard-lost", func(e *env) {
			// A provider that died with the call remembers no lease, and the change tells what to end.
			m := &maker{}
			e.adds("workload", m)
			id, t := e.token("acme")
			if _, err := e.leases.Write(e.as("acme"), t); err != nil {
				e.fail("Write = %v", err)
			}
			if err := e.fiber.Update(e.t.Context(), nil); err != nil {
				e.fail("restart: %v", err)
			}
			e.settle()
			e.active(e.fiber, "the restarted provider")
			e.site.Changes.Abandon()
			e.site.Sweep(e.t, "acme")
			if got := m.calls(); len(got) < 2 || got[1].what != "end" || got[1].tenant != "acme" || !same(got[1].claims, changes.Claims{ChangeID: id, Action: "scale", Target: fake.Target("workload")}) {
				e.fail("after the sweep the mechanism was asked for %+v; want the end of the credential of %s", got, id)
			}
		}},
		{"credentials/guard-silent", func(e *env) {
			m := &maker{}
			e.adds("workload", m)
			_, t := e.token("acme")
			l, err := e.leases.Write(e.as("acme"), t)
			_, again := e.leases.Write(e.as("acme"), t)
			m.fails.Store(true)
			var end error
			for range 64 { // until each breaker opens, which a guard logs with the last error
				end = e.leases.End(e.as("acme"), t)
			}
			for what, s := range map[string]string{"an error": fmt.Sprint(err, again, end), "a print of a lease": fmt.Sprintf("%v %+v %#v %x", l, l, l, l), "the log or an audit row": e.site.Said()} {
				for _, x := range []string{secret, string(t)} {
					if strings.Contains(s, x) {
						e.fail("%s holds a credential or a token", what)
					}
				}
			}
		}},
		{"credentials/guard-again", func(e *env) {
			// A mechanism knows a credential by the change and the call. A change that was refused and
			// approved again is the same to it, so what is left of the call before ends before the next
			// has a credential, and never after.
			m := &maker{}
			e.adds("workload", m)
			id, t := e.token("acme")
			if _, err := e.leases.Write(e.as("acme"), t); err != nil {
				e.fail("Write = %v", err)
			}
			first := t
			m.fails.Store(true)
			if err := e.leases.End(e.as("acme"), t); err == nil {
				e.fail("End through a mechanism that fails gives no error")
			}
			t = e.again("acme", id, t)
			if l, err := e.leases.Write(e.as("acme"), t); err == nil || l.Valid(time.Now()) {
				e.fail("Write while the credential of the call before does not end = %v, %v; want an error", l, err)
			}
			m.fails.Store(false)
			t = e.again("acme", id, t)
			if _, err := e.leases.Write(e.as("acme"), t); err != nil {
				e.fail("Write for a change that was approved again = %v", err)
			}
			var got []string
			for _, c := range m.calls() {
				got = append(got, c.what)
			}
			if want := []string{"write", "end", "end", "end", "write"}; !slices.Equal(got, want) {
				e.fail("the mechanism was asked to %q, want %q", got, want)
			}
			e.ends("acme", first)
			if n := len(m.calls()); n != len(got) {
				e.fail("the end of a call ends the credential of the next one")
			}
		}},
		{"credentials/guard-disabled", func(e *env) {
			m := &maker{}
			e.adds("workload", m)
			e.site.Tenants.Disable("", "globex")
			_, t := e.token("globex")
			if l, err := e.leases.Write(e.as("globex"), t); !errors.Is(err, credentials.ErrNoMechanism) || l.Valid(time.Now()) || len(m.calls()) != 0 {
				e.fail("Write through a mechanism that is disabled for the tenant = %v, %v; want credentials.ErrNoMechanism", l, err)
			}
		}},
		{"credentials/guard-tree", func(e *env) {
			// A mechanism in the tree of a tenant makes the credentials of that tenant alone.
			_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
			in := map[string]*maker{"acme": {}, "globex": {}}
			for tenant, m := range in {
				h, _ := tenants.FromContext(e.as(tenant))
				tree, err := roots.Tree(h)
				if err != nil {
					e.fail("Tree(%s): %v", tenant, err)
				}
				e.active(tree.Plugin(files("workload", m), nil), "the mechanism in the tree of "+tenant)
			}
			_, t := e.token("acme")
			if _, err := e.leases.Write(e.as("acme"), t); err != nil || len(in["acme"].calls()) != 1 || len(in["globex"].calls()) != 0 {
				e.fail("Write for acme = %v, with %d calls of its mechanism and %d of the one of globex", err, len(in["acme"].calls()), len(in["globex"].calls()))
			}
			_, t = e.token("default")
			if _, err := e.leases.Write(e.as("default"), t); !errors.Is(err, credentials.ErrNoMechanism) {
				e.fail("Write for a tenant with no mechanism = %v, want credentials.ErrNoMechanism", err)
			}
		}},
	}
	for _, c := range deftest.GuardCases {
		out = append(out, check{"credentials/guard-" + c.Name, func(e *env) { c.Run(e.guarded(), e.t.Context()) }})
	}
	return append(out, []check{
		{"credentials/guard-dispose", func(e *env) {
			f := e.adds("workload", &maker{})
			deftest.Dispose(e.t, e.root, f)
			_, t := e.token("acme")
			if _, err := e.leases.Write(e.as("acme"), t); !errors.Is(err, credentials.ErrNoMechanism) || len(e.names()) != 0 {
				e.fail("after the mechanism's fiber was disposed Write = %v and Inventory = %v", err, e.names())
			}
			h, late, _ := deftest.Consume(e.t, e.root, credentials.MechanismKey)
			deftest.Dispose(e.t, e.root, h)
			if err := e.reg.Register(late, "workload", &maker{}); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
				e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
			}
		}},
		{"credentials/guard-release", func(e *env) {
			e.adds("workload", &maker{})
			_, t := e.token("acme")
			leases, reg := e.leases, e.reg
			var live *kernel.Context
			e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
			if err := e.fiber.Update(e.t.Context(), nil); err != nil {
				e.fail("restart: %v", err)
			}
			e.settle()
			e.active(e.fiber, "the restarted provider")
			l, err := leases.Write(e.as("acme"), t)
			end, add := leases.End(e.as("acme"), t), reg.Register(live, "cluster", &maker{})
			if !errors.Is(err, kernel.ErrInactive) || !errors.Is(end, kernel.ErrInactive) || !errors.Is(add, kernel.ErrInactive) || l.Valid(time.Now()) || len(reg.Inventory()) != 0 {
				e.fail("on the first activation, with the second one ACTIVE, Write = %v, End = %v, Register = %v; want kernel.ErrInactive each time", err, end, add)
			}
			e.guard()
			if _, err := e.leases.Write(e.as("acme"), t); err != nil { // the mechanism registered again
				e.fail("after a restart of the provider Write = %v", err)
			}
		}},
		{"credentials/guard-side-door", func(e *env) {
			if doors := append(deftest.SideDoors[credentials.Leases](e.leases), deftest.SideDoors[credentials.Registry](e.reg)...); len(doors) > 0 {
				e.fail("the provided values have methods outside their interfaces: %v", doors)
			}
		}},
	}...)
}

// env is what one case runs on.
type env struct {
	Subject
	t      *testing.T
	id     string
	root   *kernel.Root
	leases credentials.Leases // the guard half
	reg    credentials.Registry
	ledger changes.Changes
	rec    *fake.Fake           // the obligations half: the dispatcher that the suite mounted
	kinds  []changes.TargetKind // the obligations half: what the mechanism serves
}

// maker is a mechanism that keeps what it is asked for.
type maker struct {
	life  time.Duration // of its leases, a minute for 0
	empty bool          // its leases hold nothing
	hangs bool          // it answers no Write before the end of its time, and has made the credential
	fails atomic.Bool
	do    func(context.Context) error

	mu  sync.Mutex
	got []made
}

type made struct {
	tenant, what string
	claims       changes.Claims
}

func (m *maker) call(ctx context.Context, what string, c changes.Claims) error {
	h, _ := tenants.FromContext(ctx)
	m.mu.Lock()
	m.got = append(m.got, made{h.Tenant(), what, c})
	m.mu.Unlock()
	if m.fails.Load() {
		return deftest.ErrFar
	}
	return nil
}

func (m *maker) calls() []made {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.got)
}

func (m *maker) Write(ctx context.Context, c changes.Claims) (credentials.Lease, error) {
	if m.do != nil {
		if err := m.do(ctx); err != nil {
			return credentials.Lease{}, err
		}
	}
	life, value := m.life, []byte(secret)
	if life == 0 {
		life = time.Minute
	}
	if m.empty {
		value = nil
	}
	err := m.call(ctx, "write", c)
	if m.hangs {
		<-ctx.Done()
		return credentials.Lease{}, ctx.Err()
	}
	return credentials.Bare(value, time.Now().Add(life)), err
}

func (m *maker) End(ctx context.Context, c changes.Claims) error { return m.call(ctx, "end", c) }

func files(kind changes.TargetKind, m credentials.Mechanism) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/mechanism-" + strings.ReplaceAll(string(kind), ":", "-"), Inject: []kernel.Dep{kernel.Need(credentials.MechanismKey)},
		Apply: func(c *kernel.Context, _ any) error { return credentials.MechanismKey.Of(c).Register(c, kind, m) }})
}

// same compares what an End is told, which leaves out the digest and the end of the token.
func same(a, b changes.Claims) bool {
	a.Digest, a.Expires, b.Digest, b.Expires = [32]byte{}, time.Time{}, [32]byte{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// guarded is the guard cases on Write, each call with a token of its own.
func (e *env) guarded() deftest.Guarded {
	kinds := []changes.TargetKind{"workload", "cluster"}
	made := 0
	return deftest.Guarded{Fail: e.fail,
		Mount: func(do func(context.Context) error) *kernel.Fiber {
			made++
			return e.adds(kinds[made-1], &maker{do: do})
		},
		Call: func(ctx context.Context, tenant string, second bool) error {
			kind := kinds[0]
			if second {
				kind = kinds[1]
			}
			_, t, err := e.approved(tenant, kind)
			if err != nil {
				return err
			}
			_, err = e.leases.Write(tenantsfake.As(ctx, tenant), t)
			return err
		}}
}

// approved returns a change of the tenant on a target of kind with the token of its call. It ends
// no case, so that a goroutine may call it.
func (e *env) approved(tenant string, kind changes.TargetKind) (string, changes.ChangeToken, error) {
	p := planOn(kind)
	ctx := tenantsfake.As(e.t.Context(), tenant)
	c, err := e.ledger.Propose(ctx, identitiesfake.Caller(tenant, "alice", true), p)
	if err == nil {
		err = e.site.Changes.Approve(tenant, c.ID)
	}
	if err != nil {
		return "", "", err
	}
	t, err := e.ledger.Dispatch(ctx, c.ID, p)
	return c.ID, t, err
}

func planOn(kind changes.TargetKind) changes.Plan {
	return changes.Plan{Executor: "world", Action: "scale", Target: fake.Target(kind), Tier: 1, Rollback: changes.Noop}
}

// again returns the next token of the change id, whose call of t was refused and which people then
// approved once more.
func (e *env) again(tenant, id string, t changes.ChangeToken) changes.ChangeToken {
	e.t.Helper()
	err := e.ledger.Report(e.as(tenant), t, changes.Outcome{Result: changes.ResultRefused, Reason: "conformance"})
	if err == nil {
		err = e.site.Changes.Approve(tenant, id)
	}
	if err == nil {
		t, err = e.ledger.Dispatch(e.as(tenant), id, planOn("workload"))
	}
	if err != nil {
		e.fail("the ledger gives no second token: %v", err)
	}
	return t
}

func (e *env) token(tenant string) (string, changes.ChangeToken) {
	e.t.Helper()
	id, t, err := e.approved(tenant, "workload")
	if err != nil {
		e.fail("the ledger gives no token: %v", err)
	}
	return id, t
}

func (e *env) ends(tenant string, t changes.ChangeToken) {
	e.t.Helper()
	if err := e.leases.End(e.as(tenant), t); err != nil {
		e.fail("End = %v", err)
	}
}

// known runs do where the test of the mechanism gave its far end.
func (e *env) known(do func(credentials.Mechanism, *Far)) {
	e.t.Helper()
	if e.far == nil {
		return
	}
	m, ok := e.rec.Contribution(changes.KindOf(e.far.Claims.Target))
	if !ok {
		e.fail("the mechanism does not serve %s", e.far.Claims.Target)
	}
	do(m, e.far)
}

func (e *env) writes(m credentials.Mechanism, tenant string, c changes.Claims) credentials.Lease {
	e.t.Helper()
	l, err := m.Write(e.as(tenant), c)
	if err != nil || !l.Valid(time.Now()) {
		e.fail("Write = %v, %v; want a lease that holds", l, err)
	}
	return l
}

func (e *env) claims(kind changes.TargetKind) changes.Claims {
	if e.far != nil && kind == changes.KindOf(e.far.Claims.Target) {
		return e.far.Claims
	}
	return changes.Claims{ChangeID: "change-0", Action: "scale", Target: fake.Target(kind), Expires: time.Now().Add(time.Minute)}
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

func (e *env) names() (out []string) {
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

func (e *env) adds(kind changes.TargetKind, m *maker) *kernel.Fiber {
	e.t.Helper()
	return e.mount(files(kind, m))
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

// guard waits for the provider and reads both keys through consumers.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.fiber, "the provider")
	_, _, e.leases = deftest.Consume(e.t, e.root, credentials.Key)
	_, _, e.reg = deftest.Consume(e.t, e.root, credentials.MechanismKey)
	_, _, e.ledger = deftest.Consume(e.t, e.root, changes.Key)
	e.settle()
}

// obligation mounts the fake under the mechanism and reads what it registered.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.fiber, "the mechanism")
	e.rec = rec
	for _, name := range rec.Inventory() {
		e.kinds = append(e.kinds, changes.TargetKind(name))
	}
	if len(e.kinds) == 0 {
		e.fail("the mechanism registered for no kind of target")
	}
}
