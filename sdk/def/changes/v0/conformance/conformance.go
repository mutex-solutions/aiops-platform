// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the changes definition (07-c4-plugin-sdk.md section 8.2;
// 03-c3-kernel.md sections 8.3 and 8.4; ADR-066 decision 8). It holds the provider of the key and
// the fake to the path of a write: nothing is applied without a quorum that holds, on a plan that
// is another one by now, or past a listener that objects; a token is for one call of one change of
// one tenant and does not outlive its provider; and what became of a call is recorded once.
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
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the provider under test, made by Provider.
type Subject struct {
	fiber *kernel.Fiber
	site  Site
}

// Site is what stands around the provider under test. The root has the fake of tenants. Each
// function returns once the ledger has recorded what it says, for the change id of the tenant.
type Site struct {
	// Approve gives the change the quorum that it waits for, at the tier that it asks, Deny denies
	// it, and Lapse lets the time of the approval end.
	Approve, Deny, Lapse func(t *testing.T, tenant, id string)
	// Revoke takes the vote of an approver that counted, so that the quorum does not hold any more.
	Revoke func(t *testing.T, tenant, id string)
	// Expire ends the life of every open token, and Abandon the time in which a report on such a
	// call could still come.
	Expire, Abandon func(t *testing.T)
	// Conclude has the checks of an applied change end with v, for the reason of an uncertain one.
	Conclude func(t *testing.T, tenant, id string, v changes.Verdict, reason string)
	// Land has a sender tell the tenant of a change. The same App, Revision and Start again is the same
	// change.
	Land func(t *testing.T, tenant string, x Landed)
}

// Landed is a change that a sender tells of. The summary of its candidate begins with App.
type Landed struct {
	App, Revision string
	Start         time.Time
	Targets       []entity.Ref
}

// Provider names the fiber of a provider of changes.Key under test.
func Provider(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: s} }

// Mount mounts the provider under test on a root of its own and returns it with the root (ADR-059
// decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

// Run runs each case on a mount of its own.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	rec := deftest.Ran(t, "changes", "obligations", "guard")
	for _, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "changes/"), func(t *testing.T) {
			s, root := mount(t)
			e := &env{t: t, id: c.id, root: root, Subject: s}
			e.active(s.fiber, "the provider")
			e.consume()
			c.run(e)
		})
	}
}

// Plan is a valid plan that can be undone, of the tier 1.
func Plan() changes.Plan {
	return changes.Plan{Executor: "world", Action: "scale", Target: ref("workload:prod/shop/Deployment/web"), Params: json.RawMessage(`{"replicas":3,"why":"load"}`),
		Resolved: json.RawMessage(`{"uid":"u-1"}`), PreState: json.RawMessage(`{"replicas":2}`), Blast: []entity.Ref{ref("service:prod/shop/web")}, Tier: 1, Rollback: "scale back"}
}

func ref(s string) entity.Ref {
	r, err := entity.Parse(s)
	if err != nil {
		panic(err)
	}
	return r
}

var changeID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

type check struct {
	id  string
	run func(e *env)
}

