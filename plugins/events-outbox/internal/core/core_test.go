// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestValidate(t *testing.T) {
	for retain, ok := range map[time.Duration]bool{0: false, -time.Minute: false, minRetain - 1: false, minRetain: true, time.Hour: true} {
		if err := Validate(&Config{Retain: retain}); (err == nil) != ok {
			t.Errorf("retain %s: %v", retain, err)
		}
	}
}

func TestBackoffGrowsToItsBound(t *testing.T) {
	last := time.Duration(0)
	for n := range 100 {
		d := backoff(n)
		if d < last || d <= 0 || d > maxBackoff {
			t.Fatalf("the wait %d is %s after %s", n, d, last)
		}
		last = d
	}
}

// partMint refuses one tenant, as a site does that no longer has it.
type partMint struct {
	site    tenants.Mint
	refused string
	asked   int
}

func (m *partMint) Mint(tenant string) (tenants.Handle, error) {
	if tenant == m.refused {
		m.asked++
		return tenants.Handle{}, errors.New("no such tenant")
	}
	return m.site.Mint(tenant)
}

// onDSN mounts a row with the subscriber h on an outbox of its own, and starts no loop of it.
func onDSN(t *testing.T, h events.Handler) (*row, *partMint, *jobsfake.Fake, *sqlfake.Bundle, *kernel.Fiber) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	db := sqlfake.New(t)
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: events.OutboxName, Owned: []durable.Namespace{events.Outbox}}); err != nil {
		t.Fatal(err)
	}
	fake, jobsPlugin := jobsfake.New()
	_, tenantsPlugin := tenantsfake.New()
	mint := &partMint{refused: "tenant-a"}
	r := &row{cfg: Config{Retain: minRetain}, log: slog.New(slog.DiscardHandler), mint: mint, wake: make(chan struct{}, 1), live: map[liveKey]*subscriber{}, last: map[string]string{}, offers: map[string]time.Time{}}
	root := kerneltest.New(t)
	kerneltest.Mount(root, db.Plugin, jobsPlugin, tenantsPlugin)
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: ID,
		Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(jobs.Key), kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			r.act, r.drv, r.jobs, mint.site = c, driver.DriverKey.Of(c), jobs.Key.Of(c), tenants.MintKey.Of(c)
			r.done = metrics.For(c).Counter("aiops_events_deliver_total", "The deliveries of an event to a subscriber.", "outcome")
			err := r.jobs.Handle(c, deliverKind, r.deliver)
			if h != nil {
				err = errors.Join(err, r.add(c, liveKey{"", topicKey{"reader", "work"}}, h))
			}
			return err
		}}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r, mint, fake, db, f
}

func accept(context.Context, events.Event) error { return nil }

