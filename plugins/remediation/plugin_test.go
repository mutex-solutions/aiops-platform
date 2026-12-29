// SPDX-License-Identifier: Apache-2.0

package remediation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	remediation "github.com/mutex-solutions/aiops-platform/plugins/remediation"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConfigIsChecked(t *testing.T) {
	for name, c := range map[string]struct {
		config map[string]any
		want   string // "" for a good one
	}{
		"the defaults":   {nil, ""},
		"no patience":    {map[string]any{"patience": "0s"}, "patience"},
		"a patient week": {map[string]any{"patience": "168h"}, "patience"},
		"no deadline":    {map[string]any{"guard": map[string]any{"deadline": "0s"}}, "guard"},
		"no place":       {map[string]any{"guard": map[string]any{"inFlight": int64(0)}}, "guard"},
	} {
		if _, err := remediation.Plugin.Decode(c.config); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// arm is an executor of one action, scale, that does what a test says and counts its writes.
type arm struct {
	deadline time.Duration // a minute for 0
	plan     func() error
	apply    func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error)
	writes   atomic.Int32
}

func (x *arm) Describe(context.Context) (*executors.Spec, error) {
	d := x.deadline
	if d == 0 {
		d = time.Minute
	}
	return &executors.Spec{Actions: []executors.ActionSpec{{Name: "scale", Title: "Scale", Tier: 1, Params: json.RawMessage(`{"type":"object"}`), Targets: []changes.TargetKind{"workload"},
		Effects: executors.Write, Rollback: "scale back", Deadline: d, Window: time.Minute}}}, nil
}

func (x *arm) Plan(context.Context, *executors.PlanRequest) (*executors.Plan, error) {
	if x.plan != nil {
		if err := x.plan(); err != nil {
			return nil, err
		}
	}
	return &executors.Plan{PreState: json.RawMessage(`{"replicas":2}`)}, nil
}

func (x *arm) Apply(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
	x.writes.Add(1)
	if x.apply != nil {
		return x.apply(ctx, r)
	}
	return &changes.Receipt{Ref: "r-1"}, nil
}

func (x *arm) Rollback(context.Context, *executors.RollbackRequest) (*changes.Receipt, error) {
	return &changes.Receipt{Ref: "r-2"}, nil
}

func (x *arm) Verify(context.Context, *executors.ReadbackRequest) (*executors.Readback, error) {
	return &executors.Readback{State: executors.Applied}, nil
}

// has mounts x under the name and a mechanism for its lease, and reads the registry.
func (s *site) has(name string, x executors.Executor) *kernel.Fiber {
	s.Helper()
	if s.keys == nil {
		keys, p := credentialsfake.NewMechanism()
		s.keys = keys
		kerneltest.Mount(s.root, p)
	}
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/executor-" + name, Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.reg = executors.Key.Of(c)
			return s.reg.Register(c, name, x)
		}}), nil)
	if err := errors.Join(f.Await(s.Context()), s.root.Settle(s.Context())); err != nil {
		s.Fatal(err)
	}
	return f
}

// awaits returns once an executor was called to write.
func (s *site) awaits(entered <-chan struct{}) {
	s.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		s.Fatal("the executor is not called")
	}
}

// plan is what the executor name would find for so many replicas.
func plan(name string, replicas int) changes.Plan {
	return changes.Plan{Executor: name, Action: "scale", Target: credentialsfake.Target("workload"), Params: json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, replicas)),
		PreState: json.RawMessage(`{"replicas":2}`), Tier: 1, Rollback: "scale back", Window: time.Minute}
}