var cases = []check{
	{"changes/propose", func(e *env) {
		p := Plan()
		c := e.propose("acme", p)
		if !changeID.MatchString(c.ID) || c.State != changes.PendingApproval || c.Requester != alice.Subject() || c.Tier != 1 || c.Verdict != "" || c.Receipt != nil || c.Created.IsZero() || !c.Applied.IsZero() {
			e.fail("a proposed change is %+v; want one with an id, pending_approval, for its requester, at the tier of its plan", c)
		}
		if c.Plan.Digest() != p.Digest() || string(c.Plan.PreState) != string(p.PreState) {
			e.fail("the change holds the plan %+v, want %+v", c.Plan, p)
		}
		if other := e.propose("acme", p); other.ID == c.ID {
			e.fail("two proposals of one plan are the one change %s", c.ID)
		}
		p.Blast[0], p.Params[2] = ref("cluster:prod"), 'X'
		if got := e.get("acme", c.ID); got.Plan.Digest() != Plan().Digest() {
			e.fail("the caller changes the plan of a change through what it proposed")
		}
	}},
	{"changes/propose-refused", func(e *env) {
		for what, do := range map[string]func(*changes.Plan){
			"with nothing in it":            func(p *changes.Plan) { *p = changes.Plan{} },
			"on a key-only target":          func(p *changes.Plan) { p.Target = ref("control:c-1") },
			"above the highest tier":        func(p *changes.Plan) { p.Tier = 4 },
			"that says no rollback":         func(p *changes.Plan) { p.Rollback = "" },
			"with a key twice in its input": func(p *changes.Plan) { p.Params = json.RawMessage(`{"replicas":3,"replicas":300}`) },
			"that is a rollback":            func(p *changes.Plan) { p.RollbackOf = "change-1" },
		} {
			p := Plan()
			do(&p)
			if c, err := e.led.Propose(as(e.t, "acme"), alice, p); !errors.Is(err, changes.ErrPlan) || c.ID != "" {
				e.fail("Propose of a plan %s = %q, %v; want changes.ErrPlan", what, c.ID, err)
			}
		}
		for what, by := range map[string]identities.Caller{"nobody": {}, "a caller of another tenant": identitiesfake.Caller("globex", "alice", true)} {
			if _, err := e.led.Propose(as(e.t, "acme"), by, Plan()); !errors.Is(err, changes.ErrCaller) {
				e.fail("Propose by %s = %v, want changes.ErrCaller", what, err)
			}
		}
		if all := e.list("acme", changes.Filter{}); len(all) != 0 {
			e.fail("refused proposals leave the changes %+v", all)
		}
	}},
	{"changes/dispatch", func(e *env) {
		c := e.approved("acme", Plan())
		if c.State != changes.Approved {
			e.fail("with its quorum the change is %s", c.State)
		}
		fresh := Plan()
		fresh.Params, fresh.PreState = json.RawMessage(`{ "why": "load", "replicas": 3 }`), json.RawMessage(`{"replicas":5}`)
		t := e.dispatch("acme", c.ID, fresh)
		claims, err := e.led.Check(as(e.t, "acme"), t)
		if err != nil || claims.ChangeID != c.ID || claims.Digest != Plan().Digest() || claims.Action != "scale" || claims.Target != fresh.Target || claims.Rollback || claims.Expires.IsZero() {
			e.fail("Check = %+v, %v; want what the token is for", claims, err)
		}
		if got := e.get("acme", c.ID); got.State != changes.Applying || string(got.Plan.PreState) != string(fresh.PreState) {
			e.fail("a dispatched change is %s with the pre-state %s; want applying with the one of now, %s", got.State, got.Plan.PreState, fresh.PreState)
		}
		e.report("acme", t, applied)
		if got := e.get("acme", c.ID); (got.State != changes.Applied && got.State != changes.Verifying) || got.Receipt == nil || *got.Receipt != *applied.Receipt || got.Applied.Before(got.Created) || got.Verdict != "" {
			e.fail("after a receipt the change is %+v; want it applied or verifying, with the receipt and no verdict", got)
		}
	}},
	{"changes/unapproved", func(e *env) {
		for what, end := range map[string]func(*testing.T, string, string){"waits": func(*testing.T, string, string) {}, "is denied": e.site.Deny, "is expired": e.site.Lapse} {
			c := e.propose("acme", Plan())
			end(e.t, "acme", c.ID)
			before := e.get("acme", c.ID).State
			if t, err := e.led.Dispatch(as(e.t, "acme"), c.ID, Plan()); t != "" || !errors.Is(err, changes.ErrState) {
				e.fail("Dispatch of a change that %s = %v; want changes.ErrState and no token", what, err)
			}
			if want := map[string]changes.State{"waits": changes.PendingApproval, "is denied": changes.Denied, "is expired": changes.Expired}[what]; before != want || e.get("acme", c.ID).State != want {
				e.fail("a change that %s is %s, and after a refused dispatch %s", what, before, e.get("acme", c.ID).State)
			}
		}
		if t, err := e.led.Dispatch(as(e.t, "acme"), "change-0", Plan()); t != "" || !errors.Is(err, changes.ErrUnknown) {
			e.fail("Dispatch of a change that is none = %v, want changes.ErrUnknown", err)
		}
	}},
	{"changes/digest", func(e *env) {
		c := e.approved("acme", Plan())
		fresh := Plan()
		fresh.Resolved = json.RawMessage(`{"uid":"u-2"}`)
		e.goesBack("whose target is another object by now", "acme", c.ID, fresh)
		got := e.get("acme", c.ID)
		if got.Plan.Digest() != fresh.Digest() {
			e.fail("the approval is asked for the old plan again")
		}
		if _, err := e.led.Dispatch(as(e.t, "acme"), c.ID, fresh); !errors.Is(err, changes.ErrState) {
			e.fail("Dispatch with no approval of the new plan = %v, want changes.ErrState", err)
		}
		e.site.Approve(e.t, "acme", c.ID)
		e.goesBack("with the plan of before", "acme", c.ID, Plan())
		e.site.Approve(e.t, "acme", c.ID)
		e.dispatch("acme", c.ID, Plan())
	}},
	{"changes/other-request", func(e *env) {
		c := e.approved("acme", Plan())
		for what, do := range map[string]func(*changes.Plan){
			"action": func(p *changes.Plan) { p.Action = "restart" }, "executor": func(p *changes.Plan) { p.Executor = "other" },
			"target": func(p *changes.Plan) { p.Target = ref("workload:prod/shop/Deployment/db") }, "parameters": func(p *changes.Plan) { p.Params = json.RawMessage(`{"replicas":300}`) },
			"rollback": func(p *changes.Plan) { p.RollbackOf = c.ID },
		} {
			p := Plan()
			do(&p)
			if t, err := e.led.Dispatch(as(e.t, "acme"), c.ID, p); t != "" || !errors.Is(err, changes.ErrPlan) || e.get("acme", c.ID).State != changes.Approved {
				e.fail("Dispatch with a plan of another %s = %v; want changes.ErrPlan and the change as it was", what, err)
			}
		}
	}},
	{"changes/quorum", func(e *env) {
		c := e.approved("acme", Plan())
		e.site.Revoke(e.t, "acme", c.ID)
		e.goesBack("whose quorum does not hold", "acme", c.ID, Plan())
		e.site.Approve(e.t, "acme", c.ID)
		e.dispatch("acme", c.ID, Plan())
	}},
	{"changes/gate-denies", func(e *env) {
		var ruling atomic.Value
		ruling.Store(changes.Deny)
		fault := errors.New("conformance: the listener cannot tell")
		allows := func(context.Context, changes.GateRequest) (changes.Ruling, error) { return changes.Allow, nil }
		e.listens(e.root.Context(), allows) // one before the listener that fails, and one behind it
		e.listens(e.root.Context(), func(context.Context, changes.GateRequest) (changes.Ruling, error) {
			if r := ruling.Load().(changes.Ruling); r != "" {
				return r, nil
			}
			return changes.Allow, fault
		})
		e.listens(e.root.Context(), allows)
		c := e.approved("acme", Plan())
		e.goesBack("that a listener denies", "acme", c.ID, Plan())
		ruling.Store(changes.Ruling(""))
		e.site.Approve(e.t, "acme", c.ID)
		if t, err := e.led.Dispatch(as(e.t, "acme"), c.ID, Plan()); t != "" || !errors.Is(err, fault) || errors.Is(err, changes.ErrReturned) || e.get("acme", c.ID).State != changes.Approved {
			e.fail("Dispatch with a listener that fails = %v, and the change is %s; want its error, that is not changes.ErrReturned, and the change approved still", err, e.get("acme", c.ID).State)
		}
		ruling.Store(changes.Allow)
		e.dispatch("acme", c.ID, Plan())
	}},
	{"changes/gate-raises", func(e *env) {
		e.listens(e.root.Context(), func(context.Context, changes.GateRequest) (changes.Ruling, error) { return changes.Raise, nil })
		c := e.approved("acme", Plan())
		e.goesBack("that a listener raises", "acme", c.ID, Plan())
		if got := e.get("acme", c.ID); got.Tier != 2 || got.Plan.Tier != 1 {
			e.fail("a raised change of the tier 1 asks for its approval at %d, with a plan of the tier %d; want 2 and 1", got.Tier, got.Plan.Tier)
		}
		e.site.Approve(e.t, "acme", c.ID)
		e.dispatch("acme", c.ID, Plan()) // approved at the raised tier, it is not raised again
		top := Plan()
		top.Tier = changes.MaxTier
		e.dispatch("acme", e.approved("acme", top).ID, top) // there is no tier above
	}},
	{"changes/gate-request", func(e *env) {
		var asked atomic.Value
		e.listens(e.root.Context(), func(ctx context.Context, r changes.GateRequest) (changes.Ruling, error) {
			h, _ := tenants.FromContext(ctx)
			asked.Store(fmt.Sprintf("%s %+v", h.Tenant(), r))
			if end, ok := ctx.Deadline(); !ok || time.Until(end) > 2*time.Second {
				asked.Store("a check with no deadline within two seconds")
			}
			return changes.Allow, nil
		})
		c := e.approved("acme", Plan())
		e.dispatch("acme", c.ID, Plan())
		p := Plan()
		if want := fmt.Sprintf("acme %+v", changes.GateRequest{Digest: p.Digest(), ActionClass: "scale", Targets: []entity.Ref{p.Target, p.Blast[0]}, Requester: alice.Subject()}); asked.Load() != want {
			e.fail("the listener was asked with %v, want %s", asked.Load(), want)
		}
	}},
	{"changes/gate-tree", func(e *env) {
		// A listener in the tree of a tenant has a say in the changes of that tenant alone.
		_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
		h, _ := tenants.FromContext(as(e.t, "globex"))
		tree, err := roots.Tree(h)
		if err != nil {
			e.fail("Tree(globex): %v", err)
		}
		e.listens(tree, func(context.Context, changes.GateRequest) (changes.Ruling, error) { return changes.Deny, nil })
		e.dispatch("acme", e.approved("acme", Plan()).ID, Plan())
		e.goesBack("that a listener of its tenant denies", "globex", e.approved("globex", Plan()).ID, Plan())
	}},
	{"changes/token", func(e *env) {
		c := e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		other := e.dispatch("acme", e.approved("acme", Plan()).ID, Plan())
		mid := len(t) / 2
		forged := changes.ChangeToken(string(t[:mid]) + string(t[mid]^1) + string(t[mid+1:]))
		cross := changes.ChangeToken(string(t[:mid]) + string(other[min(mid, len(other)):]))
		for what, x := range map[string]changes.ChangeToken{"no token": "", "a forged token": forged, "the halves of two tokens": cross, "a token with more behind it": t + "A", "a change id": changes.ChangeToken(c.ID)} {
			e.refuses(what, "acme", x)
		}
		e.refuses("a token of another tenant", "globex", t)
		if got := fmt.Sprintf("%v %s %q %x %#v %+v", t, t, t, t, t, struct{ T changes.ChangeToken }{t}); strings.Contains(got, string(t)) || strings.Contains(got, fmt.Sprintf("%x", string(t))) {
			e.fail("a token prints itself")
		}
		if _, err := e.led.Check(as(e.t, "acme"), t); err != nil {
			e.fail("after refused ones the token itself is refused: %v", err)
		}
		e.report("acme", t, applied)
		e.refuses("a spent token", "acme", t)
	}},
	{"changes/token-expires", func(e *env) {
		c := e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		e.site.Expire(e.t)
		if claims, err := e.led.Check(as(e.t, "acme"), t); !errors.Is(err, changes.ErrToken) || claims != (changes.Claims{}) {
			e.fail("Check of an expired token = %+v, %v; want changes.ErrToken", claims, err)
		}
		// The call may have begun in time and end after it.
		e.report("acme", t, applied)
		if got := e.get("acme", c.ID); got.Receipt == nil {
			e.fail("the receipt of a call that outran its token is lost: %+v", got)
		}
	}},
	{"changes/abandoned", func(e *env) {
		c := e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		e.site.Abandon(e.t)
		e.isLost("acme", c.ID)
		e.refuses("a token of a call that counts as lost", "acme", t)
	}},
	{"changes/restart", func(e *env) {
		c, waits := e.approved("acme", Plan()), e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		if err := e.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		e.settle()
		e.active(e.fiber, "the restarted provider")
		e.consume()
		e.refuses("a token from before a restart", "acme", t)
		if again, err := e.led.Dispatch(as(e.t, "acme"), c.ID, Plan()); again != "" || !errors.Is(err, changes.ErrState) {
			e.fail("Dispatch of a change that was applying at a restart = %v, want changes.ErrState: it is never applied again", err)
		}
		e.isLost("acme", c.ID)
		e.dispatch("acme", waits.ID, Plan()) // an approval holds over a restart
	}},
	{"changes/refused", func(e *env) {
		c := e.approved("acme", Plan())
		e.report("acme", e.dispatch("acme", c.ID, Plan()), changes.Outcome{Result: changes.ResultRefused, Reason: "a conflict"})
		if got := e.get("acme", c.ID); got.State != changes.PendingApproval || got.Reason != "a conflict" || got.Verdict != "" || got.Receipt != nil {
			e.fail("a change whose apply was refused is %+v; want it pending_approval for that reason, with no verdict", got)
		}
		e.site.Approve(e.t, "acme", c.ID)
		e.report("acme", e.dispatch("acme", c.ID, Plan()), applied)
	}},
	{"changes/lost", func(e *env) {
		c := e.approved("acme", Plan())
		e.report("acme", e.dispatch("acme", c.ID, Plan()), changes.Outcome{Result: changes.ResultLost})
		e.isLost("acme", c.ID)
	}},
	{"changes/outcomes", func(e *env) {
		c := e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		for _, o := range []changes.Outcome{{}, {Result: "done"}, {Result: changes.ResultApplied}, {Result: changes.ResultRefused}, {Result: changes.ResultFailed}, {Result: changes.ResultLost, Receipt: applied.Receipt}} {
			if err := e.led.Report(as(e.t, "acme"), t, o); !errors.Is(err, changes.ErrOutcome) || e.get("acme", c.ID).State != changes.Applying {
				e.fail("Report of %+v = %v; want changes.ErrOutcome and the change as it was", o, err)
			}
		}
		e.report("acme", t, applied)
	}},
	{"changes/verdicts", func(e *env) {
		p := Plan()
		p.Rollback = changes.Noop
		for _, c := range []struct {
			v      changes.Verdict
			reason string
			want   changes.State
		}{
			{changes.VerdictCleared, "", changes.Completed}, {changes.VerdictStillPresent, "", changes.Completed}, {changes.VerdictFailed, "", changes.Failed},
			{changes.VerdictUncertain, changes.NoData, changes.Uncertain}, {changes.VerdictUncertain, changes.Unreadable, changes.Uncertain},
		} {
			id := e.concluded("acme", p, c.v, c.reason)
			if got := e.get("acme", id); got.State != c.want || got.Verdict != c.v || c.reason != "" && got.Reason != c.reason {
				e.fail("after the verdict %s the change is %s with the verdict %q and the reason %q; want %s", c.v, got.State, got.Verdict, got.Reason, c.want)
			}
			if all := e.list("acme", changes.Filter{RollbackOf: id}); len(all) != 0 {
				e.fail("after the verdict %s a change that cannot be undone, or needs no undoing, has the rollback %+v", c.v, all)
			}
		}
	}},
	{"changes/rollback", func(e *env) {
		for _, how := range []string{"after a verdict", "after a failed apply"} {
			c := e.approved("acme", Plan())
			fresh := Plan()
			fresh.PreState = json.RawMessage(`{"replicas":7}`)
			t := e.dispatch("acme", c.ID, fresh)
			if how == "after a verdict" {
				e.report("acme", t, applied)
				e.site.Conclude(e.t, "acme", c.ID, changes.VerdictFailed, "")
			} else {
				e.report("acme", t, changes.Outcome{Result: changes.ResultFailed, Reason: "it broke"})
				if got := e.get("acme", c.ID); got.Reason != "it broke" || got.Verdict != "" {
					e.fail("a failed apply leaves %+v; want its reason and no verdict", got)
				}
			}
			back := e.rollback("acme", c.ID)
			if got := e.get("acme", c.ID); got.State != changes.Failed {
				e.fail("%s the change is %s before its rollback is approved, want failed", how, got.State)
			}
			if back.State != changes.PendingApproval || back.Requester != alice.Subject() || back.Tier != 1 || back.Plan.Tier != 1 || back.Plan.Action != "scale" || string(back.Plan.PreState) != string(fresh.PreState) {
				e.fail("%s the rollback is %+v; want it pending_approval at the same tier, for the same requester, with the pre-state that the dispatch captured", how, back)
			}
			if back.Plan.Digest() == fresh.Digest() {
				e.fail("the approval of a change is good for its rollback: both plans have one digest")
			}
			e.site.Approve(e.t, "acme", back.ID)
			if got := e.get("acme", c.ID); got.State != changes.RollingBack {
				e.fail("with the rollback approved the change is %s, want rolling_back", got.State)
			}
			t = e.dispatch("acme", back.ID, back.Plan)
			if claims, err := e.led.Check(as(e.t, "acme"), t); err != nil || !claims.Rollback || claims.ChangeID != back.ID {
				e.fail("the token of a rollback is for %+v, %v", claims, err)
			}
			e.report("acme", t, applied)
			e.site.Conclude(e.t, "acme", back.ID, changes.VerdictStillPresent, "")
			if got := e.get("acme", c.ID); got.State != changes.RolledBack {
				e.fail("with the rollback completed the change is %s, want rolled_back", got.State)
			}
		}
	}},
	{"changes/rollback-fixed", func(e *env) {
		// What a rollback writes is its pre-state, so nobody dispatches it with another one.
		back := e.rollback("acme", e.concluded("acme", Plan(), changes.VerdictFailed, ""))
		e.site.Approve(e.t, "acme", back.ID)
		fresh := back.Plan.Clone()
		fresh.PreState = json.RawMessage(`{"replicas":700}`)
		t, err := e.led.Dispatch(as(e.t, "acme"), back.ID, fresh)
		if got := e.get("acme", back.ID); t != "" || !errors.Is(err, changes.ErrPlan) || got.State != changes.Approved || string(got.Plan.PreState) != string(back.Plan.PreState) {
			e.fail("a dispatch of a rollback with another pre-state = %v, and the change is %s with %s; want changes.ErrPlan and the change as it was", err, got.State, got.Plan.PreState)
		}
		e.dispatch("acme", back.ID, back.Plan)
	}},
	{"changes/rollback-ends", func(e *env) {
		for how, end := range map[string]func(id string, p changes.Plan){
			"denied": func(id string, _ changes.Plan) { e.site.Deny(e.t, "acme", id) },
			"failed": func(id string, p changes.Plan) {
				e.site.Approve(e.t, "acme", id)
				e.report("acme", e.dispatch("acme", id, p), changes.Outcome{Result: changes.ResultFailed, Reason: "it broke"})
			},
			"lost": func(id string, p changes.Plan) {
				e.site.Approve(e.t, "acme", id)
				e.report("acme", e.dispatch("acme", id, p), changes.Outcome{Result: changes.ResultLost})
			},
		} {
			id := e.concluded("acme", Plan(), changes.VerdictFailed, "")
			back := e.rollback("acme", id)
			end(back.ID, back.Plan)
			if got := e.get("acme", id); got.State != changes.Failed {
				e.fail("with its rollback %s the change is %s, want failed", how, got.State)
			}
			if all := e.list("acme", changes.Filter{RollbackOf: back.ID}); len(all) != 0 {
				e.fail("a rollback that is %s has a rollback of its own: %+v", how, all)
			}
		}
	}},
	{"changes/withdraw", func(e *env) {
		withdraw := func(id string) error { return e.led.Withdraw(as(e.t, "acme"), id, alice.Subject(), "nobody wants it") }
		denied := func(what, id string) {
			e.t.Helper()
			for range 2 { // a second call changes nothing
				if err := withdraw(id); err != nil {
					e.fail("Withdraw of a change that %s = %v", what, err)
				}
			}
			if got := e.get("acme", id); got.State != changes.Denied || got.Reason != "nobody wants it" || got.Verdict != "" {
				e.fail("a change that %s and was taken back is %s for %q with the verdict %q; want it denied for the reason", what, got.State, got.Reason, got.Verdict)
			}
			if t, err := e.led.Dispatch(as(e.t, "acme"), id, Plan()); t != "" || !errors.Is(err, changes.ErrState) && !errors.Is(err, changes.ErrPlan) {
				e.fail("Dispatch of a change that was taken back = %v; want no token", err)
			}
		}
		one, other := e.propose("acme", Plan()), e.propose("acme", Plan())
		denied("waits", one.ID)
		if got := e.get("acme", other.ID).State; got != changes.PendingApproval {
			e.fail("another change of the plan is %s, want it to wait on", got)
		}
		e.site.Approve(e.t, "acme", other.ID)
		denied("is approved", other.ID)
		// Finish the call before the writes whose rollbacks we take back.
		e.report("acme", e.dispatch("acme", e.approved("acme", Plan()).ID, Plan()), applied)

		for what, approve := range map[string]bool{"undoes another": false, "undoes another and is approved": true} {
			id := e.concluded("acme", Plan(), changes.VerdictFailed, "")
			back := e.rollback("acme", id)
			if approve {
				e.site.Approve(e.t, "acme", back.ID)
			}
			denied(what, back.ID)
			if got := e.get("acme", id).State; got != changes.Failed {
				e.fail("with its rollback taken back a change is %s, want failed", got)
			}
		}

		c := e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		if err := withdraw(c.ID); !errors.Is(err, changes.ErrState) || e.get("acme", c.ID).State != changes.Applying {
			e.fail("Withdraw of a change whose token is out = %v; want changes.ErrState and the change as it was", err)
		}
		e.report("acme", t, applied)
		if err := withdraw(c.ID); !errors.Is(err, changes.ErrState) {
			e.fail("Withdraw of an applied change = %v, want changes.ErrState", err)
		}
		if err := e.led.Withdraw(as(e.t, "globex"), e.propose("acme", Plan()).ID, "", "x"); !errors.Is(err, changes.ErrUnknown) {
			e.fail("Withdraw of a change of another tenant = %v, want changes.ErrUnknown", err)
		}
	}},
	{"changes/once", func(e *env) {
		// Of many dispatches at once one gets a token.
		c := e.approved("acme", Plan())
		var got atomic.Int32
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if t, err := e.led.Dispatch(as(e.t, "acme"), c.ID, Plan()); err == nil && t != "" {
					got.Add(1)
				}
			})
		}
		wg.Wait()
		if n := got.Load(); n != 1 || e.get("acme", c.ID).State != changes.Applying {
			e.fail("16 dispatches of one change at once got %d tokens, want 1", n)
		}
	}},
	{"changes/tenants", func(e *env) {
		c := e.approved("acme", Plan())
		if _, err := e.led.Get(as(e.t, "globex"), c.ID); !errors.Is(err, changes.ErrUnknown) {
			e.fail("Get of a change of another tenant = %v, want changes.ErrUnknown", err)
		}
		if t, err := e.led.Dispatch(as(e.t, "globex"), c.ID, Plan()); t != "" || !errors.Is(err, changes.ErrUnknown) {
			e.fail("Dispatch of a change of another tenant = %v, want changes.ErrUnknown", err)
		}
		if all := e.list("globex", changes.Filter{}); len(all) != 0 {
			e.fail("List shows the changes of another tenant: %+v", all)
		}
		none := e.t.Context()
		_, propose := e.led.Propose(none, alice, Plan())
		_, dispatch := e.led.Dispatch(none, c.ID, Plan())
		_, checked := e.led.Check(none, "x")
		_, get := e.led.Get(none, c.ID)
		_, list := e.led.List(none, changes.Filter{})
		_, found := e.led.Candidates(none, changes.Scope{Key: Plan().Target})
		_, landed := e.led.Landed(none, changes.Window{On: Plan().Target, From: time.Now(), To: time.Now(), Limit: 1})
		_, told := e.led.Told(none, "x")
		for _, err := range []error{propose, dispatch, checked, get, list, found, landed, told, e.led.Report(none, "x", applied), e.led.Withdraw(none, c.ID, "", "x")} {
			if !errors.Is(err, tenants.ErrNoTenant) {
				e.fail("a call with no handle = %v, want tenants.ErrNoTenant", err)
			}
		}
	}},
	{"changes/list", func(e *env) {
		var ids []string
		for i := range 5 { // an approval is for one plan, so each has its own
			p := Plan()
			p.Params = json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, i))
			ids = append(ids, e.propose("acme", p).ID)
		}
		e.site.Approve(e.t, "acme", ids[1])
		e.site.Approve(e.t, "acme", ids[3])
		slices.Reverse(ids) // the newest first
		for _, c := range []struct {
			f    changes.Filter
			want []string
		}{
			{changes.Filter{}, ids}, {changes.Filter{Limit: 2}, ids[:2]}, {changes.Filter{Limit: 2, After: ids[1]}, ids[2:4]}, {changes.Filter{After: ids[4]}, nil},
			{changes.Filter{States: []changes.State{changes.Approved, changes.Denied}}, []string{ids[1], ids[3]}},
			{changes.Filter{States: []changes.State{changes.Approved}, Limit: 1}, ids[1:2]}, {changes.Filter{RollbackOf: ids[0]}, nil},
		} {
			var got []string
			for _, x := range e.list("acme", c.f) {
				got = append(got, x.ID)
			}
			if !slices.Equal(got, c.want) {
				e.fail("List(%+v) = %v, want %v", c.f, got, c.want)
			}
		}
	}},
	{"changes/candidates", func(e *env) {
		web, other := ref("workload:prod/shop/Deployment/web"), ref("workload:prod/shop/Deployment/other")
		host, ns := ref("host:agent/n-1"), ref("namespace:prod/shop")
		scope := changes.Scope{Key: ref("service:prod/shop/cart"), Entities: []entity.Ref{web, host, ns}, Began: time.Now().Truncate(time.Second)}
		land := func(tenant, app string, before time.Duration, on ...entity.Ref) {
			e.site.Land(e.t, tenant, Landed{App: app, Revision: "r-1", Start: scope.Began.Add(-before), Targets: on})
		}
		is := func(what string, s changes.Scope, want ...string) changes.Candidates {
			e.t.Helper()
			got, err := e.led.Candidates(as(e.t, "acme"), s)
			var list []string
			for _, c := range got.List {
				app, _, _ := strings.Cut(c.Summary, " ")
				list = append(list, app+" by the "+string(c.Match))
			}
			if err != nil || !slices.Equal(list, want) {
				e.fail("the candidates %s are %q, %v; want %q", what, list, err, want)
			}
			return got
		}
		if got := is("of a ledger with none", scope); !got.Since.Before(scope.Began) {
			e.fail("the ledger is read from %s on, and the incident began at %s", got.Since, scope.Began)
		}
		land("acme", "namespace", time.Minute, ns)
		land("acme", "neighbour", 2*time.Minute, other) // whose sender does not name its namespace
		land("acme", "host", time.Hour, host)
		land("acme", "workload", 2*time.Hour, web, ns)
		land("acme", "elsewhere", time.Minute, ref("workload:prod/pay/Deployment/web"), ref("cluster:prod"))
		land("acme", "ancient", 100*24*time.Hour, scope.Key)
		land("globex", "foreign", time.Minute, scope.Key)
		is("by their match", scope, "workload by the same entity", "host by the same host", "namespace by the same namespace", "neighbour by the same namespace")
		land("acme", "old", 3*time.Hour, scope.Key)
		land("acme", "new", time.Hour, scope.Key, host)
		land("acme", "new", time.Hour, scope.Key, host) // which the sender tells again
		got := is("of the key", scope, "new by the same key", "old by the same key", "workload by the same entity", "host by the same host", "namespace by the same namespace")
		for i, c := range got.List {
			if text := c.Text(); !changeID.MatchString(c.ID) || c.Source == "" || c.Actor == changes.Platform || c.Outcome == "" || c.Start.IsZero() || len(c.Targets) == 0 || !slices.Equal(changes.CandidateIDs(text), []string{c.ID}) {
				e.fail("the candidate %d is %+v, with the text %q", i, c, text)
			}
		}
		land("acme", "during", -time.Hour, scope.Key)
		is("once one landed after the start", scope, "during by the same key", "new by the same key", "old by the same key", "workload by the same entity", "host by the same host")
		is("of an incident that names nothing", changes.Scope{Key: ref("unmapped:a"), Began: scope.Began})
	}},
	{"changes/own-candidates", func(e *env) {
		p := Plan()
		scope := changes.Scope{Key: p.Target, Began: time.Now()}
		found := func() []changes.Candidate {
			e.t.Helper()
			got, err := e.led.Candidates(as(e.t, "acme"), scope)
			if err != nil {
				e.fail("Candidates = %v", err)
			}
			return got.List
		}
		c := e.approved("acme", p)
		if got := found(); len(got) != 0 {
			e.fail("a change that wrote nothing yet is a candidate: %+v", got)
		}
		e.report("acme", e.dispatch("acme", c.ID, p), changes.Outcome{Result: changes.ResultRefused, Reason: "not now"})
		if got := found(); len(got) != 0 {
			e.fail("a change that was refused before it wrote is a candidate: %+v", got)
		}
		e.site.Approve(e.t, "acme", c.ID)
		e.report("acme", e.dispatch("acme", c.ID, p), applied)
		got := found()
		if len(got) != 1 || got[0].ID != c.ID || got[0].Match != changes.MatchKey || got[0].Actor != changes.Platform || got[0].Start.IsZero() || !slices.Equal(got[0].Targets, []entity.Ref{p.Target}) {
			e.fail("the candidates are %+v, want the change %s of this platform", got, c.ID)
		}
	}},
	{"changes/landed", func(e *env) {
		web, ns := ref("workload:prod/shop/Deployment/cart"), ref("namespace:prod/shop")
		now := time.Now().Truncate(time.Second)
		for app, x := range map[string]struct {
			tenant string
			before time.Duration
			on     []entity.Ref
		}{
			"first": {"acme", 3 * time.Hour, []entity.Ref{web}}, "second": {"acme", 2 * time.Hour, []entity.Ref{ns, web}}, "third": {"acme", time.Hour, []entity.Ref{ns}},
			"elsewhere": {"acme", time.Hour, []entity.Ref{ref("workload:prod/pay/Deployment/web")}}, "foreign": {"globex", time.Hour, []entity.Ref{ns}},
		} {
			e.site.Land(e.t, x.tenant, Landed{App: app, Revision: "r-1", Start: now.Add(-x.before), Targets: x.on})
		}
		p := Plan()
		c := e.approved("acme", p)
		on := func(what string, w changes.Window, more bool, want ...string) changes.Landed {
			e.t.Helper()
			got, err := e.led.Landed(as(e.t, "acme"), w)
			var list []string
			for _, c := range got.List {
				app, _, _ := strings.Cut(c.Summary, " ")
				list = append(list, app)
			}
			if err != nil || !slices.Equal(list, want) || got.More != more {
				e.fail("what landed %s is %q, more: %v, %v; want %q, more: %v", what, list, got.More, err, want, more)
			}
			return got
		}
		all := changes.Window{On: ns, From: now.Add(-24 * time.Hour), To: now, Limit: 10}
		got := on("in the namespace", all, false, "third", "second", "first")
		for _, c := range got.List {
			if !changeID.MatchString(c.ID) || c.Match != "" || c.Source == "" || c.Start.IsZero() || len(c.Targets) == 0 {
				e.fail("a change of the window is %+v", c)
			}
			if told, err := e.led.Told(as(e.t, "acme"), c.ID); err != nil || !reflect.DeepEqual(told, c) {
				e.fail("the change %+v is told as %+v, %v", c, told, err)
			}
			if _, err := e.led.Told(as(e.t, "globex"), c.ID); !errors.Is(err, changes.ErrUnknown) {
				e.fail("Told of a change of another tenant = %v, want changes.ErrUnknown", err)
			}
		}
		few := all
		few.Limit = 2
		on("by a limit", few, true, "third", "second")
		few.Limit = 3
		on("by a limit that it meets", few, false, "third", "second", "first")
		at := changes.Window{On: ns, From: now.Add(-2 * time.Hour), To: now.Add(-2 * time.Hour), Limit: 10}
		on("at one moment", at, false, "second")
		on("on the workload", changes.Window{On: web, From: all.From, To: now, Limit: 10}, false, "second", "first")
		own := changes.Window{On: p.Target, From: now.Add(-24 * time.Hour), To: time.Now().Add(time.Hour), Limit: 10}
		if got, err := e.led.Landed(as(e.t, "acme"), own); err != nil || len(got.List) != 0 {
			e.fail("a change that wrote nothing yet landed: %+v, %v", got, err)
		}
		e.report("acme", e.dispatch("acme", c.ID, p), applied)
		if got, err := e.led.Landed(as(e.t, "acme"), own); err != nil || len(got.List) != 1 || got.List[0].ID != c.ID || got.List[0].Actor != changes.Platform {
			e.fail("the change %s of this platform landed as %+v, %v", c.ID, got, err)
		}
		if _, err := e.led.Told(as(e.t, "acme"), c.ID); !errors.Is(err, changes.ErrUnknown) {
			e.fail("Told of a change of this platform = %v, want changes.ErrUnknown", err)
		}
		for what, w := range map[string]changes.Window{"nothing": {From: now, To: now, Limit: 1}, "a window that ends before it begins": {On: ns, From: now, To: now.Add(-1), Limit: 1},
			"no start": {On: ns, To: now, Limit: 1}, "no limit": {On: ns, From: now, To: now}, "a limit that is too high": {On: ns, From: now, To: now, Limit: changes.MaxLanded + 1}} {
			if got, err := e.led.Landed(as(e.t, "acme"), w); !errors.Is(err, changes.ErrWindow) {
				e.fail("Landed of %s = %+v, %v; want changes.ErrWindow", what, got, err)
			}
		}
	}},
	{"changes/ended", func(e *env) {
		c := e.approved("acme", Plan())
		ctx, cancel := context.WithCancel(as(e.t, "acme"))
		cancel()
		if t, err := e.led.Dispatch(ctx, c.ID, Plan()); t != "" || !errors.Is(err, context.Canceled) || e.get("acme", c.ID).State != changes.Approved {
			e.fail("Dispatch under an ended context = %v; want context.Canceled and the change as it was", err)
		}
		// A caller that leaves while a listener thinks is no denial.
		ctx, cancel = context.WithCancel(as(e.t, "acme"))
		defer cancel()
		e.listens(e.root.Context(), func(in context.Context, _ changes.GateRequest) (changes.Ruling, error) {
			cancel()
			<-in.Done()
			return changes.Allow, nil
		})
		if t, err := e.led.Dispatch(ctx, c.ID, Plan()); t != "" || !errors.Is(err, context.Canceled) || e.get("acme", c.ID).State != changes.Approved {
			e.fail("Dispatch whose context ends at the gate = %v, and the change is %s; want context.Canceled and the change as it was", err, e.get("acme", c.ID).State)
		}
	}},
	{"changes/release", func(e *env) {
		c := e.approved("acme", Plan())
		t := e.dispatch("acme", c.ID, Plan())
		deftest.Dispose(e.t, e.root, e.fiber)
		ctx := as(e.t, "acme")
		_, propose := e.led.Propose(ctx, alice, Plan())
		_, dispatch := e.led.Dispatch(ctx, c.ID, Plan())
		_, checked := e.led.Check(ctx, t)
		_, get := e.led.Get(ctx, c.ID)
		_, list := e.led.List(ctx, changes.Filter{})
		_, found := e.led.Candidates(ctx, changes.Scope{Key: Plan().Target})
		_, landed := e.led.Landed(ctx, changes.Window{On: Plan().Target, From: time.Now(), To: time.Now(), Limit: 1})
		_, told := e.led.Told(ctx, "x")
		for _, err := range []error{propose, dispatch, checked, get, list, found, landed, told, e.led.Report(ctx, t, applied), e.led.Withdraw(ctx, c.ID, "", "x")} {
			if !errors.Is(err, kernel.ErrInactive) {
				e.fail("a call after the provider was disposed = %v, want kernel.ErrInactive", err)
			}
		}
	}},
	{"changes/side-door", func(e *env) {
		if doors := deftest.SideDoors[changes.Changes](e.led); len(doors) > 0 {
			e.fail("the provided ledger has methods outside changes.Changes: %v", doors)
		}
	}},
}

