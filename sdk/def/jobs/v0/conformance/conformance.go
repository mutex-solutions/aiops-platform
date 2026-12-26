// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the jobs definition (07-c4-plugin-sdk.md:1499;
// ADR-064 decisions 11, 29 and 30). Each case mounts a provider of its own.
package conformance

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	step = 250 * time.Millisecond // of the provider's time, between two looks
	soon = 30 * time.Second       // of the provider's time, for what should come at once
	runs = 150 * time.Second      // of the provider's time, for a run of a schedule of every minute
	past = 8 * time.Second        // of the provider's time, in which each looks for the jobs whose time has come

	pluginOne = "conformance/one"
	pluginTwo = "conformance/two"
	tenantA   = "tenant-a"
	tenantB   = "tenant-b"
)

var errBoom = errors.New("conformance: boom")

// kinds are declared on one queue class, so they share its one worker.
func kinds(names ...string) []durable.JobKind {
	var out []durable.JobKind
	for _, n := range names {
		out = append(out, durable.JobKind{Name: n, Class: durable.QueueReconcile})
	}
	return out
}

// report is a kind of another class.
var report = durable.JobKind{Name: "report", Class: durable.QueueReport}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s = %v, want %v", what, err, want)
	}
}

// until advances env until cond holds, for at most limit of the provider's time.
func until(t *testing.T, env *Env, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	for waited := time.Duration(0); !cond(); waited += step {
		if waited > limit {
			t.Fatalf("after %s of the provider's time: not %s", limit, what)
		}
		env.Advance(step)
	}
}

type delivery struct {
	jobs.Job
	tenant string
	at     time.Time
}

// inbox records what a handler receives.
type inbox struct {
	mu  sync.Mutex
	got []delivery
}

func (b *inbox) all() []delivery {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.got)
}

func (b *inbox) count(payload string) int {
	return len(slices.DeleteFunc(b.all(), func(d delivery) bool { return string(d.Payload) != payload }))
}

// handler records each delivery and returns what then returns, nil for a nil then.
func (b *inbox) handler(env *Env, then jobs.Handler) jobs.Handler {
	return func(ctx context.Context, j jobs.Job) error {
		h, _ := tenants.FromContext(ctx)
		at := env.Now()
		b.mu.Lock()
		b.got = append(b.got, delivery{j, h.Tenant(), at})
		b.mu.Unlock()
		if then == nil {
			return nil
		}
		return then(ctx, j)
	}
}

// oncePerMinute fails t when a tenant has two deliveries in one minute.
func (b *inbox) oncePerMinute(t *testing.T) {
	t.Helper()
	seen := map[string]bool{}
	for _, d := range b.all() {
		k := d.tenant + d.at.UTC().Format(" 15:04")
		if seen[k] {
			t.Fatalf("two runs of one schedule in the minute %s", k)
		}
		seen[k] = true
	}
}

// gate holds a handler: it closes started and then waits for the test.
type gate struct {
	start, open      sync.Once
	started, release chan struct{}
}

func newGate(t *testing.T) *gate {
	g := &gate{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(g.let) // before the root closes, whatever the case did
	return g
}

func (g *gate) let()   { g.open.Do(func() { close(g.release) }) }
func (g *gate) begin() { g.start.Do(func() { close(g.started) }) }

// hold waits for let, or for the end of ctx, whose error it returns.
func (g *gate) hold(ctx context.Context) error {
	g.begin()
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wait(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(soon):
		t.Fatalf("not %s in %s", what, soon)
	}
}

// background advances env on a goroutine until the handler behind g started, since a
// provider may run it inside Advance. join waits for that Advance.
func background(t *testing.T, env *Env, g *gate) (join func()) {
	t.Helper()
	ctx, done := t.Context(), make(chan struct{})
	go func() {
		defer close(done)
		for {
			env.Advance(step)
			select {
			case <-g.started:
				return
			case <-ctx.Done():
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	wait(t, "started a handler", g.started)
	return func() { t.Helper(); wait(t, "done advancing", done) }
}

func enqueue(t *testing.T, c *Consumer, tenant string, j jobs.Job) string {
	t.Helper()
	id, err := c.Jobs.Enqueue(as(t, tenant), j)
	if err != nil || id == "" {
		t.Fatalf("Enqueue = %q, %v", id, err)
	}
	return id
}

func drained(t *testing.T, env *Env, want bool, when string) {
	t.Helper()
	if ok, err := env.Drained(t.Context()); err != nil || ok != want {
		t.Fatalf("Drained() %s = %v, %v; want %v", when, ok, err, want)
	}
}

// Run runs the suite on the provider that mount mounts. The obligations run in parallel, so
// mount shares nothing between two calls.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "jobs", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env)
		}{
			{"jobs.O1 a handler is an effect: it runs its jobs and leaves with its fiber", handlerEffect},
			{"jobs.O2 a unique key, a delay and a priority are honoured", uniqueDelayPriority},
			{"jobs.O3 a rollback leaves nothing and no job runs before its commit", transaction},
			{"jobs.O4 a delivery carries the handle of the writing transaction", handle},
			{"jobs.O5 cancel and snooze reach the caller's jobs alone", cancelSnooze},
			{"jobs.O6 a failed attempt is retried after a backoff and discarded at the last", retry},
			{"jobs.O7 a job of an unowned kind snoozes and holds up nothing", unowned},
			{"jobs.O8 a registrant that leaves waits for its handler and the job runs elsewhere", registrantLeaves},
			{"jobs.O9 a schedule makes one run a minute under the handle it was registered with", periodic},
			{"jobs.O10 a kind belongs to the plugin that declares it", ownKinds},
			{"jobs.O11 one process leads, and the schedules follow the leadership", leadership},
			{"jobs.O12 a purge drops the jobs of one plugin and tenant in every state", purge},
			{"jobs.O13 Drained() counts every job and answers from a disposer", drain},
			{"jobs.O14 a transaction ends a job that runs and one of its own, and holds up no result", cancelWhileOpen},
			{"jobs.O15 a job of the platform has no tenant and runs with no handle", platform},
			{"jobs.O16 a limit holds back the kinds of one class in one tenant", limit},
			{"jobs.O17 a plugin of tenant scope handles a kind in each tree, for the jobs of that tenant alone", trees},
		} {
			rec.Run(t, c.name, func(t *testing.T) {
				t.Parallel() // a case of a provider on the wall clock mostly waits
				c.run(t, mount(t))
			})
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "jobs.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "jobs.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[jobs.Jobs](mount(t).Consumer(t, pluginOne).Jobs); len(doors) > 0 {
				t.Fatalf("methods outside jobs.Jobs: %v", doors)
			}
		})
	})
}

