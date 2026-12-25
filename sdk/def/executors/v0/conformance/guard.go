// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// short is the deadline of an action that a case has overrun, and lostBound how long after it a
// dispatcher may take to give the call up.
const (
	short     = 100 * time.Millisecond
	lostBound = 30 * time.Second
)

// tool is an executor of two actions, scale, which can be undone, and restart, which cannot. It
// keeps what it is called with.
type tool struct {
	deadline time.Duration // of its actions, a minute for 0
	spec     func() (*executors.Spec, error)
	plan     func(context.Context, *executors.PlanRequest) (*executors.Plan, error)
	apply    func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error)
	verify   func(context.Context, *executors.ReadbackRequest) (*executors.Readback, error)

	mu    sync.Mutex
	calls []string // the method, the tenant and what it is about
}

func (x *tool) say(ctx context.Context, what string, a ...any) {
	h, _ := tenants.FromContext(ctx)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.calls = append(x.calls, strings.TrimSpace(fmt.Sprintln(append([]any{what, h.Tenant()}, a...)...)))
}

// said returns the calls of the methods so far.
func (x *tool) said(methods ...string) (out []string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, c := range x.calls {
		if m, _, _ := strings.Cut(c, " "); slices.Contains(methods, m) {
			out = append(out, c)
		}
	}
	return out
}

func (x *tool) Describe(context.Context) (*executors.Spec, error) {
	if x.spec != nil {
		return x.spec()
	}
	deadline := x.deadline
	if deadline == 0 {
		deadline = time.Minute
	}
	a := executors.ActionSpec{Name: "scale", Title: "Scale", Tier: 1, Params: schema, Targets: []changes.TargetKind{"workload"}, Effects: executors.Write, Rollback: "scale back", Deadline: deadline, Window: time.Minute}
	b := a
	b.Name, b.Title, b.Tier, b.Rollback, b.Targets = "restart", "Restart", 2, changes.Noop, []changes.TargetKind{"workload", "host:agent"}
	return &executors.Spec{Actions: []executors.ActionSpec{a, b}}, nil
}

func (x *tool) Plan(ctx context.Context, r *executors.PlanRequest) (*executors.Plan, error) {
	x.say(ctx, "Plan", r.Action, r.Target, string(r.Params))
	if x.plan != nil {
		return x.plan(ctx, r)
	}
	return &executors.Plan{Resolved: json.RawMessage(`{"uid":"u-1"}`), PreState: json.RawMessage(`{"replicas":2}`), Blast: []entity.Ref{credentialsfake.Target("service")}}, nil
}

func (x *tool) Apply(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
	x.say(ctx, "Apply", r.ChangeID)
	if x.apply != nil {
		return x.apply(ctx, r)
	}
	return &changes.Receipt{Ref: "r-1"}, nil
}

func (x *tool) Rollback(ctx context.Context, r *executors.RollbackRequest) (*changes.Receipt, error) {
	x.say(ctx, "Rollback", r.ChangeID, r.Plan.RollbackOf, string(r.Plan.PreState))
	if _, err := r.Lease(ctx); err != nil {
		return nil, err
	}
	return &changes.Receipt{Ref: "r-2"}, nil
}

func (x *tool) Verify(ctx context.Context, r *executors.ReadbackRequest) (*executors.Readback, error) {
	x.say(ctx, "Verify", r.Plan.Action, r.Plan.Target)
	if x.verify != nil {
		return x.verify(ctx, r)
	}
	return &executors.Readback{State: executors.Applied, Detail: "3 replicas"}, nil
}

func files(name string, x executors.Executor) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/executor-" + name, Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error { return executors.Key.Of(c).Register(c, name, x) }})
}

func scale(name string) *executors.PlanRequest {
	return &executors.PlanRequest{Executor: name, Action: "scale", Target: credentialsfake.Target("workload"), Params: json.RawMessage(`{"replicas":3}`)}
}