// approved returns the id of an approved change for the plan.
func (s *site) approved(tenant string, p changes.Plan) string {
	s.Helper()
	c, err := s.ledger.Propose(s.as(tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err == nil {
		err = s.changes.Approve(tenant, c.ID)
	}
	if err != nil {
		s.Fatal(err)
	}
	return c.ID
}

func (s *site) get(tenant, id string) changes.Change {
	s.Helper()
	c, err := s.ledger.Get(s.as(tenant), id)
	if err != nil {
		s.Fatal(err)
	}
	return c
}

// is fails unless the change is in the state for a reason that holds why.
func (s *site) is(tenant, id string, want changes.State, why string) {
	s.Helper()
	if c := s.get(tenant, id); c.State != want || !strings.Contains(c.Reason, why) {
		s.Errorf("the change is %s for the reason %q, want %s for %q", c.State, c.Reason, want, why)
	}
}

func (s *site) records(tenant string) (out []audit.Record) {
	s.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range page.Events {
		out = append(out, e.Record)
	}
	return out
}

// An approval that is told twice, and jobs of two workers for one change, are one Apply with one
// lease. The executor that gets its token once more writes nothing: that half is in its own suite.
func TestApplyTwiceIsOneWrite(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{}
	s.has("a", x)
	id := s.approved("acme", plan("a", 3))
	for range 6 {
		s.tells("acme", id)
	}
	var all sync.WaitGroup
	for range 4 {
		all.Go(s.runDue)
	}
	all.Wait()
	s.tells("acme", id)
	s.runDue()
	if n, leases := x.writes.Load(), len(s.leases.Leases()); n != 1 || leases != 1 {
		t.Errorf("one approval made %d writes with %d leases", n, leases)
	}
	if c := s.get("acme", id); c.Receipt == nil || c.Receipt.Ref != "r-1" {
		t.Errorf("the change is %+v", c)
	}
	for _, j := range s.jobs.Held() {
		if j.State != jobsfake.Completed {
			t.Errorf("a job for the change is %s", j.State)
		}
	}
}

// An executor that never comes back costs its change and no one else's: the call is given up at its
// deadline, the change is uncertain and is not rolled back, and meanwhile the next tenant is served.
func TestAHungExecutorIsLostAndTheNextTenantStillRuns(t *testing.T) {
	s := newSite(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	s.has("a", &arm{deadline: time.Second, apply: func(ctx context.Context, _ *executors.ApplyRequest) (*changes.Receipt, error) {
		if h, _ := tenants.FromContext(ctx); h.Tenant() == "acme" {
			close(entered)
			<-release
		}
		return &changes.Receipt{Ref: "r-1"}, nil
	}})
	hung, next := s.approved("acme", plan("a", 3)), s.approved("globex", plan("a", 3))
	s.tells("acme", hung)
	done := make(chan struct{})
	go func() { defer close(done); s.runDue() }()
	s.awaits(entered)
	s.tells("globex", next)
	s.runDue()
	if c := s.get("globex", next); c.Receipt == nil {
		t.Errorf("while the executor hangs for acme the change of globex is %s for the reason %q", c.State, c.Reason)
	}
	s.is("acme", hung, changes.Applying, "")
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the job waits for an executor that hangs")
	}
	s.is("acme", hung, changes.Uncertain, changes.ExecutorLost)
	if backs, err := s.ledger.List(s.as("acme"), changes.Filter{RollbackOf: hung}); err != nil || len(backs) != 0 {
		t.Errorf("a lost call has the rollbacks %+v, %v", backs, err)
	}
	for _, l := range s.leases.Leases() {
		if !l.Ended {
			t.Errorf("the lease of %s outlives its call", l.Claims.ChangeID)
		}
	}
}

// Whoever has the key gets the five methods of executors.Registry. Neither the value nor what its
// methods return leads to an executor, so nothing but the job of the row can apply.
func TestNoPathToApplyOutsideTheJob(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{}
	s.has("a", x)
	var v any = s.reg
	if _, ok := v.(executors.Executor); ok {
		t.Error("the registry is an executor")
	}
	if _, ok := v.(interface {
		Apply(context.Context, *executors.ApplyRequest) (*changes.Receipt, error)
	}); ok {
		t.Error("the registry has an Apply")
	}
	if _, ok := v.(interface {
		Rollback(context.Context, *executors.RollbackRequest) (*changes.Receipt, error)
	}); ok {
		t.Error("the registry has a Rollback")
	}
	want := reflect.TypeFor[executors.Registry]()
	has := reflect.TypeOf(v)
	executor := reflect.TypeFor[executors.Executor]()
	for i := range has.NumMethod() {
		m := has.Method(i)
		if _, ok := want.MethodByName(m.Name); !ok {
			t.Errorf("the registry has the method %s, which the definition does not", m.Name)
		}
		for j := range m.Type.NumOut() {
			if m.Type.Out(j).Implements(executor) {
				t.Errorf("%s returns an executor", m.Name)
			}
		}
	}
	for i := range has.NumField() {
		if has.Field(i).IsExported() {
			t.Errorf("the registry shows its field %s", has.Field(i).Name)
		}
	}
	// All that it can do writes nothing and asks for no lease, on an approved change too.
	id := s.approved("acme", plan("a", 3))
	_, perr := s.reg.Plan(s.as("acme"), executors.Request(plan("a", 3)))
	_, verr := s.reg.Verify(s.as("acme"), s.get("acme", id))
	_, cerr := s.reg.Catalogue(s.as("acme"))
	if err := errors.Join(perr, verr, cerr); err != nil || x.writes.Load() != 0 || len(s.leases.Leases()) != 0 {
		t.Errorf("Plan, Verify and Catalogue = %v, with %d writes and %d leases", err, x.writes.Load(), len(s.leases.Leases()))
	}
}

// The next approval of a change is told while the job of the one before it still runs, which would
// not see it. It has a job of its own.
func TestAnApprovalThatOvertakesTheLastJobIsNotLost(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{}
	x.apply = func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) {
		if x.writes.Load() == 1 {
			return nil, fmt.Errorf("%w: a conflict", executors.ErrRefused)
		}
		return &changes.Receipt{Ref: "r-2"}, nil
	}
	s.has("a", x)
	id := s.approved("acme", plan("a", 3))
	var once sync.Once
	s.report.Store(func(report func() error) error {
		err := report()
		once.Do(func() {
			s.is("acme", id, changes.PendingApproval, "a conflict")
			if err := s.changes.Approve("acme", id); err != nil {
				t.Error(err)
			}
			s.tells("acme", id)
		})
		return err
	})
	s.tells("acme", id)
	s.runDue()
	if c := s.get("acme", id); c.Receipt == nil || c.Receipt.Ref != "r-2" {
		t.Errorf("the change that was approved again is %s for the reason %q", c.State, c.Reason)
	}
}

// A call that is refused before the executor is asked has given its place back when its job ends, so
// that the next change finds it free. With one processor nothing else runs between the two.
func TestACallThatIsNotMadeLeavesItsPlace(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	s := newSite(t, map[string]any{"guard": map[string]any{"inFlight": int64(1)}})
	s.has("a", &arm{})
	s.changes.Misread(func(c changes.Claims) changes.Claims { c.ChangeID += "0"; return c })
	for i := range 300 {
		id := s.approved("acme", plan("a", i+1))
		s.tells("acme", id)
		s.runDue()
		if c := s.get("acme", id); c.State != changes.PendingApproval {
			t.Fatalf("the change %d is %s for the reason %q, want pending_approval", i, c.State, c.Reason)
		}
	}
}

// A row with no free place, or whose breaker is open for its writes, is a matter of time: the change
// stays approved, with no token, and is applied without another vote.
func TestAWithheldRowCostsNoApproval(t *testing.T) {
	t.Run("full", func(t *testing.T) {
		s := newSite(t, map[string]any{"guard": map[string]any{"inFlight": int64(1)}})
		entered, release := make(chan struct{}, 2), make(chan struct{})
		s.has("a", &arm{apply: func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) {
			entered <- struct{}{}
			<-release
			return &changes.Receipt{}, nil
		}})
		first, second := s.approved("acme", plan("a", 1)), s.approved("acme", plan("a", 2))
		s.tells("acme", first)
		done := make(chan struct{})
		go func() { defer close(done); s.runDue() }()
		s.awaits(entered)
		s.tells("acme", second)
		s.runDue()
		s.is("acme", second, changes.Approved, "")
		close(release)
		<-done
		s.clock.skip(time.Minute)
		s.runDue()
		if c := s.get("acme", second); c.Receipt == nil {
			t.Errorf("with a free place the change is %s for the reason %q", c.State, c.Reason)
		}
	})
	t.Run("withheld", func(t *testing.T) {
		s := newSite(t, map[string]any{"guard": map[string]any{"breakAfter": int64(2), "rest": "30s"}})
		x := &arm{apply: func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) { return nil, errBroken }}
		s.has("a", x)
		ids := []string{}
		for i := range 3 {
			ids = append(ids, s.approved("acme", plan("a", i)))
			s.tells("acme", ids[i])
			s.runDue()
		}
		s.is("acme", ids[1], changes.Failed, errBroken.Error())
		s.is("acme", ids[2], changes.Approved, "")
		if n := x.writes.Load(); n != 2 {
			t.Errorf("an executor that failed twice was called %d times", n)
		}
		s.clock.skip(time.Minute)
		s.runDue()
		s.is("acme", ids[2], changes.Failed, errBroken.Error()) // the trial
	})
}