func handlerEffect(t *testing.T, env *Env) {
	var first, second inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", first.handler(env, nil)))
	wantErr(t, "a second Handle", c.Jobs.Handle(c.Context, "work", first.handler(env, nil)), jobs.ErrKindTaken)
	wantErr(t, "Handle with no kind", c.Jobs.Handle(c.Context, "", first.handler(env, nil)), jobs.ErrKindRequired)
	wantErr(t, "Handle with no handler", c.Jobs.Handle(c.Context, "work", nil), jobs.ErrInvalidSpec)
	deftest.Dispose(t, env.Root, c.Fiber)
	wantErr(t, "Handle on a released context", c.Jobs.Handle(c.Context, "work", first.handler(env, nil)), kernel.ErrInactive)

	c = env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", second.handler(env, nil)))
	id := enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("p")})
	until(t, env, soon, "delivered", func() bool { return len(second.all()) > 0 })
	if d := second.all()[0]; d.ID != id || d.Kind != "work" || string(d.Payload) != "p" {
		t.Fatalf("delivered %+v, want the job %s", d.Job, id)
	}
	env.Advance(soon / 10)
	if len(second.all()) != 1 || len(first.all()) != 0 {
		t.Fatalf("a completed job ran again, or the handler that left ran: %v, %v", second.all(), first.all())
	}
}

func uniqueDelayPriority(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work", "other", "hold")...)
	unique := jobs.Job{Kind: "work", Unique: "u", Payload: []byte("unique"), RunAt: env.Now().Add(time.Second)}
	again := make(chan bool, 8)
	g := newGate(t)
	must(t, c.Jobs.Handle(c.Context, "hold", func(ctx context.Context, _ jobs.Job) error { return g.hold(ctx) }))
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, func(ctx context.Context, j jobs.Job) error {
		if string(j.Payload) == "unique" && got.count("unique") <= 2 {
			id, _ := c.Jobs.Enqueue(ctx, unique) // a job that runs is not final
			again <- id == j.ID
		}
		return nil
	})))

	for what, j := range map[string]jobs.Job{
		"no kind": {}, "a priority below 0": {Kind: "work", Priority: -1},
		"a priority above the highest": {Kind: "work", Priority: jobs.MaxPriority + 1},
		"negative attempts":            {Kind: "work", MaxAttempts: -1},
	} {
		want := jobs.ErrInvalidSpec
		if j.Kind == "" {
			want = jobs.ErrKindRequired
		}
		_, err := c.Jobs.Enqueue(as(t, tenantA), j)
		wantErr(t, "Enqueue with "+what, err, want)
	}

	id := enqueue(t, c, tenantA, unique)
	if same := enqueue(t, c, tenantA, unique); same != id {
		t.Fatalf("a second job of the key = %s, want %s", same, id)
	}
	kind := unique
	kind.Kind = "other"
	if a, b := enqueue(t, c, tenantB, unique), enqueue(t, c, tenantA, kind); a == id || b == id {
		t.Fatal("a key is shared by two tenants or by two kinds")
	}
	until(t, env, soon, "delivered to both tenants", func() bool { return got.count("unique") == 2 })
	for _, d := range got.all() {
		if d.at.Before(unique.RunAt) {
			t.Fatalf("a job of %s started at %s", unique.RunAt, d.at)
		}
	}
	if !<-again || !<-again {
		t.Fatal("an enqueue of the key while its job runs did not give the job that runs")
	}
	fresh := unique
	fresh.Payload = []byte("fresh")
	until(t, env, soon, "free once its job is final", func() bool { return enqueue(t, c, tenantA, fresh) != id })
	until(t, env, soon, "delivered again", func() bool { return got.count("fresh") == 1 })

	// The one worker is held while the queue fills.
	enqueue(t, c, tenantA, jobs.Job{Kind: "hold"})
	join := background(t, env, g)
	before := len(got.all())
	at := env.Now()
	for _, p := range []struct {
		payload  string
		priority int
		waited   time.Duration
	}{{"3", 0, 3 * time.Second}, {"2", 1, 0}, {"1", 2, 0}, {"0b", 3, time.Second}, {"0c", 3, time.Second}, {"0a", 3, 2 * time.Second}} {
		enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte(p.payload), Priority: p.priority, RunAt: at.Add(-p.waited)})
	}
	g.let()
	join()
	until(t, env, soon, "all delivered", func() bool { return len(got.all()) == before+6 })
	var order string
	for _, d := range got.all()[before:] {
		order += string(d.Payload) + " "
	}
	if order != "0a 0b 0c 1 2 3 " {
		t.Fatalf("the jobs ran in the order %q, want the highest priority first, then the earliest RunAt and then the first enqueued", order)
	}
}

func transaction(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	job := jobs.Job{Kind: "work"}
	for len(job.Unique) < 4000 { // no key is too long
		job.Unique += rand.Text()
	}
	err := c.InTx(as(t, tenantA), func(tx sql.Tx) error {
		if _, err := c.Jobs.EnqueueTx(tx, job); err != nil {
			return err
		}
		return errBoom
	})
	wantErr(t, "the transaction that rolls back", err, errBoom)
	env.Advance(soon / 10)
	if n := len(got.all()); n != 0 {
		t.Fatalf("a job of a rolled back transaction ran %d times", n)
	}
	drained(t, env, true, "after a rollback")

	var id string
	must(t, c.InTx(as(t, tenantA), func(tx sql.Tx) error {
		first, err := c.Jobs.EnqueueTx(tx, job)
		if err != nil {
			return err
		}
		second, err := c.Jobs.EnqueueTx(tx, job)
		if err != nil {
			return err
		}
		if id = first; second != first {
			return fmt.Errorf("the key gave %s and then %s in one transaction", first, second)
		}
		if err := c.Write(tx); err != nil {
			return fmt.Errorf("the caller's own write after EnqueueTx: %w", err)
		}
		env.Advance(soon / 10)
		if n := len(got.all()); n != 0 {
			return fmt.Errorf("the job ran %d times before its transaction committed", n)
		}
		return nil
	}))
	until(t, env, soon, "delivered after the commit", func() bool { return len(got.all()) > 0 })
	env.Advance(soon / 10)
	if all := got.all(); len(all) != 1 || all[0].ID != id {
		t.Fatalf("delivered %v, want the job %s once", all, id)
	}
}