// TestPassOnDSN runs single passes of the relay: one sweeps what is past its retention and
// that no subscriber waits for, and a tenant that fails holds up no other.
func TestPassOnDSN(t *testing.T) {
	r, mint, fake, _, _ := onDSN(t, accept)
	emit := func(tenant, topic string) {
		t.Helper()
		if err := r.drv.InTx(tenantsfake.As(t.Context(), tenant), func(tx sql.Tx) error {
			_, err := r.drv.Pgx(tx).Exec(t.Context(), "SELECT events_outbox.emit('writer', $1, 'x')", topic)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	text := func(query string) (out string) {
		t.Helper()
		got, err := collect[cell](t.Context(), r, query)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range got {
			out += s.V + ";"
		}
		return out
	}
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		emit(tenant, "work")
		emit(tenant, "nobody")
	}
	p := &pass{row: r, swept: time.Now(), failed: map[string]time.Time{}}
	for range 2 {
		if err := p.run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := text("SELECT tenant_id || ' ' || scope || ' ' || topic FROM events_outbox.subscription ORDER BY 1"); got != "tenant-b reader work;" {
		t.Errorf("subscriptions beside a tenant that fails: %q", got)
	}
	if held := fake.Held(); len(held) != 1 || held[0].Tenant != "tenant-b" || held[0].Job.Kind != deliverKind {
		t.Errorf("jobs beside a tenant that fails: %+v", held)
	}
	if mint.asked != 1 {
		t.Errorf("two passes asked %d times for a tenant that fails, which waits", mint.asked)
	}

	// The sweep is due, and nothing is past the retention, then everything is.
	const left = "SELECT tenant_id || ' ' || topic FROM events_outbox.outbox ORDER BY 1"
	for _, c := range []struct {
		retain time.Duration
		want   string
	}{{time.Hour, "tenant-a nobody;tenant-a work;tenant-b nobody;tenant-b work;"}, {0, "tenant-a work;tenant-b work;"}} {
		p.cfg.Retain, p.swept = c.retain, time.Now().Add(-sweepEvery)
		if err := p.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := text(left); got != c.want {
			t.Errorf("events after a sweep with a retention of %s: %q, want %q", c.retain, got, c.want)
		}
	}
}

// TestAttemptGoesOnOnDSN: an attempt goes on to the events behind its own, a few at a time, each
// with a job of its own that waits and names the attempt that has the subscription, also when
// that is one which took over. An event that fails ends the attempt, is tried again by its own
// job, and those before it are acknowledged.
func TestAttemptGoesOnOnDSN(t *testing.T) {
	const all, bad = 25, 5
	var fake *jobsfake.Fake
	var calls []int64
	var r *row
	r, _, fake, _, _ = onDSN(t, func(_ context.Context, e events.Event) error {
		calls = append(calls, e.Seq)
		running, waiting := "", 0
		for _, h := range fake.Held() {
			if h.State == jobsfake.Running {
				running = h.Job.ID
			}
		}
		for _, h := range fake.Held() {
			if h.State != jobsfake.Waiting {
				continue
			}
			var w struct {
				Seq   int64
				After []string
			}
			if err := json.Unmarshal(h.Job.Payload, &w); err != nil || w.Seq > e.Seq && !slices.Contains(w.After, running) {
				t.Errorf("at event %d of the attempt %s a job waits for %+v, %v", e.Seq, running, w, err)
			}
			waiting++
		}
		if e.Seq == 3 && waiting < 5 {
			t.Errorf("%d jobs wait beside an attempt with a backlog", waiting)
		}
		if e.Seq == bad && len(calls) == bad {
			return errors.New("the first time")
		}
		return nil
	})
	emitted(t, r, all)
	acked := func(want string) {
		t.Helper()
		if got, err := collect[cell](t.Context(), r, "SELECT acked_through::text FROM events_outbox.subscription"); err != nil || len(got) != 1 || got[0].V != want {
			t.Errorf("acknowledged through %v, %v, want %s", got, err, want)
		}
	}
	fake.Advance(time.Since(fake.Now())) // the relay has just moved the first job to now
	for _, want := range []string{"4", "25"} {
		if _, err := fake.RunDue(t.Context()); err != nil {
			t.Fatal(err)
		}
		acked(want)
		fake.Advance(30 * time.Second) // past the wait of the event that failed, and within a claim
	}
	for i, seq := range calls {
		if want := int64(i + 1); i < bad && seq != want || i >= bad && seq != want-1 {
			t.Fatalf("the events came as %v", calls)
		}
	}
	for _, h := range fake.Held() {
		if h.State == jobsfake.Waiting || h.State == jobsfake.Running {
			t.Errorf("the job %s is left: %+v", h.Job.ID, h)
		}
	}
	if len(calls) != all+1 || len(fake.Held()) != all {
		t.Errorf("%d calls and %d jobs for %d events, one of which failed once", len(calls), len(fake.Held()), all)
	}
}

// emitted commits n events of tenant-b to the subscriber of r, has the relay enqueue the job of
// the first, and returns the context of the tenant.
func emitted(t *testing.T, r *row, n int) context.Context {
	t.Helper()
	ctx := tenantsfake.As(t.Context(), "tenant-b")
	if err := r.drv.InTx(ctx, func(tx sql.Tx) error {
		_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.emit('writer', 'work', 'x') FROM generate_series(1, $1)", n)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p := &pass{row: r, swept: time.Now(), failed: map[string]time.Time{}}
	if err := p.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	return ctx
}

// lateResults is a provider of jobs that writes the end of an attempt after a while, as River
// does: until then the job late is running.
type lateResults struct {
	jobs.Jobs
	late string
}

func (l lateResults) Snooze(ctx context.Context, id string, until time.Time) error {
	if id == l.late {
		return jobs.ErrRunning
	}
	return l.Jobs.Snooze(ctx, id, until)
}

// The job that takes over from an attempt which has ended here goes on at once, though the
// provider of jobs still says that the attempt runs.
func TestAnAttemptThatEndedHoldsUpNoneOnDSN(t *testing.T) {
	var calls []int64
	r, _, fake, _, _ := onDSN(t, func(_ context.Context, e events.Event) error {
		if calls = append(calls, e.Seq); len(calls) == 2 {
			return errors.New("the first time")
		}
		return nil
	})
	ctx := emitted(t, r, 3)
	waiting := func() (out []jobs.Job) {
		for _, h := range fake.Held() {
			if h.State == jobsfake.Waiting {
				out = append(out, h.Job)
			}
		}
		return out
	}
	first := waiting()[0]
	r.jobs = lateResults{r.jobs, first.ID}
	if err := errors.Join(r.deliver(ctx, first), r.jobs.Cancel(ctx, first.ID)); err != nil {
		t.Fatal(err)
	}
	if err := r.deliver(ctx, waiting()[0]); err != nil || !slices.Equal(calls, []int64{1, 2, 2, 3}) {
		t.Errorf("the attempt after one that ended = %v, and the events came as %v", err, calls)
	}
}

// heldBriefly is a provider of jobs in which a process holds the job held for a moment without
// running it, as one does that has no handler for it: the next calls say that it runs.
type heldBriefly struct {
	jobs.Jobs
	held  string
	calls int
}

func (h *heldBriefly) Snooze(ctx context.Context, id string, until time.Time) error {
	if id == h.held && h.calls > 0 {
		h.calls--
		return jobs.ErrRunning
	}
	return h.Jobs.Snooze(ctx, id, until)
}

// The job that takes over from an attempt which has ended on another process goes on at once,
// though some process holds the job of that attempt for a moment: given back, it would have to
// be found again, and each such meeting holds the subscription up for seconds.
func TestAJobThatIsHeldBrieflyHoldsUpNoneOnDSN(t *testing.T) {
	var calls []int64
	r, _, _, _, _ := onDSN(t, func(_ context.Context, e events.Event) error {
		calls = append(calls, e.Seq)
		return nil
	})
	ctx := emitted(t, r, 3)
	r.jobs = &heldBriefly{r.jobs, "1000", 2}
	w := work{Event: "1", Seq: 1, Subscription: subscription(t, r), After: []string{"1000"}}
	if err := r.deliver(ctx, w.job(time.Time{})); err != nil || !slices.Equal(calls, []int64{1, 2, 3}) {
		t.Errorf("the attempt after one that ended elsewhere = %v, and the events came as %v", err, calls)
	}
}

// meanwhile is a provider of jobs on which the attempt of the job id, on another process, goes on to
// its end between the look at the head of the subscription and the answer that it runs no more.
type meanwhile struct {
	jobs.Jobs
	id   string
	ends func() error
}

func (m meanwhile) Snooze(ctx context.Context, id string, until time.Time) error {
	if id == m.id {
		if err := m.ends(); err != nil {
			return err
		}
		return jobs.ErrNotFound
	}
	return m.Jobs.Snooze(ctx, id, until)
}

// An event that the attempt before acknowledged after this one looked at the subscription is not
// delivered again, behind those that came after it.
func TestAnEventThatWasTakenMeanwhileIsNotDeliveredOnDSN(t *testing.T) {
	var calls []int64
	r, _, _, _, _ := onDSN(t, func(_ context.Context, e events.Event) error {
		calls = append(calls, e.Seq)
		return nil
	})
	ctx, on := emitted(t, r, 3), subscription(t, r)
	r.jobs = meanwhile{r.jobs, "1000", func() error {
		return r.drv.InTx(ctx, func(tx sql.Tx) error {
			_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.ack($1::uuid, n) FROM unnest(ARRAY[1, 2]::bigint[]) AS n", on)
			return err
		})
	}}
	w := work{Event: "1", Seq: 1, Subscription: on, After: []string{"1000"}}
	if err := r.deliver(ctx, w.job(time.Time{})); err != nil || len(calls) != 0 {
		t.Errorf("the attempt after one that took its event = %v, and the events came as %v, want none", err, calls)
	}
}

// An unload of the row can write nothing more, whether it begins in the handler or in the
// acknowledgement: the events of the batch come again, which is no warning. Nor is it one that
// a handler returns with its context as its own plugin unloads.
func TestAnUnloadWarnsOfNothingOnDSN(t *testing.T) {
	for _, in := range []string{"the handler", "the acknowledgement", "the handler of a subscriber that leaves alone"} {
		t.Run(in, func(t *testing.T) {
			var log strings.Builder
			var leaves *kernel.Fiber
			var act *kernel.Context
			unload := sync.OnceValue(func() error {
				if err := leaves.Dispose(context.Background()); err != nil {
					return err
				}
				<-act.Std().Done()
				return nil
			})
			handler := func(ctx context.Context, e events.Event) error {
				if in != "the acknowledgement" && e.Seq == 3 { // of the second batch, the events of which have jobs
					if err := unload(); err != nil || act.Std().Err() == nil {
						return errors.New("no unload began")
					}
					if in != "the handler" {
						<-ctx.Done()
						return ctx.Err()
					}
				}
				return nil
			}
			alone := in == "the handler of a subscriber that leaves alone"
			mounted := handler
			if alone {
				mounted = nil
			}
			r, _, _, _, f := onDSN(t, mounted)
			leaves, act = f, r.act
			if alone {
				root := kerneltest.New(t)
				leaves = root.Plugin(kernel.Define(kernel.Plugin{ID: "reader", Apply: func(c *kernel.Context, _ any) error {
					act = c
					return r.add(c, liveKey{"", topicKey{"reader", "work"}}, handler)
				}}), nil)
				if err := leaves.Await(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if in == "the acknowledgement" {
				r.jobs = cancelling{r.jobs, unload}
			}
			r.log = slog.New(slog.NewTextHandler(&log, nil))
			ctx := emitted(t, r, 5)
			leave, ok := r.act.Enter() // as the provider of jobs holds the registrant of a handler
			if !ok {
				t.Fatal("the row is not active")
			}
			err := r.deliver(ctx, work{Event: "1", Seq: 1, Subscription: subscription(t, r)}.job(time.Time{}))
			leave()
			if err := errors.Join(err, leaves.Await(t.Context())); err != nil {
				t.Error(err)
			}
			if act.Std().Err() == nil {
				t.Error("no unload began")
			}
			if log.Len() > 0 {
				t.Errorf("an unload logged\n%s", log.String())
			}
		})
	}
}

// cancelling is a provider of jobs that calls first before a job ends in a transaction.
type cancelling struct {
	jobs.Jobs
	first func() error
}

func (c cancelling) CancelTx(tx sql.Tx, id string) error {
	if err := c.first(); err != nil {
		return err
	}
	return c.Jobs.CancelTx(tx, id)
}

// subscription is the id of the one subscription.
func subscription(t *testing.T, r *row) string {
	t.Helper()
	got, err := collect[cell](t.Context(), r, "SELECT id::text FROM events_outbox.subscription")
	if err != nil || len(got) != 1 {
		t.Fatalf("the subscriptions are %v, %v", got, err)
	}
	return got[0].V
}

// cell is a row of one column.
type cell struct{ V string }

// A process that has no live subscriber offers a job for longer than another process takes to
// look for jobs, whenever it comes anew, and keeps an old one back for longer.
func TestElsewhere(t *testing.T) {
	r, now := &row{offers: map[string]time.Time{}}, time.Now()
	made := now
	for _, step := range []struct {
		after, age time.Duration
		id         string
		want       time.Duration
	}{
		{0, 0, "a", 0}, {offered - 1, 0, "a", 0}, {1, 0, "a", withheld}, // as when nobody has the subscriber
		{time.Second, 0, "a", 0}, {offered, 0, "a", withheld}, // a relay brought it forward
		{withheld, 0, "a", 0}, {3*offered + 1, 0, "a", 0}, // another process had it meanwhile
		{offered, 25 * time.Second, "a", 2 * withheld},
		{0, time.Hour, "b", 0}, {offered, time.Hour, "b", longest},
	} {
		now = now.Add(step.after)
		if made = now.Add(-step.age); step.age == 0 {
			made = now.Add(time.Minute) // the claim of an attempt that goes on to the event
		}
		if got := r.elsewhere(now, step.id, made); got != step.want {
			t.Errorf("the job %s, made %s ago, waits %s after %s more, want %s", step.id, step.age, got, step.after, step.want)
		}
	}
	if r.elsewhere(now.Add(time.Hour), "c", made); len(r.offers) != 1 {
		t.Errorf("offers that are long over are kept: %v", r.offers)
	}
}

// The job of the next event is due as soon as the attempt that enqueued it commits, and may
// run before that attempt has left the subscription. It must not wait out a claim then.
func TestJobThatMeetsTheAttemptBeforeIt(t *testing.T) {
	k := topicKey{"reader", "work"}
	r := &row{live: map[liveKey]*subscriber{{"", k}: {running: map[string]context.CancelFunc{"s": func() {}}}}}
	if s, _, _, _, wait := r.begin(t.Context(), work{Subscription: "s"}, "2", k); s != nil || wait > 2*time.Second {
		t.Errorf("a job whose subscription is at work gets the subscriber %v and waits %s, want none and a second or two", s, wait)
	}
}

// TestCallsReadNoBacklogOnDSN: what the relay and a delivery ask of the outbox reads the event
// that it is about and not the thousands beside it, acknowledged ones that the sweep has not
// taken yet and ones that wait. Otherwise a subscription at 100 events a second falls behind,
// and further with each event that it is behind. PostgreSQL knows nothing of the tables at
// first, as before the first autovacuum, and has their statistics then.
func TestCallsReadNoBacklogOnDSN(t *testing.T) {
	r, _, _, db, _ := onDSN(t, accept)
	const held, acked = 20000, 10000
	ctx := tenantsfake.As(t.Context(), "tenant-b")
	admin, err := pgx.Connect(t.Context(), db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	var id string
	if err := admin.QueryRow(t.Context(), `WITH s AS (INSERT INTO events_outbox.subscriber VALUES ('reader', 'work')),
		n AS (INSERT INTO events_outbox.tenant_seq VALUES ('tenant-b', $1)),
		o AS (INSERT INTO events_outbox.outbox (tenant_id, seq, scope, topic, payload) SELECT 'tenant-b', n, 'writer', 'work', 'x' FROM generate_series(1, $1) n)
		INSERT INTO events_outbox.subscription (tenant_id, scope, topic, acked_through) VALUES ('tenant-b', 'reader', 'work', $2) RETURNING id::text`, held, acked).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// read is how many events call reads. The counts of a session go on over its transactions.
	read := func(do func(context.Context, func(sql.Tx) error) error, call func(tx sql.Tx) error) (n int64) {
		t.Helper()
		if err := do(ctx, func(tx sql.Tx) error {
			var before, after int64
			count := func(n *int64) error {
				return r.drv.Pgx(tx).QueryRow(ctx, "SELECT seq_tup_read + idx_tup_fetch FROM pg_stat_xact_all_tables WHERE relid = 'events_outbox.outbox'::regclass").Scan(n)
			}
			err := errors.Join(count(&before), call(tx), count(&after))
			n = after - before
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for at, stats := range []string{"without statistics", "with statistics"} {
		seq := int64(acked + 1 + at)
		for what, n := range map[string]int64{
			"next": read(r.drv.InTx, func(tx sql.Tx) error {
				got, err := r.next(ctx, tx, id, ahead)
				if err == nil && (len(got) != ahead || got[0].event.Seq != seq) {
					t.Errorf("the next events are %+v, want %d from %d", got, ahead, seq)
				}
				return err
			}),
			"missing": read(r.drv.Maintain, func(tx sql.Tx) error {
				_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT * FROM events_outbox.missing()")
				return err
			}),
			"due": read(r.drv.Maintain, func(tx sql.Tx) error {
				_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT * FROM events_outbox.due(ARRAY['reader'], ARRAY['work'])")
				return err
			}),
			"ack": read(r.drv.InTx, func(tx sql.Tx) error {
				_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.ack($1::uuid, $2)", id, seq)
				return err
			}),
		} {
			t.Logf("%s, %s reads %d events", stats, what, n)
			if n > 10 {
				t.Errorf("%s, %s reads %d events of %d", stats, what, n, held)
			}
		}
		if _, err := admin.Exec(t.Context(), "ANALYZE"); err != nil {
			t.Fatal(err)
		}
	}
	// A subscriber whose topic has no event has no subscription, so each pass asks for its first
	// event again, and one may subscribe to a topic with one event in thousands. The planner
	// takes a topic for a common one where the statistics name few.
	if _, err := admin.Exec(t.Context(), "INSERT INTO events_outbox.subscriber VALUES ('quiet', 'none'), ('other', 'nothing')"); err != nil {
		t.Fatal(err)
	}
	missing := func(tx sql.Tx) error {
		_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT * FROM events_outbox.missing()")
		return err
	}
	if n := read(r.drv.Maintain, missing); n > 10 {
		t.Errorf("missing reads %d events for two topics with none", n)
	}
	// Nothing waits, so drained asks for the subscriptions to make.
	if _, err := admin.Exec(t.Context(), "UPDATE events_outbox.subscription SET acked_through = $1", held); err != nil {
		t.Fatal(err)
	}
	if n := read(r.drv.Maintain, func(tx sql.Tx) (err error) {
		var drained bool
		if err = r.drv.Pgx(tx).QueryRow(ctx, "SELECT events_outbox.drained()").Scan(&drained); err == nil && !drained {
			err = errors.New("the outbox is not drained")
		}
		return err
	}); n > 10 {
		t.Errorf("drained reads %d events of an outbox in which none waits", n)
	}
	if _, err := admin.Exec(t.Context(), `WITH l AS (INSERT INTO events_outbox.subscriber VALUES ('rare', 'rare'))
		UPDATE events_outbox.outbox SET topic = 'rare' WHERE seq = $1`, acked); err != nil {
		t.Fatal(err)
	}
	if n := read(r.drv.Maintain, missing); n > 10 {
		t.Errorf("missing reads %d events for a topic with one", n)
	}
}
