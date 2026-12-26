// SPDX-License-Identifier: Apache-2.0

package tenantlifecycle_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tenantlifecycle "github.com/mutex-solutions/aiops-platform/plugins/tenant-lifecycle"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/conformance"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// site is a root with the row on its schema in PostgreSQL and with the fakes of the other
// definitions around it.
type site struct {
	*testing.T
	db       *sqlfake.Bundle
	root     *kernel.Root
	launch   *launchfake.Launcher
	jobs     *jobsfake.Fake
	comp     *compositionfake.Reader
	gen      composition.Generation
	provider *kernel.Fiber
	view     chan lifecycle.Lifecycle // of each activation
	reads    lifecycle.Lifecycle      // of this one
	attempts int64
	metrics  *metricsfake.Fake
}

func newSite(t *testing.T) *site {
	t.Helper()
	return siteOn(t, sqlfake.For(t, tenantlifecycle.Plugin))
}

// siteOn is one more process on db, with jobs of its own.
func siteOn(t *testing.T, db *sqlfake.Bundle) *site {
	t.Helper()
	s := &site{T: t, db: db, root: kerneltest.New(t), gen: composition.Generation{Scope: composition.ScopeProcess},
		view: make(chan lifecycle.Lifecycle, 16), attempts: 3}
	var plugins [5]kernel.Plugin
	s.launch, plugins[0] = launchfake.New()
	s.jobs, plugins[1] = jobsfake.New()
	s.comp, plugins[2] = compositionfake.New()
	_, plugins[3] = tenantsfake.New()
	s.metrics, plugins[4] = metricsfake.New()
	kerneltest.Mount(s.root, append(plugins[:], s.db.Plugin)...)
	s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(lifecycle.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.view <- lifecycle.Key.Of(c); return nil }}), nil)
	return s
}

// listen mounts p as a row under parent, nil for the root, and puts the row in the
// composition in state.
func (s *site) listen(parent *kernel.Context, p kernel.Plugin, state kernel.State) {
	s.Helper()
	if parent == nil {
		parent = s.root.Context()
	}
	if err := parent.Intercept(composition.Key, composition.RowInfo{ID: p.ID}).Plugin(p, nil).Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.gen.Rows = append(s.gen.Rows, composition.Row{ID: p.ID, Plugin: p.ID, State: state, Hooks: []string{"tenant/create"}})
	s.comp.Commit(s.gen)
}

// start mounts the row.
func (s *site) start(ids ...string) {
	s.Helper()
	list := []any{}
	for _, id := range ids {
		list = append(list, id)
	}
	s.provider = s.root.Plugin(tenantlifecycle.Plugin, map[string]any{"tenants": list, "attempts": s.attempts})
	if err := errors.Join(s.provider.Await(s.Context()), s.root.Settle(s.Context())); err != nil { // the child that binds its metrics too, or a count of a busy moment is lost
		s.Fatal(err)
	}
	s.reads = <-s.view
}

func (s *site) stop() {
	s.Helper()
	if err := errors.Join(s.provider.Dispose(s.Context()), s.provider.Await(s.Context())); err != nil {
		s.Fatal(err)
	}
}

// enqueued waits until the fake holds n jobs, which a goroutine of the row enqueues.
func (s *site) enqueued(n int) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); len(s.jobs.Held()) < n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("%d jobs were enqueued, want %d", len(s.jobs.Held()), n)
		}
	}
}

// round lets every job that waits run once.
func (s *site) round() {
	s.Helper()
	s.jobs.Advance(24 * time.Hour / 25)
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) waiting() bool {
	return slices.ContainsFunc(s.jobs.Held(), func(h jobsfake.Held) bool { return h.State == jobsfake.Waiting })
}

// counted are the values of the one series of the row, by outcome.
func (s *site) counted() map[string]float64 {
	out := map[string]float64{}
	for _, x := range s.metrics.Series() {
		if x.Name == "aiops_tenant_saga_total" {
			out[x.Labels[len(x.Labels)-1].Value] = x.Value
		}
	}
	return out
}

func (s *site) status(tenant string) lifecycle.Status {
	s.Helper()
	st, err := s.reads.Status(tenantsfake.As(s.Context(), tenant))
	if err != nil {
		s.Fatalf("Status of %s: %v", tenant, err)
	}
	return st
}