func handle(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	job := jobs.Job{Kind: "work", Payload: []byte(tenantB)}
	_, err := c.Jobs.Enqueue(t.Context(), job)
	wantErr(t, "Enqueue with no handle", err, jobs.ErrTenantRequired)
	_, err = c.Jobs.EnqueueTx(nil, job)
	wantErr(t, "EnqueueTx with no transaction", err, jobs.ErrInvalidSpec)
	refused := func(tx sql.Tx) error { _, err := c.Jobs.EnqueueTx(tx, job); return err }
	wantErr(t, "EnqueueTx in a transaction with no handle", c.InTx(t.Context(), refused), jobs.ErrRule4)
	drained(t, env, true, "after three refusals")

	var id string
	must(t, c.InTx(as(t, tenantA), func(tx sql.Tx) (err error) { id, err = c.Jobs.EnqueueTx(tx, job); return err }))
	want := map[string]string{id: tenantA, enqueue(t, c, tenantB, job): tenantB}
	until(t, env, soon, "delivered to both", func() bool { return len(got.all()) == 2 })
	for _, d := range got.all() {
		if want[d.ID] != d.tenant {
			t.Fatalf("the job of %s ran under the handle of %q", want[d.ID], d.tenant)
		}
	}
}

// cancelInTx ends the job id with the transaction that says so, and not the job kept, whose
// transaction rolls back.
func cancelInTx(t *testing.T, c, other *Consumer, ctx context.Context, id, kept string) {
	t.Helper()
	wantErr(t, "CancelTx with no transaction", c.Jobs.CancelTx(nil, id), jobs.ErrInvalidSpec)
	wantErr(t, "CancelTx in a transaction with no handle", c.InTx(t.Context(), func(tx sql.Tx) error { return c.Jobs.CancelTx(tx, id) }), jobs.ErrRule4)
	wantErr(t, "CancelTx in a transaction of another tenant", c.InTx(as(t, tenantB), func(tx sql.Tx) error { return c.Jobs.CancelTx(tx, id) }), jobs.ErrNotFound)
	wantErr(t, "CancelTx by another plugin", other.InTx(ctx, func(tx sql.Tx) error { return other.Jobs.CancelTx(tx, id) }), jobs.ErrNotFound)
	wantErr(t, "the transaction that rolls back", c.InTx(ctx, func(tx sql.Tx) error {
		if err := c.Jobs.CancelTx(tx, kept); err != nil {
			return err
		}
		return errBoom
	}), errBoom)
	must(t, c.InTx(ctx, func(tx sql.Tx) error {
		wantErr(t, "CancelTx of no such job", c.Jobs.CancelTx(tx, "missing"), jobs.ErrNotFound)
		if err := c.Jobs.CancelTx(tx, id); err != nil {
			return err
		}
		return c.Write(tx) // which the refusal left able to
	}))
	wantErr(t, "CancelTx of a final job", c.InTx(ctx, func(tx sql.Tx) error { return c.Jobs.CancelTx(tx, id) }), jobs.ErrNotFound)
}

func cancelSnooze(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work", "hold")...)
	other := env.Consumer(t, pluginTwo, kinds("work")...)
	g := newGate(t)
	must(t, c.Jobs.Handle(c.Context, "hold", got.handler(env, func(ctx context.Context, _ jobs.Job) error { return g.hold(ctx) })))
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, func(ctx context.Context, j jobs.Job) error {
		if got.count(string(j.Payload)) > 1 {
			return nil
		}
		switch string(j.Payload) {
		case "returns":
			return fmt.Errorf("wrapped: %w", jobs.SnoozeFor(2*time.Second))
		case "calls":
			if err := c.Jobs.Snooze(ctx, j.ID, env.Now().Add(2*time.Second)); err != nil {
				return err
			}
			return errBoom
		}
		return nil
	})))
	a, now := as(t, tenantA), env.Now()
	later := now.Add(time.Hour)
	payload := func(s string) jobs.Job {
		return jobs.Job{Kind: "work", Payload: []byte(s), RunAt: later, MaxAttempts: 1}
	}
	cancelled, sooner := enqueue(t, c, tenantA, payload("cancelled")), enqueue(t, c, tenantA, payload("sooner"))
	put := payload("put off")
	put.RunAt = now.Add(4 * time.Second)
	off := enqueue(t, c, tenantA, put)

	for who, err := range map[string][2]error{
		"another tenant": {c.Jobs.Cancel(as(t, tenantB), sooner), c.Jobs.Snooze(as(t, tenantB), sooner, now)},
		"another plugin": {other.Jobs.Cancel(a, sooner), other.Jobs.Snooze(a, sooner, now)},
		"no such job":    {c.Jobs.Cancel(a, "missing"), c.Jobs.Snooze(a, "missing", now)},
	} {
		wantErr(t, "Cancel by "+who, err[0], jobs.ErrNotFound)
		wantErr(t, "Snooze by "+who, err[1], jobs.ErrNotFound)
	}
	wantErr(t, "Cancel with no handle", other.Jobs.Cancel(t.Context(), sooner), jobs.ErrTenantRequired)
	wantErr(t, "Snooze with no handle", other.Jobs.Snooze(t.Context(), sooner, now), jobs.ErrTenantRequired)
	wantErr(t, "Cancel for the platform", c.Jobs.Cancel(t.Context(), sooner), jobs.ErrNotFound)
	wantErr(t, "Snooze for the platform", c.Jobs.Snooze(t.Context(), sooner, now), jobs.ErrNotFound)

	must(t, c.Jobs.Cancel(a, cancelled))
	wantErr(t, "Cancel of a final job", c.Jobs.Cancel(a, cancelled), jobs.ErrNotFound)
	wantErr(t, "Snooze of a final job", c.Jobs.Snooze(a, cancelled, now), jobs.ErrNotFound)
	cancelInTx(t, c, other, a, enqueue(t, c, tenantA, payload("cancelled")), sooner)
	must(t, c.Jobs.Snooze(a, off, later))
	must(t, c.Jobs.Snooze(a, sooner, now.Add(time.Second)))
	until(t, env, soon, "delivered once it was snoozed to an earlier time", func() bool { return got.count("sooner") == 1 })
	env.Advance(6 * time.Second)
	if got.count("cancelled")+got.count("put off") != 0 {
		t.Fatalf("a cancelled or a snoozed job ran: %v", got.all())
	}

	// Two snoozes by the handler, of jobs that have one attempt.
	for _, how := range []string{"returns", "calls"} {
		j := payload(how)
		j.RunAt = time.Time{}
		id := enqueue(t, c, tenantA, j)
		until(t, env, soon, "run again after the handler "+how+" a snooze", func() bool { return got.count(how) == 2 })
		all := slices.DeleteFunc(got.all(), func(d delivery) bool { return string(d.Payload) != how })
		if gap := all[1].at.Sub(all[0].at); gap < 2*time.Second || all[1].ID != id {
			t.Fatalf("a snooze of 2 s ended after %s", gap)
		}
	}

	// A job that runs, seen from this process and from another one. That one has no handler, so it
	// begins only now: before, it would take the jobs above too and give them back (jobs.O8).
	id := enqueue(t, c, tenantA, jobs.Job{Kind: "hold", Payload: []byte("held"), MaxAttempts: 3})
	join := background(t, env, g) // the gate stays shut: the attempt ends by its context
	peer := env.Replica(t).Consumer(t, pluginOne, kinds("work", "hold")...)
	wantErr(t, "Snooze of a job that another process runs", peer.Jobs.Snooze(a, id, later), jobs.ErrRunning)
	must(t, peer.Jobs.Cancel(a, id))
	join()
	env.Advance(soon / 3) // more than the first backoff
	if n := got.count("held"); n != 1 {
		t.Fatalf("a job that was cancelled while it ran had %d attempts, want 1", n)
	}
	wantErr(t, "Cancel of the job that was cancelled while it ran", c.Jobs.Cancel(a, id), jobs.ErrNotFound)
}