func guards() []check {
	out := []check{
		{"executors/guard-register", func(e *env) {
			f, g := e.adds("a", &tool{}), e.adds("b", &tool{})
			la, _ := f.Effects(e.t.Context())
			lb, _ := g.Effects(e.t.Context())
			if !slices.Contains(la, executors.Label("a")) || slices.Contains(la, executors.Label("b")) || !slices.Contains(lb, executors.Label("b")) {
				e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
			}
			for _, c := range []struct {
				name string
				x    executors.Executor
				want error
			}{{"", &tool{}, tenants.ErrName}, {"a", &tool{}, tenants.ErrName}, {"none", nil, executors.ErrExecutor}} {
				if err := e.root.Plugin(files(c.name, c.x), nil).Await(e.t.Context()); !errors.Is(err, c.want) {
					e.fail("Register(%q) = %v, want %v", c.name, err, c.want)
				}
			}
			if got := e.names(); !slices.Equal(got, []string{"a", "b"}) {
				e.fail("after refused registrations Inventory = %v, want a and b", got)
			}
		}},
		{"executors/guard-catalogue", func(e *env) {
			e.adds("b", &tool{})
			e.adds("a", &tool{})
			e.adds("sick", &tool{spec: func() (*executors.Spec, error) { return nil, deftest.ErrFar }})
			e.adds("loose", &tool{spec: func() (*executors.Spec, error) {
				s, _ := (&tool{}).Describe(nil)
				s.Actions[1].Effects = ""
				return s, nil
			}})
			all, err := e.reg.Catalogue(e.as("acme"))
			var got []string
			for _, a := range all {
				got = append(got, a.Executor+"/"+a.Name)
			}
			if want := []string{"a/scale", "a/restart", "b/scale", "b/restart"}; !slices.Equal(got, want) || !errors.Is(err, deftest.ErrFar) || !errors.Is(err, executors.ErrSpec) {
				e.fail("Catalogue = %v, %v; want %v, and the errors of an executor that does not answer and of one that declares no effect", got, err, want)
			}
		}},
		{"executors/guard-plan", func(e *env) {
			x := &tool{}
			e.adds("a", x)
			req := scale("a")
			p, err := e.reg.Plan(e.as("acme"), req)
			if err != nil || p.Check() != nil || p.Executor != "a" || p.Action != "scale" || p.Target != req.Target || string(p.Params) != string(req.Params) || p.Tier != 1 || p.Rollback != "scale back" ||
				string(p.Resolved) != `{"uid":"u-1"}` || string(p.PreState) != `{"replicas":2}` || len(p.Blast) != 1 || p.RollbackOf != "" {
				e.fail("Plan = %+v, %v; want what the executor found, with the tier and the rollback of its catalogue", p, err)
			}
			if got, want := x.said("Plan", "Apply", "Rollback"), []string{"Plan acme scale workload:prod/shop/Deployment/web " + string(req.Params)}; !slices.Equal(got, want) {
				e.fail("the executor was called as %q, want %q", got, want)
			}
			e.leases(0)
		}},
		{"executors/guard-plan-refused", func(e *env) {
			x := &tool{}
			e.adds("a", x)
			storm, _ := entity.Parse("storm:x")
			for _, c := range []struct {
				what string
				do   func(*executors.PlanRequest)
				want error
			}{
				{"on a key-only target", func(r *executors.PlanRequest) { r.Target = storm }, executors.ErrTarget},
				{"on no target", func(r *executors.PlanRequest) { r.Target = entity.Ref{} }, executors.ErrTarget},
				{"on a kind that the action does not declare", func(r *executors.PlanRequest) { r.Target = credentialsfake.Target("host:agent") }, executors.ErrTarget},
				{"on a host of another form", func(r *executors.PlanRequest) { r.Action, r.Target = "restart", credentialsfake.Target("host:ext") }, executors.ErrTarget},
				{"of no action of the catalogue", func(r *executors.PlanRequest) { r.Action = "drain" }, executors.ErrAction},
				{"of an executor that is none", func(r *executors.PlanRequest) { r.Executor = "b" }, tenants.ErrUnknown},
			} {
				req := scale("a")
				c.do(req)
				if p, err := e.reg.Plan(e.as("acme"), req); !errors.Is(err, c.want) || p.Executor != "" {
					e.fail("Plan %s = %+v, %v; want %v", c.what, p, err, c.want)
				}
			}
			if _, err := e.reg.Plan(e.t.Context(), scale("a")); !errors.Is(err, tenants.ErrNoTenant) {
				e.fail("Plan under no handle = %v, want tenants.ErrNoTenant", err)
			}
			if got := x.said("Plan"); len(got) != 0 {
				e.fail("the executor was asked to plan %q", got)
			}
		}},
		{"executors/guard-plan-invalid", func(e *env) {
			storm, _ := entity.Parse("storm:x")
			for what, p := range map[string]*executors.Plan{"none": nil, "with a key-only entity in its blast radius": {Blast: []entity.Ref{storm}}, "that is no JSON": {Resolved: json.RawMessage(`{`)}} {
				f := e.adds("a", &tool{plan: func(context.Context, *executors.PlanRequest) (*executors.Plan, error) { return p, nil }})
				if got, err := e.reg.Plan(e.as("acme"), scale("a")); !errors.Is(err, executors.ErrSpec) || got.Executor != "" {
					e.fail("Plan through an executor that gives a plan %s = %+v, %v; want executors.ErrSpec", what, got, err)
				}
				deftest.Dispose(e.t, e.root, f)
			}
		}},
		{"executors/guard-answers", func(e *env) {
			// A request that does not fit says nothing against the row.
			var fits atomic.Bool
			e.adds("a", &tool{plan: func(context.Context, *executors.PlanRequest) (*executors.Plan, error) {
				if fits.Load() {
					return &executors.Plan{}, nil
				}
				return nil, executors.ErrParams
			}})
			for i := range 64 {
				if _, err := e.reg.Plan(e.as("acme"), scale("a")); !errors.Is(err, executors.ErrParams) {
					e.fail("Plan %d whose parameters do not fit = %v, want executors.ErrParams", i+1, err)
				}
			}
			fits.Store(true)
			if _, err := e.reg.Plan(e.as("acme"), scale("a")); err != nil {
				e.fail("after 64 requests that did not fit a good one = %v", err)
			}
		}},
		{"executors/guard-apply", func(e *env) {
			var seen atomic.Value
			plans := 0
			x := &tool{apply: func(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
				claims, err := e.ledger.Check(ctx, r.Token)
				l, lerr := r.Lease(ctx)
				again, _ := r.Lease(ctx)
				seen.Store(fmt.Sprintf("%v %v %v %v %v %v %s", err, lerr, claims.ChangeID == r.ChangeID, claims.Digest == r.Plan.Digest(), e.keys.Admits(l), string(again.Value()) == string(l.Value()), r.Plan.PreState))
				return &changes.Receipt{Ref: "r-7", Detail: "done"}, nil
			}}
			x.plan = func(context.Context, *executors.PlanRequest) (*executors.Plan, error) {
				plans++
				return &executors.Plan{PreState: json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, plans))}, nil
			}
			e.adds("a", x)
			id := e.approved("acme", scale("a"))
			e.site.Run(e.t, "acme", id)
			if want := `<nil> <nil> true true true true {"replicas":2}`; seen.Load() != want {
				e.fail("in Apply the token, the lease and the plan are %q, want %q", seen.Load(), want)
			}
			c := e.get("acme", id)
			if c.Receipt == nil || c.Receipt.Ref != "r-7" || string(c.Plan.PreState) != `{"replicas":2}` {
				e.fail("after Apply the change is %+v; want it applied, with the receipt and the pre-state of the second plan", c)
			}
			e.ended()
			e.site.Run(e.t, "acme", id) // the event comes again
			if got := x.said("Apply", "Rollback"); !slices.Equal(got, []string{"Apply acme " + id}) {
				e.fail("the executor was called as %q, want one Apply", got)
			}
			e.leases(1)
		}},
		{"executors/guard-unapproved", func(e *env) {
			x := &tool{}
			e.adds("a", x)
			waits, denied, voided := e.proposed("acme", scale("a")), e.proposed("acme", scale("a")), e.approved("acme", scale("a"))
			if err := errors.Join(e.site.Changes.Deny("acme", denied), e.site.Changes.Revoke("acme", voided)); err != nil {
				e.fail("the ledger: %v", err)
			}
			for _, id := range []string{waits, denied, voided} {
				e.site.Run(e.t, "acme", id)
				if s := e.get("acme", id).State; s != changes.PendingApproval && s != changes.Denied {
					e.fail("a change with no quorum is %s after the job", s)
				}
			}
			e.untouched(x)
		}},
		{"executors/guard-digest", func(e *env) {
			var uid atomic.Value
			uid.Store("u-1")
			x := &tool{plan: func(context.Context, *executors.PlanRequest) (*executors.Plan, error) {
				return &executors.Plan{Resolved: json.RawMessage(fmt.Sprintf(`{"uid":%q}`, uid.Load()))}, nil
			}}
			e.adds("a", x)
			id := e.approved("acme", scale("a"))
			uid.Store("u-2")
			e.site.Run(e.t, "acme", id)
			if c := e.get("acme", id); c.State != changes.PendingApproval || !strings.Contains(string(c.Plan.Resolved), "u-2") {
				e.fail("a change whose target is another object by now is %s for the plan %s; want pending_approval for the new one", c.State, c.Plan.Resolved)
			}
			e.untouched(x)
		}},
		{"executors/guard-token", func(e *env) {
			x := &tool{}
			e.adds("a", x)
			other := changes.ChangeToken("")
			for _, c := range []struct {
				what string
				with func(changes.ChangeToken) changes.ChangeToken
				want changes.State // "" for any but one in which it is applied
			}{
				{"a forged token", func(t changes.ChangeToken) changes.ChangeToken { return t + "x" }, ""},
				{"no token", func(changes.ChangeToken) changes.ChangeToken { return "" }, ""},
				{"an expired token", func(t changes.ChangeToken) changes.ChangeToken { e.site.Changes.Expire(); return t }, changes.PendingApproval},
				{"the token of a change with another digest", func(changes.ChangeToken) changes.ChangeToken { return other }, ""},
			} {
				req := scale("a")
				req.Params = json.RawMessage(`{"replicas":300}`)
				second := e.approved("acme", req)
				plan := e.get("acme", second).Plan
				var err error
				if other, err = e.ledger.Dispatch(e.as("acme"), second, plan); err != nil {
					e.fail("Dispatch = %v", err)
				}
				id := e.approved("acme", scale("a"))
				e.site.Changes.Tamper(c.with)
				e.site.Run(e.t, "acme", id)
				e.site.Changes.Tamper(nil)
				if got := e.get("acme", id); got.Receipt != nil || c.want != "" && got.State != c.want {
					e.fail("with %s the change is %s, want %q", c.what, got.State, c.want)
				}
			}
			// A token that the ledger takes for something else than this plan of this change.
			for what, with := range map[string]func(*changes.Claims){
				"digest": func(c *changes.Claims) { c.Digest[0]++ }, "change": func(c *changes.Claims) { c.ChangeID += "0" }, "action": func(c *changes.Claims) { c.Action = "restart" },
				"target": func(c *changes.Claims) { c.Target = credentialsfake.Target("cluster") }, "call": func(c *changes.Claims) { c.Rollback = true },
			} {
				id := e.approved("acme", scale("a"))
				e.site.Changes.Misread(func(c changes.Claims) changes.Claims { with(&c); return c })
				e.site.Run(e.t, "acme", id)
				e.site.Changes.Misread(nil)
				if got := e.get("acme", id); got.State != changes.PendingApproval {
					e.fail("with a token for another %s the change is %s, want pending_approval", what, got.State)
				}
			}
			e.untouched(x)
		}},
		{"executors/guard-outcomes", func(e *env) {
			for i, c := range []struct {
				what    string
				apply   func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error)
				want    changes.State
				reason  string
				verdict changes.Verdict
			}{
				{"that is refused", func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) {
					return nil, fmt.Errorf("%w: a conflict", executors.ErrRefused)
				}, changes.PendingApproval, "conflict", ""},
				{"that fails", func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) { return nil, deftest.ErrFar }, changes.Failed, deftest.ErrFar.Error(), ""},
				{"that outruns its deadline", // the case with the index 2, which has a short one
					func(ctx context.Context, _ *executors.ApplyRequest) (*changes.Receipt, error) {
						<-ctx.Done()
						return nil, ctx.Err()
					},
					changes.Uncertain, changes.ExecutorLost, changes.VerdictUncertain},
				{"that panics", func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) { panic("conformance") }, changes.Uncertain, changes.ExecutorLost, changes.VerdictUncertain},
				{"that gives no receipt", func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) { return nil, nil }, changes.Uncertain, changes.ExecutorLost, changes.VerdictUncertain},
			} {
				name := fmt.Sprint("x", i) // of its own row, so that no breaker is open
				x := &tool{apply: c.apply}
				if i == 2 {
					x.deadline = short
				}
				e.adds(name, x)
				id := e.approved("acme", scale(name))
				e.site.Run(e.t, "acme", id)
				if got := e.get("acme", id); got.State != c.want || !strings.Contains(got.Reason, c.reason) || got.Verdict != c.verdict || got.Receipt != nil {
					e.fail("after an Apply %s the change is %s for the reason %q with the verdict %q; want %s for %q with %q", c.what, got.State, got.Reason, got.Verdict, c.want, c.reason, c.verdict)
				}
			}
		}},
		{"executors/guard-hung", func(e *env) {
			// An executor that never comes back is lost, and holds up nobody else.
			entered, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			var late atomic.Value
			x := &tool{deadline: time.Second, apply: func(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
				h, _ := tenants.FromContext(ctx)
				l, err := r.Lease(ctx)
				if err != nil || h.Tenant() == "globex" {
					return &changes.Receipt{Ref: "r"}, err
				}
				late.Store([]any{l, r.Lease})
				close(entered)
				<-release
				return &changes.Receipt{Ref: "late"}, nil
			}}
			e.adds("a", x)
			id, other := e.approved("acme", scale("a")), e.approved("globex", scale("a"))
			done := make(chan struct{})
			go func() { defer close(done); e.site.Run(e.t, "acme", id) }()
			select {
			case <-entered:
			case <-done:
				e.fail("the job ends without an Apply")
			}
			e.site.Run(e.t, "globex", other)
			if c := e.get("globex", other); c.Receipt == nil {
				e.fail("while an Apply for acme hangs the change of globex is %s for the reason %q", c.State, c.Reason)
			}
			select {
			case <-done:
			case <-time.After(lostBound):
				e.fail("the job waits for an executor that is %s past its deadline", lostBound)
			}
			if c := e.get("acme", id); c.State != changes.Uncertain || c.Reason != changes.ExecutorLost {
				e.fail("the change of a hung Apply is %s for the reason %q; want uncertain, executor_lost", c.State, c.Reason)
			}
			kept := late.Load().([]any)
			if e.keys.Admits(kept[0].(credentials.Lease)) {
				e.fail("the credential of a call that was given up is good still")
			}
			if l, err := kept[1].(func(context.Context) (credentials.Lease, error))(e.as("acme")); err == nil || l.Valid(time.Now()) {
				e.fail("a call that was given up still gets a lease")
			}
		}},
		{"executors/guard-no-lease", func(e *env) {
			x := &tool{}
			e.adds("a", x)
			e.site.Leases.Disable("", "globex")
			id := e.approved("globex", scale("a"))
			e.site.Run(e.t, "globex", id)
			if c := e.get("globex", id); c.State != changes.PendingApproval || c.Reason == "" {
				e.fail("a change with no mechanism for its target is %s for the reason %q; want pending_approval", c.State, c.Reason)
			}
			e.untouched(x) // no lease, no Apply
		}},
		{"executors/guard-rollback", func(e *env) {
			x := &tool{apply: func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) { return nil, deftest.ErrFar }}
			e.adds("a", x)
			id := e.approved("acme", scale("a"))
			e.site.Run(e.t, "acme", id)
			backs, err := e.ledger.List(e.as("acme"), changes.Filter{RollbackOf: id})
			if err != nil || len(backs) != 1 {
				e.fail("the failed change has the rollbacks %+v, %v", backs, err)
			}
			back := backs[0].ID
			e.site.Run(e.t, "acme", back)
			if got := x.said("Rollback"); len(got) != 0 {
				e.fail("a rollback runs with no approval: %q", got)
			}
			plans := len(x.said("Plan"))
			if err := e.site.Changes.Approve("acme", back); err != nil {
				e.fail("Approve = %v", err)
			}
			e.site.Run(e.t, "acme", back)
			if got, want := x.said("Rollback", "Apply"), []string{"Apply acme " + id, "Rollback acme " + back + " " + id + ` {"replicas":2}`}; !slices.Equal(got, want) || len(x.said("Plan")) != plans {
				e.fail("the executor was called as %q, want %q and no other plan", got, want)
			}
			if c := e.get("acme", back); c.Receipt == nil || c.Receipt.Ref != "r-2" {
				e.fail("the rollback is %+v; want it applied", c)
			}
			e.ended()
		}},
		{"executors/guard-verify", func(e *env) {
			var state atomic.Value
			state.Store(executors.Applied)
			x := &tool{verify: func(context.Context, *executors.ReadbackRequest) (*executors.Readback, error) {
				return &executors.Readback{State: state.Load().(executors.ReadState), Detail: "seen"}, nil
			}}
			e.adds("a", x)
			c := e.get("acme", e.approved("acme", scale("a")))
			for _, s := range []executors.ReadState{executors.Applied, executors.NotApplied, executors.Unreadable} {
				state.Store(s)
				if r, err := e.reg.Verify(e.as("acme"), c); err != nil || r != (executors.Readback{State: s, Detail: "seen"}) {
					e.fail("Verify = %+v, %v; want %s", r, err, s)
				}
			}
			state.Store(executors.ReadState("cleared"))
			if r, err := e.reg.Verify(e.as("acme"), c); !errors.Is(err, executors.ErrSpec) || r != (executors.Readback{}) {
				e.fail("Verify through an executor that gives a verdict = %+v, %v; want executors.ErrSpec", r, err)
			}
			if got := x.said("Verify"); got[0] != "Verify acme scale workload:prod/shop/Deployment/web" {
				e.fail("the executor was asked to read back %q", got[0])
			}
			c.Plan.Executor = "b"
			if _, err := e.reg.Verify(e.as("acme"), c); !errors.Is(err, tenants.ErrUnknown) {
				e.fail("Verify of a change of an executor that is none = %v, want tenants.ErrUnknown", err)
			}
			if _, err := e.reg.Verify(e.t.Context(), c); !errors.Is(err, tenants.ErrNoTenant) {
				e.fail("Verify under no handle = %v, want tenants.ErrNoTenant", err)
			}
			e.leases(0)
		}},
		{"executors/guard-disabled", func(e *env) {
			x := &tool{}
			e.adds("a", x)
			id := e.approved("globex", scale("a"))
			e.site.Tenants.Disable("", "globex")
			n := len(x.said("Plan"))
			_, plan := e.reg.Plan(e.as("globex"), scale("a"))
			_, verify := e.reg.Verify(e.as("globex"), e.get("globex", id))
			all, err := e.reg.Catalogue(e.as("globex"))
			e.site.Run(e.t, "globex", id)
			if !errors.Is(plan, tenants.ErrDisabled) || !errors.Is(verify, tenants.ErrDisabled) || len(all) != 0 || err != nil || len(x.said("Plan")) != n || len(x.said("Apply", "Verify")) != 0 {
				e.fail("for a tenant that the row is disabled for Plan = %v, Verify = %v, Catalogue = %v, %v, and the executor was called as %q", plan, verify, all, err, x.said("Plan", "Apply", "Verify")[n:])
			}
		}},
		{"executors/guard-tree", func(e *env) {
			// An executor in the tree of a tenant is of that tenant, and two trees may hold one name.
			_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
			in := map[string]*tool{"acme": {}, "globex": {}}
			for tenant, x := range in {
				h, _ := tenants.FromContext(e.as(tenant))
				tree, err := roots.Tree(h)
				if err != nil {
					e.fail("Tree(%s): %v", tenant, err)
				}
				e.active(tree.Plugin(files("own", x), nil), "the executor in the tree of "+tenant)
			}
			e.site.Run(e.t, "acme", e.approved("acme", scale("own")))
			if len(in["acme"].said("Apply")) != 1 || len(in["globex"].said("Plan", "Apply")) != 0 {
				e.fail("the change of acme reached the executors as %q and %q", in["acme"].said("Apply"), in["globex"].said("Plan", "Apply"))
			}
			if _, err := e.reg.Plan(e.as("default"), scale("own")); !errors.Is(err, tenants.ErrUnknown) {
				e.fail("Plan for a tenant that has no such executor = %v, want tenants.ErrUnknown", err)
			}
		}},
	}
	for _, c := range deftest.GuardCases {
		out = append(out, check{"executors/guard-" + c.Name, func(e *env) { c.Run(e.guarded(), e.t.Context()) }})
	}
	return append(out, []check{
		{"executors/guard-dispose", func(e *env) {
			x := &tool{}
			f := e.adds("a", x)
			id := e.approved("acme", scale("a"))
			deftest.Dispose(e.t, e.root, f)
			if _, err := e.reg.Plan(e.as("acme"), scale("a")); err == nil || len(e.names()) != 0 {
				e.fail("after the executor's fiber was disposed Plan = %v and Inventory = %v", err, e.names())
			}
			e.site.Run(e.t, "acme", id)
			if c := e.get("acme", id); c.Receipt != nil || c.State == changes.Applying || len(x.said("Apply")) != 0 {
				e.fail("the change of an executor that left is %s", c.State)
			}
			h, late, _ := deftest.Consume(e.t, e.root, executors.Key)
			deftest.Dispose(e.t, e.root, h)
			if err := e.reg.Register(late, "late", x); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
				e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
			}
		}},
		{"executors/guard-release", func(e *env) {
			e.adds("a", &tool{})
			old := e.reg
			var live *kernel.Context
			e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
			if err := e.fiber.Update(e.t.Context(), nil); err != nil {
				e.fail("restart: %v", err)
			}
			e.settle()
			e.active(e.fiber, "the restarted dispatcher")
			_, plan := old.Plan(e.as("acme"), scale("a"))
			_, verify := old.Verify(e.as("acme"), changes.Change{})
			_, all := old.Catalogue(e.as("acme"))
			for _, err := range []error{plan, verify, all, old.Register(live, "x", &tool{})} {
				if !errors.Is(err, kernel.ErrInactive) || len(old.Inventory()) != 0 {
					e.fail("a call on the first activation, with the second one ACTIVE, = %v, want kernel.ErrInactive", err)
				}
			}
			_, _, e.reg = deftest.Consume(e.t, e.root, executors.Key)
			if _, err := e.reg.Plan(e.as("acme"), scale("a")); err != nil { // the executor registered again
				e.fail("after a restart of the dispatcher Plan = %v", err)
			}
		}},
		{"executors/guard-side-door", func(e *env) {
			// A way to apply past the job of the dispatcher would be one.
			if doors := deftest.SideDoors[executors.Registry](e.reg); len(doors) > 0 {
				e.fail("the provided registry has methods outside executors.Registry: %v", doors)
			}
		}},
	}...)
}