func (s *site) is(tenant string, state lifecycle.State, attempts int, detail ...string) {
	s.Helper()
	st := s.status(tenant)
	ok := st.State == state && st.Attempts == attempts && (len(detail) > 0 || st.Detail == "")
	for _, d := range detail {
		ok = ok && strings.Contains(st.Detail, d)
	}
	if !ok {
		s.Errorf("Status of %s = %+v; want %s, %d attempts and a detail with %q", tenant, st, state, attempts, detail)
	}
}

// asked is a listener that keeps what it is asked.
type asked struct {
	mu    sync.Mutex
	calls []string
	fail  error // of a step
}

func (a *asked) plugin(id string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Hooks: []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			lifecycle.Listen(c, lifecycle.Create, func(ctx context.Context, st lifecycle.Step) error {
				h, _ := tenants.FromContext(ctx)
				a.mu.Lock()
				defer a.mu.Unlock()
				a.calls = append(a.calls, strings.TrimSpace(fmt.Sprint(id, " ", h.Tenant(), " ", map[bool]string{true: "undo"}[st.Undo])))
				if st.Undo {
					return nil
				}
				return a.fail
			})
			return nil
		}})
}

func (a *asked) want(t *testing.T, what string, want ...string) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Equal(a.calls, want) {
		t.Errorf("%s the listeners were asked %q; want %q", what, a.calls, want)
	}
}

// The suite runs on the row itself. TestFirstBootCreatesDefaultOnce of cmd/aiopsctl/smokeboot
// has the real rows around it.
func TestConformance(t *testing.T) { conformance.Run(t, MountTenantlifecycle) }

// MountTenantlifecycle is the mount that step 5 of plugin check looks up by its name.
func MountTenantlifecycle(t *testing.T, ids []string, listeners []kernel.Plugin) *conformance.Site {
	s := newSite(t)
	s.comp.Commit(s.gen)
	for _, l := range listeners {
		s.listen(nil, l, kernel.Active)
	}
	s.launch.Boot()
	s.start(ids...)
	return &conformance.Site{Root: s.root, Provider: s.provider, Settle: func(t *testing.T) {
		t.Helper()
		s.enqueued(len(ids))
		for n := 0; s.waiting(); n++ {
			if n > 20 {
				t.Fatalf("the sagas do not end: %+v", s.jobs.Held())
			}
			s.round()
		}
	}}
}

// TestAListenerThatIsNotActiveDelaysTheSaga: nothing is dispatched before the end of boot, or
// while a row that declares the hook is not ACTIVE or was detached by admission, and the
// status names the row. The wait uses no attempt.
func TestAListenerThatIsNotActiveDelaysTheSaga(t *testing.T) {
	s := newSite(t)
	var a asked
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.listen(nil, a.plugin("test/two"), kernel.Pending)
	s.start("default")
	time.Sleep(50 * time.Millisecond) // in which a row that waits for nothing would enqueue
	if n := len(s.jobs.Held()); n != 0 {
		t.Fatalf("%d jobs were enqueued before the end of boot", n)
	}
	s.launch.Boot()
	s.enqueued(1)
	for range 3 {
		s.round()
	}
	a.want(t, "while a row is PENDING")
	s.is("default", lifecycle.Creating, 0, `"test/two"`, "PENDING")

	s.gen.Rows[1].State = kernel.Active
	s.gen.Unmounted = []composition.Row{{ID: "gone", Plugin: "acme/gone", Denied: true}}
	s.comp.Commit(s.gen)
	s.round()
	a.want(t, "while a row is detached")
	s.is("default", lifecycle.Creating, 0, `"gone"`, "admission")

	s.gen.Unmounted = []composition.Row{ // none of these is waited for
		{ID: "off", Hooks: []string{"tenant/create"}},
		{ID: "other", Hooks: []string{"composition/applied"}, Denied: true},
		{ID: "copies", Hooks: []string{"tenant/create"}, Scoped: true},
		{ID: "detached-copies", Hooks: []string{"tenant/create"}, Scoped: true, Denied: true},
	}
	s.comp.Commit(s.gen)
	s.round()
	a.want(t, "with every row ACTIVE", "test/one default", "test/two default")
	s.is("default", lifecycle.Done, 1)
	if h := s.jobs.Held(); len(h) != 1 || h[0].Attempts != 1 || h[0].Tenant != "" {
		t.Errorf("the jobs are %+v; want one of the platform that used one attempt", h)
	}
}