// cancelWhileOpen: CancelTx also finds a job that its transaction enqueued. While a transaction
// that cancels a running job is open, the attempt of that job goes on, and its result and
// those of the jobs beside it are stored. The commit ends the attempt, and no other follows. A
// job whose attempt ended meanwhile and that waits again ends with the commit, which frees its
// key, and one that waits starts for nobody while such a transaction is open, though its time
// comes.
func cancelWhileOpen(t *testing.T, env *Env) {
	var got inbox
	c, a := env.Consumer(t, pluginOne, kinds("work", "hold")...), as(t, tenantA)
	gates, ended := map[string]*gate{"returns": newGate(t), "snoozes": newGate(t), "stays": newGate(t)}, newGate(t)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	must(t, c.Jobs.Handle(c.Context, "hold", got.handler(env, func(ctx context.Context, j jobs.Job) error {
		err := gates[string(j.Payload)].hold(ctx)
		switch string(j.Payload) {
		case "stays":
			ended.begin()
		case "snoozes":
			return jobs.SnoozeFor(past) // the transaction below ends first, which waits for a job beside it
		}
		return err
	})))

	// Each of the two is replaced under its key in the transaction that cancels it.
	keyed := func(payload, key string) jobs.Job {
		return jobs.Job{Kind: "work", Payload: []byte(payload), Unique: key, RunAt: env.Now().Add(time.Second)}
	}
	waits := enqueue(t, c, tenantA, keyed("cancelled", "waits"))
	must(t, c.InTx(a, func(tx sql.Tx) error {
		own, err := c.Jobs.EnqueueTx(tx, keyed("cancelled", "own"))
		if err != nil {
			return err
		}
		for key, id := range map[string]string{"waits": waits, "own": own} {
			if err := c.Jobs.CancelTx(tx, id); err != nil {
				return fmt.Errorf("CancelTx of the job %s: %w", key, err)
			}
			wantErr(t, "CancelTx of a job that the transaction has cancelled", c.Jobs.CancelTx(tx, id), jobs.ErrNotFound)
			if next, err := c.Jobs.EnqueueTx(tx, keyed("next", key)); err != nil || next == id {
				return fmt.Errorf("EnqueueTx after CancelTx of the job %s of the key = %s, %v", id, next, err)
			}
		}
		return nil
	}))
	until(t, env, soon, "delivered in place of the two that a transaction cancelled", func() bool { return got.count("next") == 2 })

	// ends lets the attempt of a job of kind hold end inside a transaction that cancels the job,
	// and returns once its result is stored, which is before that of a job beside it.
	ends := func(how string, then func(id string)) (id string) {
		id = enqueue(t, c, tenantA, jobs.Job{Kind: "hold", Payload: []byte(how), Unique: how, MaxAttempts: 3})
		join := background(t, env, gates[how])
		must(t, c.InTx(a, func(tx sql.Tx) error {
			if err := c.Jobs.CancelTx(tx, id); err != nil {
				return err
			}
			gates[how].let()
			join()
			beside := jobs.Job{Kind: "work", Payload: []byte("beside"), Unique: "beside"}
			first := enqueue(t, c, tenantA, beside)
			until(t, env, soon, "final beside an open transaction that cancels a running job", func() bool { return enqueue(t, c, tenantA, beside) != first })
			then(id)
			return nil
		}))
		return id
	}
	ends("returns", func(id string) {
		wantErr(t, "Cancel of a job whose attempt returned", c.Jobs.Cancel(a, id), jobs.ErrNotFound)
	})
	id := ends("snoozes", func(string) {})
	again := jobs.Job{Kind: "hold", Payload: []byte("returns"), Unique: "snoozes"}
	if next := enqueue(t, c, tenantA, again); next == id {
		t.Fatal("a job that a transaction cancelled as it waited again holds its key after the commit")
	}
	until(t, env, soon, "run under the key of a job that a transaction cancelled", func() bool { return got.count("returns") == 2 })
	env.Advance(past + time.Second) // more than the snooze
	if n := got.count("snoozes"); n != 1 {
		t.Fatalf("a job that waited again at the commit that cancels it had %d attempts, want 1", n)
	}

	id = enqueue(t, c, tenantA, jobs.Job{Kind: "hold", Payload: []byte("stays"), MaxAttempts: 3})
	join := background(t, env, gates["stays"])
	wantErr(t, "the transaction that rolls back", c.InTx(a, func(tx sql.Tx) error { return errors.Join(c.Jobs.CancelTx(tx, id), errBoom) }), errBoom)
	select {
	case <-ended.started:
		t.Fatal("a cancellation that was rolled back ended the attempt")
	case <-time.After(step):
	}
	must(t, c.InTx(a, func(tx sql.Tx) error { return c.Jobs.CancelTx(tx, id) }))
	wait(t, "ended the attempt of a job that a transaction cancelled", ended.started)
	join()
	env.Advance(soon / 3) // more than the first backoff
	wantErr(t, "Cancel of a job that a transaction cancelled while it ran", c.Jobs.Cancel(a, id), jobs.ErrNotFound)
	if cancelled, returned, stayed := got.count("cancelled"), got.count("returns"), got.count("stays"); cancelled != 0 || returned != 2 || stayed != 1 {
		t.Fatalf("the jobs cancelled as they waited ran %d times, and those cancelled as they ran %d and %d, want 0, 2 and 1", cancelled, returned, stayed)
	}

	// No other job tells here that the provider looks for jobs: it may hold back those behind.
	id = enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("due"), RunAt: env.Now().Add(time.Second)})
	wantErr(t, "the transaction that rolls back", c.InTx(a, func(tx sql.Tx) error {
		if err := c.Jobs.CancelTx(tx, id); err != nil {
			return err
		}
		for until := env.Now().Add(time.Second + past); env.Now().Before(until); {
			env.Advance(step)
		}
		if n := got.count("due"); n != 0 {
			return fmt.Errorf("a job started %d times beside the open transaction that cancels it", n)
		}
		return errBoom
	}), errBoom)
	until(t, env, soon, "run once the transaction that cancelled it rolled back", func() bool { return got.count("due") == 1 })
}