// An approved change waits for an executor that is away for as long as the row is patient. Then it
// goes back to the people who approved it, with why, and no lease was asked for. What no wait changes,
// such as a target that is gone, sends it back at once.
func TestAChangeThatCannotBeAppliedGoesBack(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{}
	f := s.has("a", x)
	id := s.approved("acme", plan("a", 3))
	if err := errors.Join(f.Dispose(t.Context()), s.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.tells("acme", id)
	s.runDue()
	s.is("acme", id, changes.Approved, "")
	s.clock.skip(10 * time.Minute)
	s.runDue()
	s.is("acme", id, changes.Approved, "")
	s.clock.skip(6 * time.Minute)
	s.runDue()
	s.is("acme", id, changes.PendingApproval, "the executor cannot do it now")

	x.plan = func() error { return fmt.Errorf("%w: it is gone", executors.ErrTarget) }
	s.has("a", x)
	id = s.approved("acme", plan("a", 4))
	s.tells("acme", id)
	s.runDue()
	s.is("acme", id, changes.PendingApproval, "it is gone")
	if n := len(s.leases.Leases()); n != 0 || x.writes.Load() != 0 {
		t.Errorf("changes that went back had %d leases and %d writes", n, x.writes.Load())
	}
	for _, j := range s.jobs.Held() {
		if j.State != jobsfake.Completed {
			t.Errorf("the job of a change that went back is %s", j.State)
		}
	}
}

// Nobody expects a write a day after the approval. A change whose job comes that late, or whose executor
// or gate is back that late, goes back to the people who approved it and is not written.
func TestAChangeThatWaitedTooLongIsNotWritten(t *testing.T) {
	for name, waits := range map[string]func(*site, string){
		"the job was held up": func(*site, string) {},
		"the executor is back": func(s *site, id string) {
			f := s.has("a", &arm{})
			if err := errors.Join(f.Dispose(t.Context()), s.root.Settle(t.Context())); err != nil {
				t.Fatal(err)
			}
			s.tells("acme", id)
			s.runDue()
		},
		"the gate can be asked again": func(s *site, id string) {
			f := s.has("a", &arm{})
			s.shut.Store(true)
			s.tells("acme", id)
			s.runDue()
			s.clock.skip(16 * time.Minute)
			s.runDue()
			s.shut.Store(false)
			s.is("acme", id, changes.Approved, "")
			if err := errors.Join(f.Dispose(t.Context()), s.root.Settle(t.Context())); err != nil {
				t.Fatal(err)
			}
		},
	} {
		s := newSite(t, nil)
		id := s.approved("acme", plan("a", 3))
		waits(s, id)
		x := &arm{}
		s.has("a", x)
		s.clock.skip(24 * time.Hour)
		s.tells("acme", id)
		s.runDue()
		s.is("acme", id, changes.PendingApproval, "it waited longer than 15m0s")
		if n := x.writes.Load(); n != 0 {
			t.Errorf("%s: a day after the approval the change had %d writes", name, n)
		}
	}
}

// The row of an executor unloads while it writes. The call gets the time that a call has where the
// dispatcher unloads, and is then lost, so the fiber is free before its drain deadline.
func TestAnExecutorThatUnloadsLosesItsCall(t *testing.T) {
	s := newSite(t, nil)
	entered := make(chan struct{}, 1)
	f := s.has("a", &arm{deadline: 20 * time.Second, apply: func(ctx context.Context, _ *executors.ApplyRequest) (*changes.Receipt, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	id := s.approved("acme", plan("a", 3))
	s.tells("acme", id)
	done := make(chan struct{})
	go func() { defer close(done); s.runDue() }()
	s.awaits(entered)
	began := time.Now()
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.Await(t.Context()); time.Since(began) > 8*time.Second {
		t.Errorf("the executor unloads in %s, %v, and the kernel of a site gives a row ten seconds", time.Since(began), err)
	}
	<-done
	s.is("acme", id, changes.Uncertain, changes.ExecutorLost)
	if l := s.leases.Leases(); len(l) != 1 || !l[0].Ended {
		t.Errorf("the leases of a lost call are %+v", l)
	}
}

// The row of an executor is gone when its call comes, or cuts it: the error is the same, and does not say
// whether anything was written. So the call is lost: nobody is asked to undo it, and it is not made again.
func TestACallThatEndsWithItsExecutorIsLost(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{apply: func(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) {
		return nil, fmt.Errorf("a after release: %w", kernel.ErrInactive)
	}}
	s.has("a", x)
	id := s.approved("acme", plan("a", 3))
	for range 2 {
		s.tells("acme", id)
		s.runDue()
	}
	s.is("acme", id, changes.Uncertain, changes.ExecutorLost)
	if backs, err := s.ledger.List(s.as("acme"), changes.Filter{RollbackOf: id}); err != nil || len(backs) != 0 || x.writes.Load() != 1 {
		t.Errorf("after %d calls the change has the rollbacks %+v, %v", x.writes.Load(), backs, err)
	}
}

// The ledger does not answer for a while after a write. The receipt is not lost, and nothing is
// written again.
func TestAReportIsTriedAgain(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{}
	s.has("a", x)
	id := s.approved("acme", plan("a", 3))
	tries := 0
	s.report.Store(func(report func() error) error {
		if tries++; tries < 4 {
			return errBroken
		}
		return report()
	})
	s.tells("acme", id)
	s.runDue()
	if c := s.get("acme", id); c.Receipt == nil || tries != 4 || x.writes.Load() != 1 {
		t.Errorf("after %d reports and %d writes the change is %s", tries, x.writes.Load(), c.State)
	}
}

// The row restarts in the middle of two calls. The one that ends soon is reported as it ended, and the
// other is cut and lost: neither change stays applying, and the next activation applies nothing twice.
func TestARestartLeavesNoChangeApplying(t *testing.T) {
	s := newSite(t, nil)
	entered := make(chan struct{}, 2)
	x := &arm{}
	x.apply = func(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
		entered <- struct{}{}
		if strings.Contains(string(r.Plan.Params), "1") {
			time.Sleep(time.Second)
			return &changes.Receipt{Ref: "in time"}, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s.has("a", x)
	quick, slow := s.approved("acme", plan("a", 1)), s.approved("acme", plan("a", 2))
	var all sync.WaitGroup
	for _, id := range []string{quick, slow} {
		s.tells("acme", id)
		all.Go(s.runDue)
		s.awaits(entered)
	}
	began := time.Now()
	if err := s.fiber.Update(t.Context(), map[string]any{"patience": "1m"}); err != nil {
		t.Fatal(err)
	}
	all.Wait()
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("the row unloads in %s, and the kernel of a site gives a row ten seconds", took)
	}
	if c := s.get("acme", quick); c.Receipt == nil || c.Receipt.Ref != "in time" {
		t.Errorf("the call that ended in time leaves the change %s for the reason %q", c.State, c.Reason)
	}
	s.is("acme", slow, changes.Uncertain, changes.ExecutorLost)
	if err := errors.Join(s.fiber.Await(t.Context()), s.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.runDue()
	if n := x.writes.Load(); n != 2 {
		t.Errorf("two changes had %d writes", n)
	}
	for _, l := range s.leases.Leases() {
		if !l.Ended {
			t.Errorf("the lease of %s outlives its call", l.Claims.ChangeID)
		}
	}
}

// Each call is in the chain before it is made: which executor, of which row, with which plan. With no
// record there is no call. The record holds no token, no credential and no parameter.
func TestNoRecordNoCall(t *testing.T) {
	s := newSite(t, nil)
	gauge, mp := metricsfake.New()
	kerneltest.Mount(s.root, mp)
	var secrets []string
	x := &arm{apply: func(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
		l, err := r.Lease(ctx)
		secrets = append(secrets, string(r.Token), string(l.Value()), "replicas")
		if n := len(s.records("acme")); n != 1 {
			t.Errorf("in the call the chain has %d records", n)
		}
		return nil, errors.Join(err, errBroken)
	}}
	s.has("a", x)
	s.mute.Store(true)
	id := s.approved("acme", plan("a", 3))
	s.tells("acme", id)
	s.runDue()
	s.is("acme", id, changes.PendingApproval, "the call cannot be put on record")
	if l := s.leases.Leases(); x.writes.Load() != 0 || len(l) != 1 || !l[0].Ended {
		t.Errorf("with no chain there were %d writes and the leases %+v", x.writes.Load(), l)
	}
	s.mute.Store(false)
	if err := s.changes.Approve("acme", id); err != nil {
		t.Fatal(err)
	}
	s.tells("acme", id)
	s.runDue()
	back := s.changes.Changes("acme")[1].ID
	if err := s.changes.Approve("acme", back); err != nil {
		t.Fatal(err)
	}
	s.tells("acme", back)
	s.runDue()
	got := s.records("acme")
	digests := [][32]byte{s.get("acme", id).Plan.Digest(), s.get("acme", back).Plan.Digest()}
	for i, call := range []string{"apply", "rollback"} {
		want := audit.Record{Action: "executor.called", Object: []string{id, back}[i], Detail: map[string]string{"call": call, "executor": "a", "row": "a", "action": "scale", "digest": fmt.Sprintf("%x", digests[i])}}
		if len(got) != 2 || !reflect.DeepEqual(got[i], want) {
			t.Fatalf("the chain holds %+v, want %+v at %d", got, want, i)
		}
	}
	for _, x := range secrets {
		if strings.Contains(fmt.Sprint(got), x) {
			t.Error("the chain holds a token, a credential or a parameter")
		}
	}
	results := map[string]uint64{}
	for _, series := range gauge.Series() {
		if series.Name == "aiops_change_apply_seconds" {
			results[series.Labels[len(series.Labels)-1].Value] = series.Count
		}
	}
	if results["failed"] != 1 || results["applied"] != 1 || len(results) != 2 {
		t.Errorf("the calls are counted as %v", results)
	}
}

// A lease that is good for another change, or that the ledger never gave a token for, is not to be had
// through the request of a call: its accessor gives the one lease of the call, and none after it.
func TestTheLeaseEndsWithTheCall(t *testing.T) {
	s := newSite(t, nil)
	var kept func(context.Context) (credentials.Lease, error)
	var in credentials.Lease
	s.has("a", &arm{apply: func(ctx context.Context, r *executors.ApplyRequest) (*changes.Receipt, error) {
		kept = r.Lease
		in, _ = r.Lease(ctx)
		if !s.keys.Admits(in) {
			t.Error("the lease of the call is not good in it")
		}
		return &changes.Receipt{}, nil
	}})
	id := s.approved("acme", plan("a", 3))
	s.tells("acme", id)
	s.runDue()
	if kept == nil {
		t.Fatal("the executor is not called")
	}
	if l, err := kept(t.Context()); !errors.Is(err, executors.ErrRefused) || l.Valid(time.Now()) || s.keys.Admits(in) {
		t.Errorf("after the call its accessor gives %v, %v, and the credential is good: %v", l, err, s.keys.Admits(in))
	}
	if held := s.jobs.Held(); slices.ContainsFunc(held, func(j jobsfake.Held) bool { return strings.Contains(string(j.Job.Payload), "token") }) {
		t.Errorf("a job holds a token: %+v", held)
	}
}

// The record of a call may wait for long, behind the other writers of the chain. A call whose token and
// lease have ended by then is not made, and the change goes back with nothing written.
func TestACallWhoseLeaseEndedBehindItsRecordIsNotMade(t *testing.T) {
	s := newSite(t, nil)
	x := &arm{}
	s.has("a", x)
	s.held.Store(func() { s.clock.skip(time.Hour) })
	id := s.approved("acme", plan("a", 3))
	s.tells("acme", id)
	s.runDue()
	if n := x.writes.Load(); n != 0 {
		t.Errorf("the executor was called %d times with a lease that is over", n)
	}
	s.is("acme", id, changes.PendingApproval, "the lease")
}