// TestLastAttemptUndoes: a step that fails is asked for as often as the config says, then
// every listener undoes its own once, and the saga ends failed. An activation after that
// makes the tenant from the start.
func TestLastAttemptUndoes(t *testing.T) {
	s := newSite(t)
	a := asked{fail: errors.New("no \x00 disk \xff")}
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.listen(nil, a.plugin("test/two"), kernel.Active)
	s.launch.Boot()
	s.start("default")
	s.enqueued(1)
	for n := 1; n < 3; n++ {
		s.round()
		s.is("default", lifecycle.Creating, n, `"test/one"`, "no  disk ?")
	}
	s.round()
	steps := []string{"test/one default", "test/one default", "test/one default"}
	a.want(t, "in three attempts", steps...)
	s.is("default", lifecycle.Undoing, 0, "no  disk")

	s.gen.Rows[1].State = kernel.Failed
	s.comp.Commit(s.gen)
	s.round()
	s.is("default", lifecycle.Undoing, 0, "no  disk", "; undo: ", `"test/two"`, "FAILED")
	s.gen.Rows[1].State = kernel.Active
	s.comp.Commit(s.gen)
	s.round()
	steps = append(steps, "test/one default undo", "test/two default undo")
	a.want(t, "after the last attempt", steps...)
	s.is("default", lifecycle.Failed, 1, "no  disk")
	if s.waiting() {
		t.Errorf("a failed saga leaves a job: %+v", s.jobs.Held())
	}

	s.stop()
	a.fail = nil
	s.start("default")
	s.enqueued(2)
	s.round()
	a.want(t, "in the next activation", append(steps, "test/one default", "test/two default")...)
	s.is("default", lifecycle.Done, 1)
	s.stop()
	s.start("default", "acme")
	s.enqueued(3)
	s.round()
	if h := s.jobs.Held(); len(h) != 3 || string(h[2].Job.Payload) != "acme" {
		t.Errorf("the jobs are %+v; want none for a tenant that is made", h)
	}
}

// The series of the row says how the attempts ended: the steps that failed, a saga that made no
// tenant, and in the next activation one that did.
func TestTheSagasAreCounted(t *testing.T) {
	s := newSite(t)
	a := asked{fail: errors.New("no disk")}
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.launch.Boot()
	s.start("default")
	s.enqueued(1)
	for range s.attempts + 1 { // and one undo
		s.round()
	}
	s.is("default", lifecycle.Failed, 1, "no disk")
	if got, want := s.counted(), map[string]float64{"error": 3, "failed": 1}; !maps.Equal(got, want) {
		t.Errorf("the sagas are counted as %v, want %v", got, want)
	}
	s.stop()
	a.fail = nil
	s.start("default")
	s.enqueued(2)
	s.round()
	s.is("default", lifecycle.Done, 1)
	if got, want := s.counted(), map[string]float64{"ok": 1}; !maps.Equal(got, want) {
		t.Errorf("the sagas are counted as %v, want %v", got, want)
	}
}

// TestAnAttemptThatTheProcessDidNotFinishCounts: what a process leaves that ends within the
// last attempt is undone, and not tried for ever.
func TestAnAttemptThatTheProcessDidNotFinishCounts(t *testing.T) {
	s := newSite(t)
	var a asked
	leave := kernel.Define(kernel.Plugin{ID: "test/two", Hooks: []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			lifecycle.Listen(c, lifecycle.Create, func(ctx context.Context, st lifecycle.Step) error {
				if st.Undo {
					return nil
				}
				go func() { _ = s.provider.Dispose(context.WithoutCancel(ctx)) }()
				<-ctx.Done()
				return ctx.Err()
			})
			return nil
		}})
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.listen(nil, leave, kernel.Active)
	s.launch.Boot()
	for range 3 {
		s.start("default")
		s.enqueued(1)
		s.round()
		s.stop()
	}
	s.start("default")
	s.is("default", lifecycle.Creating, 3)
	s.round()
	s.is("default", lifecycle.Undoing, 0, "ended during the last attempt")
	s.round()
	s.is("default", lifecycle.Failed, 1, "ended during the last attempt")
	a.want(t, "in all", "test/one default", "test/one default", "test/one default", "test/one default undo")
	s.enqueued(2) // by the last start, which found a saga that was at its end
}