func retry(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, func(_ context.Context, j jobs.Job) error {
		first := got.count(string(j.Payload)) == 1
		switch string(j.Payload) {
		case "once":
			if first {
				return errBoom
			}
		case "panics":
			if first {
				panic("conformance: a handler that panics")
			}
		case "always", "thrice":
			return errBoom
		}
		return nil
	})))
	once := enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("once"), MaxAttempts: 2})
	enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("panics"), MaxAttempts: 2})
	always := jobs.Job{Kind: "work", Payload: []byte("always"), MaxAttempts: 2, Unique: "u"}
	failed := enqueue(t, c, tenantA, always)
	enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("thrice"), MaxAttempts: 3})
	until(t, env, 2*soon, "tried twice each, and one three times", func() bool {
		return got.count("once") == 2 && got.count("panics") == 2 && got.count("always") == 2 && got.count("thrice") == 3
	})
	var at, thrice []time.Time
	for _, d := range got.all() {
		if string(d.Payload) == "thrice" {
			thrice = append(thrice, d.at)
		}
		if string(d.Payload) == "once" {
			if d.ID != once {
				t.Fatalf("an attempt has the id %s, want %s", d.ID, once)
			}
			at = append(at, d.at)
		}
	}
	if gap := at[1].Sub(at[0]); gap < 500*time.Millisecond {
		t.Fatalf("the second attempt came %s after the first, with no backoff", gap)
	}
	if first, second := thrice[1].Sub(thrice[0]), thrice[2].Sub(thrice[1]); second <= first {
		t.Fatalf("the backoff was %s after the first attempt and %s after the second, want it to grow", first, second)
	}
	if st, err := env.Provider.State(t.Context()); err != nil || st != kernel.Active {
		t.Fatalf("the provider is %s, %v after a handler panicked", st, err)
	}
	until(t, env, soon, "discarded, which frees the key", func() bool { return enqueue(t, c, tenantA, always) != failed })
	wantErr(t, "Cancel of a discarded job", c.Jobs.Cancel(as(t, tenantA), failed), jobs.ErrNotFound)
	env.Advance(soon)
	for _, payload := range []string{"once", "panics"} {
		if n := got.count(payload); n != 2 {
			t.Fatalf("the job %q ran %d times, want 2", payload, n)
		}
	}
	n := 0
	for _, d := range got.all() {
		if d.ID == failed {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("a job of two attempts ran %d times", n)
	}
}

func unowned(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work", "idle")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	for range 12 {
		enqueue(t, c, tenantA, jobs.Job{Kind: "idle", Payload: []byte("idle"), MaxAttempts: 1, Priority: jobs.MaxPriority})
	}
	enqueue(t, c, tenantB, jobs.Job{Kind: "work", Payload: []byte("work")})
	until(t, env, soon, "delivered past the jobs that no handler owns", func() bool { return got.count("work") == 1 })
	env.Advance(soon / 5)
	// ADR-045's replica case: the handler is on the other process alone.
	peer := env.Replica(t).Consumer(t, pluginOne, kinds("work", "idle")...)
	must(t, peer.Jobs.Handle(peer.Context, "idle", got.handler(env, nil)))
	until(t, env, 3*soon, "delivered by the process that has the handler", func() bool { return got.count("idle") == 12 })
}

func registrantLeaves(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	g, ended := newGate(t), make(chan struct{})
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, func(ctx context.Context, _ jobs.Job) error {
		g.begin()
		select {
		case <-ctx.Done():
			close(ended)
		case <-g.release:
			return errBoom
		}
		<-g.release
		return ctx.Err()
	})))
	id := enqueue(t, c, tenantA, jobs.Job{Kind: "work", MaxAttempts: 1})
	join := background(t, env, g)
	gone := make(chan struct{})
	ctx := t.Context()
	go func() {
		defer close(gone)
		_ = c.Fiber.Dispose(ctx)
		_ = c.Fiber.Await(ctx)
	}()
	wait(t, "told the handler that its registrant leaves", ended)
	select {
	case <-gone:
		t.Fatal("the registrant left while its handler ran")
	case <-time.After(100 * time.Millisecond):
	}
	g.let()
	wait(t, "gone once its handler returned", gone)
	join()
	peer := env.Replica(t).Consumer(t, pluginOne, kinds("work")...)
	must(t, peer.Jobs.Handle(peer.Context, "work", got.handler(env, nil)))
	until(t, env, soon, "run elsewhere, with the attempt not counted", func() bool { return len(got.all()) == 2 })
	if d := got.all()[1]; d.ID != id || d.tenant != tenantA {
		t.Fatalf("elsewhere ran %+v of %s, want the job %s of %s", d.Job, d.tenant, id, tenantA)
	}
}