// env is what one case runs on.
type env struct {
	Subject
	t    *testing.T
	id   string
	root *kernel.Root
	led  changes.Changes
}

var (
	alice   = identitiesfake.Caller("acme", "alice", true)
	applied = changes.Outcome{Result: changes.ResultApplied, Receipt: &changes.Receipt{Ref: "r-1", Detail: "3 replicas"}}
)

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) settle() {
	e.t.Helper()
	if err := e.root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
	}
}

func (e *env) active(f *kernel.Fiber, what string) {
	e.t.Helper()
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", what, st, err)
	}
}

// consume reads the ledger as a consumer of the key does.
func (e *env) consume() {
	e.t.Helper()
	_, _, e.led = deftest.Consume(e.t, e.root, changes.Key)
	e.settle()
}

func (e *env) propose(tenant string, p changes.Plan) changes.Change {
	e.t.Helper()
	c, err := e.led.Propose(as(e.t, tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err != nil {
		e.fail("Propose = %v", err)
	}
	return c
}

func (e *env) get(tenant, id string) changes.Change {
	e.t.Helper()
	c, err := e.led.Get(as(e.t, tenant), id)
	if err != nil || c.ID != id {
		e.fail("Get(%s) = %q, %v", id, c.ID, err)
	}
	return c
}

func (e *env) list(tenant string, f changes.Filter) []changes.Change {
	e.t.Helper()
	all, err := e.led.List(as(e.t, tenant), f)
	if err != nil {
		e.fail("List(%+v) = %v", f, err)
	}
	return all
}

// approved returns a change for p that has its quorum.
func (e *env) approved(tenant string, p changes.Plan) changes.Change {
	e.t.Helper()
	c := e.propose(tenant, p)
	e.site.Approve(e.t, tenant, c.ID)
	return e.get(tenant, c.ID)
}

func (e *env) dispatch(tenant, id string, fresh changes.Plan) changes.ChangeToken {
	e.t.Helper()
	t, err := e.led.Dispatch(as(e.t, tenant), id, fresh)
	if err != nil || t == "" {
		e.fail("Dispatch of an approved change = %v; want a token", err)
	}
	return t
}

func (e *env) report(tenant string, t changes.ChangeToken, o changes.Outcome) {
	e.t.Helper()
	if err := e.led.Report(as(e.t, tenant), t, o); err != nil {
		e.fail("Report of %s = %v", o.Result, err)
	}
}

// concluded returns the id of a change for p that was applied and got the verdict v.
func (e *env) concluded(tenant string, p changes.Plan, v changes.Verdict, reason string) string {
	e.t.Helper()
	c := e.approved(tenant, p)
	e.report(tenant, e.dispatch(tenant, c.ID, p), applied)
	e.site.Conclude(e.t, tenant, c.ID, v, reason)
	return c.ID
}

// rollback returns the one change that undoes id.
func (e *env) rollback(tenant, id string) changes.Change {
	e.t.Helper()
	all := e.list(tenant, changes.Filter{RollbackOf: id})
	if len(all) != 1 || all[0].Plan.RollbackOf != id {
		e.fail("a failed change that can be undone has the rollbacks %+v, want one", all)
	}
	return all[0]
}

// goesBack fails the case unless a dispatch stops before anything is applied.
func (e *env) goesBack(what, tenant, id string, fresh changes.Plan) {
	e.t.Helper()
	t, err := e.led.Dispatch(as(e.t, tenant), id, fresh)
	if t != "" || !errors.Is(err, changes.ErrReturned) {
		e.fail("Dispatch of a change %s = %v; want changes.ErrReturned and no token", what, err)
	}
	if got := e.get(tenant, id); got.State != changes.PendingApproval || got.Reason == "" || got.Verdict != "" {
		e.fail("a change %s is %s for the reason %q with the verdict %q; want it pending_approval with a reason and no verdict", what, got.State, got.Reason, got.Verdict)
	}
}

// refuses fails the case unless neither Check nor Report takes t.
func (e *env) refuses(what, tenant string, t changes.ChangeToken) {
	e.t.Helper()
	ctx := as(e.t, tenant)
	claims, err := e.led.Check(ctx, t)
	if rep := e.led.Report(ctx, t, applied); !errors.Is(err, changes.ErrToken) || !reflect.DeepEqual(claims, changes.Claims{}) || !errors.Is(rep, changes.ErrToken) {
		e.fail("with %s Check = %+v, %v and Report = %v; want changes.ErrToken twice", what, claims, err, rep)
	}
}

func (e *env) isLost(tenant, id string) {
	e.t.Helper()
	if got := e.get(tenant, id); got.State != changes.Uncertain || got.Reason != changes.ExecutorLost || got.Verdict != changes.VerdictUncertain || got.Receipt != nil {
		e.fail("a change whose call was lost is %s for the reason %q with the verdict %q; want uncertain, %s", got.State, got.Reason, got.Verdict, changes.ExecutorLost)
	}
	if all := e.list(tenant, changes.Filter{RollbackOf: id}); len(all) != 0 {
		e.fail("a lost change has the rollback %+v: nothing rolls back while nobody can tell", all)
	}
}

// listens mounts a listener of the gate under at.
func (e *env) listens(at *kernel.Context, fn func(context.Context, changes.GateRequest) (changes.Ruling, error)) {
	e.t.Helper()
	e.active(at.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/listener", Hooks: []kernel.HookUse{changes.PreDispatch.Use("policy")},
		Apply: func(c *kernel.Context, _ any) error { changes.PreDispatch.On(c, "policy", fn); return nil }}), nil), "the listener")
}