// TestAStepThatOutlastsItsJobFails: an attempt that uses all the time that the provider of jobs
// gives one failed like any other, and the status names the row.
func TestAStepThatOutlastsItsJobFails(t *testing.T) {
	s := newSite(t)
	s.listen(nil, kernel.Define(kernel.Plugin{ID: "test/slow", Hooks: []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			lifecycle.Listen(c, lifecycle.Create, func(ctx context.Context, _ lifecycle.Step) error { <-ctx.Done(); return ctx.Err() })
			return nil
		}}), kernel.Active)
	s.launch.Boot()
	s.start("default")
	s.enqueued(1)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, _ = s.jobs.RunDue(ctx)
	s.is("default", lifecycle.Creating, 1, `"test/slow"`, context.DeadlineExceeded.Error())
}

// still is a listener whose first step, or first undo, does nothing until resume is closed and
// then has its effect all the same, as in a process that stands still meanwhile. made is what
// the listeners of all processes left.
type still struct {
	undo          bool
	made          *atomic.Bool
	once          sync.Once
	asked, resume chan struct{}
}

func (l *still) plugin(id string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Hooks: []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			lifecycle.Listen(c, lifecycle.Create, func(_ context.Context, st lifecycle.Step) error {
				if st.Undo == l.undo {
					l.once.Do(func() { close(l.asked); <-l.resume })
				}
				l.made.Store(!st.Undo)
				return nil
			})
			return nil
		}})
}

// overlap runs one attempt of a until it stands still in l, then between, and then the rest of
// that attempt and whatever it leaves to do.
func (s *site) overlap(l *still, between func()) {
	s.Helper()
	ended := make(chan struct{})
	go func() { defer close(ended); s.jobs.Advance(24 * time.Hour / 25); _, _ = s.jobs.RunDue(s.Context()) }()
	<-l.asked
	between()
	close(l.resume)
	<-ended
	for n := 0; s.waiting(); n++ {
		if n > 5 {
			s.Fatalf("the saga does not end: %+v", s.jobs.Held())
		}
		s.round()
	}
}

func stands(made *atomic.Bool, undo bool) *still {
	return &still{undo: undo, made: made, asked: make(chan struct{}), resume: make(chan struct{})}
}

func moves(made *atomic.Bool) *still {
	l := stands(made, false)
	close(l.resume)
	return l
}

// TestAStepThatStoodStillIsUndone: the jobs of a process that gives no sign of life go to
// another one, so two attempts can overlap. A step that ends behind the undo of another process
// is no tenant that is made, and it is undone once more.
func TestAStepThatStoodStillIsUndone(t *testing.T) {
	var made atomic.Bool
	l, a := stands(&made, false), newSite(t)
	b := siteOn(t, a.db)
	a.attempts, b.attempts = 1, 1
	a.listen(nil, l.plugin("test/one"), kernel.Active)
	b.listen(nil, moves(&made).plugin("test/one"), kernel.Active)
	a.launch.Boot()
	b.launch.Boot()
	a.start("default")
	a.enqueued(1)
	a.overlap(l, func() {
		b.start("default")
		b.enqueued(1)
		b.round()
		b.round()
		b.is("default", lifecycle.Failed, 1, "ended during the last attempt")
	})
	a.is("default", lifecycle.Failed, 1, "ended during the last attempt")
	if made.Load() {
		t.Error("the saga failed and the step of its listener is made")
	}
}