func periodic(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	every := func(id string) jobs.Schedule {
		return jobs.Schedule{ID: id, Kind: "work", Cron: "* * * * *", Payload: []byte(id)}
	}
	a := as(t, tenantA)
	other := env.Consumer(t, pluginTwo, kinds("work")...)
	wantErr(t, "Schedule with no handle", other.Jobs.Schedule(other.Context, t.Context(), every("kept")), jobs.ErrRule4)
	for what, tc := range map[string]struct {
		s    jobs.Schedule
		want error
	}{
		"no id":                 {jobs.Schedule{Kind: "work", Cron: "* * * * *"}, jobs.ErrInvalidSpec},
		"no kind":               {jobs.Schedule{ID: "s", Cron: "* * * * *"}, jobs.ErrKindRequired},
		"no cron":               {jobs.Schedule{ID: "s", Kind: "work"}, jobs.ErrInvalidSpec},
		"a day that never is":   {jobs.Schedule{ID: "s", Kind: "work", Cron: "0 0 30 2 *"}, jobs.ErrInvalidSpec},
		"a kind not declared":   {jobs.Schedule{ID: "s", Kind: "none", Cron: "* * * * *"}, jobs.ErrKindUndeclared},
		"a cron of four fields": {jobs.Schedule{ID: "s", Kind: "work", Cron: "* * * *"}, jobs.ErrInvalidSpec},
	} {
		wantErr(t, "Schedule with "+what, c.Jobs.Schedule(c.Context, a, tc.s), tc.want)
	}
	must(t, c.Jobs.Schedule(c.Context, a, every("kept")))
	wantErr(t, "a second Schedule of one id", c.Jobs.Schedule(c.Context, a, every("kept")), jobs.ErrScheduleTaken)
	must(t, c.Jobs.Schedule(c.Context, as(t, tenantB), every("kept")))
	must(t, c.Jobs.Schedule(c.Context, t.Context(), every("kept"))) // of the platform, since c injects platformSql
	wantErr(t, "a second one of the platform", c.Jobs.Schedule(c.Context, t.Context(), every("kept")), jobs.ErrScheduleTaken)
	leaves := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, leaves.Jobs.Schedule(leaves.Context, a, every("gone")))
	deftest.Dispose(t, env.Root, leaves.Fiber)

	ran := func(tenant string) bool {
		return slices.ContainsFunc(got.all(), func(d delivery) bool { return d.tenant == tenant })
	}
	until(t, env, runs, "a run of each tenant and of the platform", func() bool { return ran(tenantA) && ran(tenantB) && ran("") })
	env.Advance(soon / 10)
	got.oncePerMinute(t)
	if n := got.count("kept"); n != len(got.all()) {
		t.Fatalf("a schedule ran after its registrant left: %v", got.all())
	}
}

func ownKinds(t *testing.T, env *Env) {
	var one, two inbox
	c1 := env.Consumer(t, pluginOne, kinds("work")...)
	c2 := env.Consumer(t, pluginTwo, kinds("work", "second")...)
	must(t, c1.Jobs.Handle(c1.Context, "work", one.handler(env, nil)))
	must(t, c2.Jobs.Handle(c2.Context, "work", two.handler(env, nil)))
	job := jobs.Job{Kind: "work", Unique: "u"}
	id1, id2 := enqueue(t, c1, tenantA, job), enqueue(t, c2, tenantA, job)
	until(t, env, soon, "delivered to both plugins", func() bool { return len(one.all()) > 0 && len(two.all()) > 0 })
	env.Advance(soon / 10)
	if a, b := one.all(), two.all(); len(a) != 1 || len(b) != 1 || a[0].ID != id1 || b[0].ID != id2 || id1 == id2 {
		t.Fatalf("one plugin's job reached the other: %v, %v", a, b)
	}

	a, job := as(t, tenantA), jobs.Job{Kind: "second"} // the other plugin's
	_, err := c1.Jobs.Enqueue(a, job)
	wantErr(t, "Enqueue of a kind not declared", err, jobs.ErrKindUndeclared)
	err = c1.InTx(a, func(tx sql.Tx) error { _, err := c1.Jobs.EnqueueTx(tx, job); return err })
	wantErr(t, "EnqueueTx of a kind not declared", err, jobs.ErrKindUndeclared)
	wantErr(t, "Handle of a kind not declared", c1.Jobs.Handle(c1.Context, "second", one.handler(env, nil)), jobs.ErrKindUndeclared)
}

func leadership(t *testing.T, env *Env) {
	var got inbox
	peer := env.Replica(t)
	every := jobs.Schedule{ID: "every", Kind: "work", Cron: "* * * * *"}
	leads := map[*Env]func() bool{}
	for _, e := range []*Env{env, peer} {
		c := e.Consumer(t, pluginOne, kinds("work")...)
		must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
		must(t, c.Jobs.Schedule(c.Context, as(t, tenantA), every))
		leads[e] = func() bool { ok, err := c.Jobs.Leader(t.Context()); return ok && err == nil }
	}
	until(t, env, soon, "one leader", func() bool { return leads[env]() != leads[peer]() })
	first, next := env, peer
	if leads[peer]() {
		first, next = peer, env
	}
	// A minute passes with both processes alive: only the leader makes its run.
	until(t, first, runs, "a run made with two processes", func() bool { return len(got.all()) > 0 })
	first.Advance(soon / 10)
	got.oncePerMinute(t)
	before := len(got.all())
	deftest.Dispose(t, first.Root, first.Provider)
	until(t, next, soon, "led by the process that stayed", leads[next])
	until(t, next, runs, "a run made by the new leader", func() bool { return len(got.all()) > before })
	next.Advance(soon / 10)
	got.oncePerMinute(t)
}

