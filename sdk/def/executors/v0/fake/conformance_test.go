// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/remediation has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		tf, tp := tenantsfake.New()
		cf, cp := changesfake.New()
		lf, lp := credentialsfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp, cp, lp)
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf, Changes: cf, Leases: lf, Run: func(t *testing.T, tenant, id string) {
			if err := f.Run(tenantsfake.As(t.Context(), tenant), id); err != nil {
				t.Logf("the job of %s for %s: %v", id, tenant, err)
			}
		}}), root
	})
}

// farm is the far end of an executor: what each workload has, and what a sandbox saw of it.
type farm struct {
	mu          sync.Mutex
	replicas    map[string]int
	restarts    map[string]int
	done        map[changes.ChangeToken]*changes.Receipt
	all, writes int
	half, blind bool
	stall       chan struct{} // while there, a request waits for its end
}

func newFarm() *farm {
	return &farm{replicas: map[string]int{}, restarts: map[string]int{}, done: map[changes.ChangeToken]*changes.Receipt{}}
}

// wait is the way to the farm.
func (f *farm) wait(ctx context.Context) error {
	f.mu.Lock()
	stall := f.stall
	f.mu.Unlock()
	if stall != nil {
		select {
		case <-stall:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

// read returns what the target has.
func (f *farm) read(ctx context.Context, target string) (replicas, restarts int, err error) {
	if err := f.wait(ctx); err != nil {
		return 0, 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.all++; f.blind {
		return 0, 0, errors.New("the farm cannot be read")
	}
	return f.replicas[target], f.restarts[target], nil
}

// write sets what the target has, where the lease is one of the farm.
func (f *farm) write(ctx context.Context, l credentials.Lease, target string, replicas, restarts int) error {
	if err := f.wait(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.all++
	if string(l.Value()) != "farm" {
		return errors.New("the farm refuses the lease")
	}
	f.writes++
	f.replicas[target], f.restarts[target] = replicas, restarts
	if f.half {
		f.half = false
		return errors.New("the farm broke")
	}
	return nil
}

// hand is an executor of the farm. Its two actions are scale, and restart, which cannot be undone.
type hand struct {
	c *kernel.Context
	f *farm
}

type state struct{ Replicas, Restarts int }

func (h hand) enter(ctx context.Context) (func(), error) {
	leave, ok := h.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func (h hand) Describe(ctx context.Context) (*executors.Spec, error) {
	leave, err := h.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	a := executors.ActionSpec{Name: "scale", Title: "Scale", Tier: 1, Params: json.RawMessage(`{"type":"object","properties":{"replicas":{"type":"integer","maximum":100}}}`),
		Targets: []changes.TargetKind{"workload"}, Effects: executors.Write, Rollback: "scale back", Deadline: time.Second, Window: time.Second}
	b := a
	b.Name, b.Title, b.Params, b.Rollback = "restart", "Restart", json.RawMessage(`{"type":"object"}`), changes.Noop
	return &executors.Spec{Actions: []executors.ActionSpec{a, b}}, nil
}

func params(p json.RawMessage) (n int, err error) {
	var in struct{ Replicas int }
	if len(p) > 0 {
		err = json.Unmarshal(p, &in)
	}
	if err != nil || in.Replicas < 0 || in.Replicas > 100 {
		return 0, executors.ErrParams
	}
	return in.Replicas, nil
}

func (h hand) Plan(ctx context.Context, r *executors.PlanRequest) (*executors.Plan, error) {
	leave, err := h.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	switch {
	case r.Action != "scale" && r.Action != "restart":
		return nil, executors.ErrAction
	case r.Target.Kind() != entity.Workload:
		return nil, executors.ErrTarget
	}
	if _, err := params(r.Params); err != nil {
		return nil, err
	}
	replicas, restarts, err := h.f.read(ctx, r.Target.String())
	if err != nil {
		return nil, err
	}
	pre, _ := json.Marshal(state{replicas, restarts})
	return &executors.Plan{Resolved: json.RawMessage(`{"uid":"u"}`), PreState: pre}, nil
}

// want returns what the target has once p is done.
func want(p changes.Plan) state {
	var s state
	_ = json.Unmarshal(p.PreState, &s)
	switch {
	case p.RollbackOf != "":
	case p.Action == "scale":
		s.Replicas, _ = params(p.Params)
	default:
		s.Restarts++
	}
	return s
}

func (h hand) Apply(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
	leave, err := h.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	h.f.mu.Lock()
	done := h.f.done[r.Token]
	h.f.mu.Unlock()
	if done != nil {
		return done, nil
	}
	l, err := r.Lease(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", executors.ErrRefused, err)
	}
	s := want(r.Plan)
	if err := h.f.write(ctx, l, r.Plan.Target.String(), s.Replicas, s.Restarts); err != nil {
		return nil, err
	}
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	h.f.done[r.Token] = &changes.Receipt{Ref: fmt.Sprint(h.f.writes)}
	return h.f.done[r.Token], nil
}

func (h hand) Rollback(ctx context.Context, r *executors.RollbackRequest) (*changes.Receipt, error) {
	if r.Plan.Action == "restart" {
		leave, err := h.enter(ctx)
		if err != nil {
			return nil, err
		}
		leave()
		return &changes.Receipt{Detail: "nothing to undo"}, nil
	}
	return h.Apply(ctx, (*executors.ApplyRequest)(r))
}

func (h hand) Verify(ctx context.Context, r *executors.ReadbackRequest) (*executors.Readback, error) {
	leave, err := h.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	replicas, restarts, err := h.f.read(ctx, r.Plan.Target.String())
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return &executors.Readback{State: executors.Unreadable}, nil
	case want(r.Plan) == state{replicas, restarts}:
		return &executors.Readback{State: executors.Applied}, nil
	}
	return &executors.Readback{State: executors.NotApplied}, nil
}

func (f *farm) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/farm", Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error { return executors.Key.Of(c).Register(c, "farm", hand{c, f}) }})
}

func target(t *testing.T, name string) entity.Ref {
	r, err := entity.New(entity.Workload, "prod", "shop", "Deployment", name)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// An executor passes the obligations half under the fake, with its world and without.
func TestObligations(t *testing.T) {
	for _, name := range []string{"world", "none"} {
		t.Run(name, func(t *testing.T) {
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				root, f := kerneltest.New(t), newFarm()
				fiber := root.Plugin(f.plugin(), nil)
				if name == "none" {
					return conformance.Contribution(fiber), root
				}
				return conformance.Contribution(fiber, conformance.World{
					Requests: []executors.PlanRequest{{Action: "scale", Target: target(t, "web"), Params: json.RawMessage(`{"replicas":3}`)}, {Action: "restart", Target: target(t, "db")}},
					Unfit:    []executors.PlanRequest{{Action: "scale", Target: target(t, "web"), Params: json.RawMessage(`{"replicas":300}`)}},
					Traffic:  func() (int, int) { f.mu.Lock(); defer f.mu.Unlock(); return f.all, f.writes },
					Break:    func() { f.mu.Lock(); defer f.mu.Unlock(); f.half = true },
					Blind:    func(on bool) { f.mu.Lock(); defer f.mu.Unlock(); f.blind = on },
					Stall: func() func() {
						f.mu.Lock()
						defer f.mu.Unlock()
						stall := make(chan struct{})
						f.stall = stall
						return func() { f.mu.Lock(); defer f.mu.Unlock(); close(stall); f.stall = nil }
					},
					Lease: func(c changes.Claims) credentials.Lease { return credentials.Bare([]byte("farm"), c.Expires) },
				}), root
			})
		})
	}
}

// Alone on a root the fake plans and reads back, and with a ledger and leases a test of it reads
// what was applied.
func TestRecords(t *testing.T) {
	f, p := fake.New()
	root, far := kerneltest.New(t), newFarm()
	kerneltest.Mount(root, p, far.plugin())
	_, _, reg := deftest.Consume(t, root, executors.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	plan, err := reg.Plan(ctx, &executors.PlanRequest{Executor: "farm", Action: "restart", Target: target(t, "web")})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Run(ctx, "change-1"); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Run with no ledger = %v", err)
	}
	if err := f.Drive(ctx); err != nil {
		t.Error(err)
	}
	cf, cp := changesfake.New()
	_, lp := credentialsfake.New()
	_, mp := credentialsfake.NewMechanism()
	kerneltest.Mount(root, cp, lp, mp)
	_, _, led := deftest.Consume(t, root, changes.Key)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := led.Propose(ctx, identitiesfake.Caller("acme", "alice", true), plan)
	if err == nil {
		err = errors.Join(cf.Approve("acme", c.ID), f.Run(ctx, c.ID))
	}
	// The farm takes no lease but its own, so the change failed.
	if got := f.Written(); err != nil || len(got) != 1 || got[0].Tenant != "acme" || got[0].ChangeID != c.ID || got[0].Outcome.Result != changes.ResultFailed || !strings.Contains(got[0].Outcome.Reason, "refuses the lease") {
		t.Errorf("Written = %+v, %v", got, err)
	}
}