// TestAnUndoThatStoodStillIsMadeGood: an undo that ends behind the next saga, which made the
// tenant, leaves it made.
func TestAnUndoThatStoodStillIsMadeGood(t *testing.T) {
	var made atomic.Bool
	l, a := stands(&made, true), newSite(t)
	b := siteOn(t, a.db)
	a.attempts, b.attempts = 1, 1
	last := asked{fail: errors.New("no disk")}
	a.listen(nil, l.plugin("test/one"), kernel.Active)
	a.listen(nil, last.plugin("test/two"), kernel.Active)
	b.listen(nil, moves(&made).plugin("test/one"), kernel.Active)
	a.launch.Boot()
	b.launch.Boot()
	a.start("default")
	a.enqueued(1)
	a.round()
	a.is("default", lifecycle.Undoing, 0, "no disk")
	last.fail = nil
	a.overlap(l, func() {
		b.start("default")
		b.enqueued(1)
		b.round()
		b.is("default", lifecycle.Failed, 1, "no disk")
		b.stop()
		b.start("default")
		b.enqueued(2)
		b.round()
		b.is("default", lifecycle.Done, 1)
	})
	a.is("default", lifecycle.Done, 1)
	if !made.Load() {
		t.Error("the saga is done and the step of its listener is undone")
	}
}

// TestAStartDuringTheUndoMakesTheTenant: an activation that finds the saga of the one before at
// its end lets it end, and then makes the tenant.
func TestAStartDuringTheUndoMakesTheTenant(t *testing.T) {
	s := newSite(t)
	s.attempts = 1
	a := asked{fail: errors.New("no disk")}
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.launch.Boot()
	s.start("default")
	s.enqueued(1)
	s.round()
	s.is("default", lifecycle.Undoing, 0, "no disk")
	s.stop()
	a.fail = nil
	s.start("default")
	s.round()
	s.is("default", lifecycle.Failed, 1, "no disk")
	s.enqueued(2)
	s.round()
	s.is("default", lifecycle.Done, 1)
	a.want(t, "in both", "test/one default", "test/one default undo", "test/one default")
}

// TestTheRowsOfAnArtifactHearTheSaga: the kernel reaches a row under an installed artifact
// with an audience of its own, and a row that declares the hook and listens past Listen fails
// the attempt.
func TestTheRowsOfAnArtifactHearTheSaga(t *testing.T) {
	s := newSite(t)
	under, err := s.comp.Under("acme/pack")
	if err != nil {
		t.Fatal(err)
	}
	var a asked
	s.listen(under, a.plugin("acme/one"), kernel.Active)
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.launch.Boot()
	s.start("acme")
	s.enqueued(1)
	s.round()
	a.want(t, "with a row of an artifact", "test/one acme", "acme/one acme")
	s.is("acme", lifecycle.Done, 1)
	s.stop()

	s.listen(nil, kernel.Define(kernel.Plugin{ID: "test/past", Hooks: []kernel.HookUse{lifecycle.Create.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			lifecycle.Create.On(c, kernel.DefaultStage, func(context.Context, lifecycle.Step) (any, error) { return nil, errors.New("unheard") })
			return nil
		}}), kernel.Active)
	s.start("globex")
	s.enqueued(2)
	s.round()
	s.is("globex", lifecycle.Creating, 1, `"test/past"`, lifecycle.ErrNoAnswer.Error())
}

// TestAJobThatNamesNoTenantIsDropped: the payload is checked again where it is read.
func TestAJobThatNamesNoTenantIsDropped(t *testing.T) {
	s := newSite(t)
	var a asked
	s.listen(nil, a.plugin("test/one"), kernel.Active)
	s.launch.Boot()
	s.start()
	if len(s.jobs.Inventory()) == 0 {
		t.Error("the row handles no job")
	}
	if err := s.jobs.Drive(tenantsfake.As(t.Context(), "platform")); err != nil {
		t.Error(err)
	}
	a.want(t, "for a job that names no tenant")
}

// TestReservedIds: a config names default beside the ids that a tenant may have, and no other
// reserved one.
func TestReservedIds(t *testing.T) {
	for want, list := range map[string][]any{
		"": {"default", "acme"}, "reserved": {"platform"}, "is reserved": {"default", "aiops-x"}, "61": {"Acme"}, "twice": {"acme", "acme"},
	} {
		_, err := tenantlifecycle.Plugin.Decode(map[string]any{"tenants": list})
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("the tenants %v give %v; want %q", list, err, want)
		}
	}
	for _, n := range []int64{0, -1, 101} {
		if _, err := tenantlifecycle.Plugin.Decode(map[string]any{"attempts": n}); err == nil {
			t.Errorf("%d attempts are admitted", n)
		}
	}
}