func purge(t *testing.T, env *Env) {
	var got inbox
	c1, c2 := env.Consumer(t, pluginOne, kinds("work", "hold")...), env.Consumer(t, pluginTwo, kinds("work")...)
	g := newGate(t)
	must(t, c1.Jobs.Handle(c1.Context, "hold", func(ctx context.Context, _ jobs.Job) error { return g.hold(ctx) }))
	then := func(_ context.Context, j jobs.Job) error {
		if string(j.Payload) == "fails" {
			return errBoom
		}
		return nil
	}
	later := env.Now().Add(time.Hour)
	owners := []struct {
		c              *Consumer
		scope, tenant  string
		waits, retries string
	}{{c: c1, scope: pluginOne, tenant: tenantA}, {c: c1, scope: pluginOne, tenant: tenantB}, {c: c2, scope: pluginTwo, tenant: tenantA}}
	must(t, c1.Jobs.Handle(c1.Context, "work", got.handler(env, then)))
	must(t, c2.Jobs.Handle(c2.Context, "work", got.handler(env, then)))
	for i := range owners {
		o := &owners[i]
		enqueue(t, o.c, o.tenant, jobs.Job{Kind: "work", Payload: []byte("completes")})
		enqueue(t, o.c, o.tenant, jobs.Job{Kind: "work", Payload: []byte("fails"), MaxAttempts: 1})
		o.retries = enqueue(t, o.c, o.tenant, jobs.Job{Kind: "work", Payload: []byte("fails"), MaxAttempts: 9})
		o.waits = enqueue(t, o.c, o.tenant, jobs.Job{Kind: "work", Payload: []byte("waits"), RunAt: later})
		must(t, o.c.Jobs.Cancel(as(t, o.tenant), enqueue(t, o.c, o.tenant, jobs.Job{Kind: "work", RunAt: later})))
	}
	until(t, env, soon, "tried", func() bool { return got.count("completes") == 3 && got.count("fails") >= 6 })
	held := enqueue(t, c1, tenantA, jobs.Job{Kind: "hold"})
	join := background(t, env, g)

	if err := env.Purge(t.Context(), pluginOne); err == nil {
		t.Fatal("a purge with no handle was accepted")
	}
	must(t, env.Purge(as(t, tenantA), pluginOne))
	g.let()
	join()
	a := as(t, tenantA)
	for what, id := range map[string]string{"waits": owners[0].waits, "is retried": owners[0].retries, "ran": held} {
		wantErr(t, "Cancel of a purged job that "+what, c1.Jobs.Cancel(a, id), jobs.ErrNotFound)
	}
	for _, o := range owners[1:] {
		must(t, o.c.Jobs.Cancel(as(t, o.tenant), o.retries))
		must(t, o.c.Jobs.Snooze(as(t, o.tenant), o.waits, env.Now()))
	}
	until(t, env, soon, "delivered to the others", func() bool { return got.count("waits") == 2 })
	drained(t, env, false, "with the jobs of another plugin and of another tenant")
	for _, o := range owners[1:] {
		must(t, env.Purge(as(t, o.tenant), o.scope))
	}
	drained(t, env, true, "after a purge of the others, so the first purge left no job in any state")
}

func drain(t *testing.T, env *Env) {
	var got inbox
	drained(t, env, true, "of an empty store")
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	enqueue(t, c, tenantA, jobs.Job{Kind: "work", RunAt: env.Now().Add(2 * time.Second)})
	drained(t, env, false, "with a job that waits")
	until(t, env, soon, "delivered", func() bool { return len(got.all()) == 1 })
	env.Advance(soon / 10)
	drained(t, env, false, "with a final job")
	if ok, err := c.Jobs.Drained(t.Context()); err != nil || ok {
		t.Fatalf("Drained() of the view = %v, %v; want what the launcher is told", ok, err)
	}

	// The provider that leaves holds a final job; its replica leaves after a purge.
	peer := env.Replica(t)
	deftest.Dispose(t, env.Root, env.Provider)
	if ok, err := env.Disposed(); err != nil || ok {
		t.Fatalf("Drained() from the disposer with a final job = %v, %v; want false", ok, err)
	}
	must(t, peer.Purge(as(t, tenantA), pluginOne))
	deftest.Dispose(t, peer.Root, peer.Provider)
	if ok, err := peer.Disposed(); err != nil || !ok {
		t.Fatalf("Drained() from the disposer of an empty store = %v, %v; want true", ok, err)
	}
}

func platform(t *testing.T, env *Env) {
	var got inbox
	c := env.Consumer(t, pluginOne, kinds("work")...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, func(ctx context.Context, j jobs.Job) error {
		if string(j.Payload) == "snoozes" && got.count("snoozes") == 1 {
			return c.Jobs.Snooze(ctx, j.ID, env.Now().Add(time.Second))
		}
		return nil
	})))
	write := func(end error, all ...jobs.Job) (ids []string) {
		t.Helper()
		// The handle of the context is not the transaction's, which has none.
		err := c.PlatformTx(as(t, tenantA), func(tx sql.Tx) error {
			for _, j := range all {
				id, err := c.Jobs.EnqueueTx(tx, j)
				if err != nil {
					return err
				}
				ids = append(ids, id)
			}
			return end
		})
		if !errors.Is(err, end) {
			t.Fatalf("EnqueueTx in a platformSql transaction = %v, want %v", err, end)
		}
		return ids
	}
	write(errBoom, jobs.Job{Kind: "work", Payload: []byte("dropped")})
	drained(t, env, true, "after a rollback")

	unique := jobs.Job{Kind: "work", Unique: "u", Payload: []byte("unique")}
	ids := write(nil, unique, unique, jobs.Job{Kind: "work", Payload: []byte("snoozes")})
	if ids[0] != ids[1] {
		t.Errorf("the key gave %s and then %s", ids[0], ids[1])
	}
	if id := enqueue(t, c, tenantA, unique); id == ids[0] {
		t.Error("the platform and a tenant share a key")
	}
	until(t, env, soon, "all run", func() bool { return got.count("unique") == 2 && got.count("snoozes") == 2 })
	for _, d := range got.all() {
		if ours := d.ID == ids[0] || d.ID == ids[2]; ours != (d.tenant == "") {
			t.Errorf("the job %s ran under the handle %q", d.ID, d.tenant)
		}
	}
	if got.count("dropped") != 0 {
		t.Error("a job of a rolled back transaction ran")
	}

	later := jobs.Job{Kind: "work", Payload: []byte("later"), RunAt: env.Now().Add(time.Hour)}
	ids = write(nil, later, later, later, later)
	wantErr(t, "Cancel of a job of the platform by a tenant", c.Jobs.Cancel(as(t, tenantA), ids[0]), jobs.ErrNotFound)
	must(t, c.Jobs.Cancel(t.Context(), ids[0]))
	must(t, c.InTx(as(t, tenantA), func(tx sql.Tx) error {
		wantErr(t, "CancelTx of a job of the platform by a tenant", c.Jobs.CancelTx(tx, ids[3]), jobs.ErrNotFound)
		return nil
	}))
	must(t, c.PlatformTx(as(t, tenantA), func(tx sql.Tx) error { return c.Jobs.CancelTx(tx, ids[3]) }))
	wantErr(t, "Cancel of a job of the platform that a transaction cancelled", c.Jobs.Cancel(t.Context(), ids[3]), jobs.ErrNotFound)
	must(t, c.Jobs.Snooze(t.Context(), ids[1], env.Now()))
	until(t, env, soon, "the one that was brought forward run", func() bool { return got.count("later") == 1 })
	must(t, env.Purge(as(t, tenantA), pluginOne))
	must(t, c.Jobs.Snooze(t.Context(), ids[2], env.Now().Add(time.Hour))) // the purge of a tenant leaves it
	must(t, env.Purge(as(t, tenants.Platform), pluginOne))
	drained(t, env, true, "after a purge of the tenant and one of the platform")
}