func (e *env) adds(name string, x *tool) *kernel.Fiber {
	e.t.Helper()
	return e.mount(files(name, x))
}

func (e *env) names() (out []string) {
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

func (e *env) get(tenant, id string) changes.Change {
	e.t.Helper()
	c, err := e.ledger.Get(e.as(tenant), id)
	if err != nil {
		e.fail("Get(%s) = %v", id, err)
	}
	return c
}

// proposed returns the id of a change for what the dispatcher plans for req.
func (e *env) proposed(tenant string, req *executors.PlanRequest) string {
	e.t.Helper()
	p, err := e.reg.Plan(e.as(tenant), req)
	if err != nil {
		e.fail("Plan = %v", err)
	}
	c, err := e.ledger.Propose(e.as(tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err != nil {
		e.fail("Propose of the plan of the dispatcher = %v", err)
	}
	return c.ID
}

func (e *env) approved(tenant string, req *executors.PlanRequest) string {
	e.t.Helper()
	id := e.proposed(tenant, req)
	if err := e.site.Changes.Approve(tenant, id); err != nil {
		e.fail("Approve = %v", err)
	}
	return id
}

// leases fails the case unless want leases were given until now.
func (e *env) leases(want int) {
	e.t.Helper()
	if got := e.site.Leases.Leases(); len(got) != want {
		e.fail("%d write credentials were given, want %d: %+v", len(got), want, got)
	}
}

// ended fails the case unless each lease was ended.
func (e *env) ended() {
	e.t.Helper()
	for _, l := range e.site.Leases.Leases() {
		if !l.Ended {
			e.fail("the write credential of %s outlives its call", l.Claims.ChangeID)
		}
	}
}

func (e *env) untouched(x *tool) {
	e.t.Helper()
	if got := x.said("Apply", "Rollback"); len(got) != 0 {
		e.fail("the executor was called as %q", got)
	}
	e.leases(0)
}

// guarded is the guard cases on Plan.
func (e *env) guarded() deftest.Guarded {
	names := []string{"a", "b"}
	made := 0
	return deftest.Guarded{Fail: e.fail,
		Mount: func(do func(context.Context) error) *kernel.Fiber {
			made++
			return e.adds(names[made-1], &tool{plan: func(ctx context.Context, _ *executors.PlanRequest) (*executors.Plan, error) {
				if err := do(ctx); err != nil {
					return nil, err
				}
				return &executors.Plan{}, nil
			}})
		},
		Call: func(ctx context.Context, tenant string, second bool) error {
			name := names[0]
			if second {
				name = names[1]
			}
			_, err := e.reg.Plan(tenantsfake.As(ctx, tenant), scale(name))
			return err
		}}
}