func limit(t *testing.T, env *Env) {
	const class = durable.QueueReconcile // of every kind of the suite but report
	var got inbox
	c := env.Consumer(t, pluginOne, append(kinds("work"), report)...)
	must(t, c.Jobs.Handle(c.Context, "work", got.handler(env, nil)))
	must(t, c.Jobs.Handle(c.Context, "report", got.handler(env, nil)))
	a := as(t, tenantA)
	wantErr(t, "Limit with no handle", c.Jobs.Limit(t.Context(), class, 0), jobs.ErrTenantRequired)
	wantErr(t, "Limit of no class", c.Jobs.Limit(a, "none", 0), jobs.ErrInvalidSpec)
	wantErr(t, "Limit below every rate", c.Jobs.Limit(a, class, jobs.DefaultRate-1), jobs.ErrInvalidSpec)

	must(t, c.Jobs.Limit(a, class, 0))
	paused := enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("paused"), MaxAttempts: 1})
	enqueue(t, c, tenantA, jobs.Job{Kind: "report", Payload: []byte("free")})
	enqueue(t, c, tenantB, jobs.Job{Kind: "work", Payload: []byte("free")})
	must(t, c.PlatformTx(t.Context(), func(tx sql.Tx) error {
		_, err := c.Jobs.EnqueueTx(tx, jobs.Job{Kind: "work", Payload: []byte("free")})
		return err
	}))
	until(t, env, soon, "run for another class, another tenant and the platform", func() bool { return got.count("free") == 3 })
	env.Advance(soon / 10)
	if n := got.count("paused"); n != 0 {
		t.Fatalf("a rate of 0 started %d jobs", n)
	}

	must(t, c.Jobs.Limit(a, class, jobs.DefaultRate))
	must(t, c.Jobs.Snooze(a, paused, env.Now())) // and not after what is left of its minute
	until(t, env, soon, "run once the limit is gone, with no attempt used", func() bool { return got.count("paused") == 1 })

	must(t, c.Jobs.Limit(a, class, 2))
	for range 4 {
		enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("paced")})
	}
	until(t, env, soon, "two run at once", func() bool { return got.count("paced") >= 2 })
	env.Advance(soon / 10)
	if n := got.count("paced"); n != 2 {
		t.Fatalf("a rate of 2 a minute started %d jobs at once", n)
	}
}

func trees(t *testing.T, env *Env) {
	c := env.Consumer(t, pluginOne, kinds("work")...)
	got := map[string]*inbox{tenantA: {}, tenantB: {}}
	copyIn := func(tenant string) *Consumer {
		t.Helper()
		in := c.Copy(t, tenant)
		if err := in.Jobs.Handle(in.Context, "work", got[tenant].handler(env, nil)); err != nil {
			t.Fatalf("Handle in the tree of %s = %v", tenant, err)
		}
		wantErr(t, "a second Handle in the tree", in.Jobs.Handle(in.Context, "work", got[tenant].handler(env, nil)), jobs.ErrKindTaken)
		return in
	}
	copyIn(tenantA)
	b := copyIn(tenantB)
	for tenant := range got {
		enqueue(t, c, tenant, jobs.Job{Kind: "work", Payload: []byte("first")})
	}
	until(t, env, soon, "handled in each tree", func() bool { return got[tenantA].count("first") > 0 && got[tenantB].count("first") > 0 })

	deftest.Dispose(t, env.Root, b.Fiber)
	enqueue(t, c, tenantB, jobs.Job{Kind: "work", Payload: []byte("waits")})
	enqueue(t, c, tenantA, jobs.Job{Kind: "work", Payload: []byte("next")})
	until(t, env, soon, "handled beside a tree with no copy", func() bool { return got[tenantA].count("next") > 0 })
	env.Advance(soon / 10)
	copyIn(tenantB)
	until(t, env, 2*soon, "handled once the copy is back", func() bool { return got[tenantB].count("waits") > 0 })
	for tenant, in := range got {
		for _, d := range in.all() {
			if d.tenant != tenant {
				t.Errorf("the copy in the tree of %s got the job %q of %s", tenant, d.Payload, d.tenant)
			}
		}
		if n := len(in.all()); n != 2 {
			t.Errorf("the copies in the tree of %s ran %d jobs, want 2", tenant, n)
		}
	}
}

func released(t *testing.T, env *Env) {
	c := env.Consumer(t, pluginOne, kinds("work")...)
	h := func(context.Context, jobs.Job) error { return nil }
	deftest.Dispose(t, env.Root, env.Provider)
	wantErr(t, "the key after release", deftest.ReadError(func() { jobs.Key.Of(c.Context) }), kernel.ErrInactive)
	a, job := as(t, tenantA), jobs.Job{Kind: "work"}
	_, err := c.Jobs.Enqueue(a, job)
	wantErr(t, "Enqueue after release", err, kernel.ErrInactive)
	err = c.InTx(a, func(tx sql.Tx) error { _, err := c.Jobs.EnqueueTx(tx, job); return err })
	wantErr(t, "EnqueueTx after release", err, kernel.ErrInactive)
	wantErr(t, "Handle after release", c.Jobs.Handle(c.Context, "work", h), kernel.ErrInactive)
	s := jobs.Schedule{ID: "s", Kind: "work", Cron: "* * * * *"}
	wantErr(t, "Schedule after release", c.Jobs.Schedule(c.Context, a, s), kernel.ErrInactive)
	wantErr(t, "Cancel after release", c.Jobs.Cancel(a, "1"), kernel.ErrInactive)
	wantErr(t, "CancelTx after release", c.InTx(a, func(tx sql.Tx) error { return c.Jobs.CancelTx(tx, "1") }), kernel.ErrInactive)
	wantErr(t, "Snooze after release", c.Jobs.Snooze(a, "1", env.Now()), kernel.ErrInactive)
	wantErr(t, "Limit after release", c.Jobs.Limit(a, durable.QueueReconcile, 0), kernel.ErrInactive)
	_, err = c.Jobs.Leader(t.Context())
	wantErr(t, "Leader after release", err, kernel.ErrInactive)
}
