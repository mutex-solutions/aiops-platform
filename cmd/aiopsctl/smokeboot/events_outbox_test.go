// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake/embedded"
)

// outboxCallers is the module of every plugin that a case mounts: they share a schema and
// a role, and each has a scope of its own, as the instances of one plugin have.
const outboxCallers = "conformance/callers"

// outboxSite is events-outbox beside the real rows of jobs, kv, sql and durable, which
// makes the outbox before the row mounts.
type outboxSite struct {
	*jobsSite
	env conformance.Env // of the first process
}

func newOutboxSite(t *testing.T, workers int) *outboxSite {
	t.Helper()
	needDSN(t)
	callers := launch.ModuleInfo{ID: outboxCallers, Scope: outboxCallers, Inject: []string{"events", "platformSql", "sql"},
		Durable: launch.Durable{Catalog: conformance.State, Migrations: fstest.MapFS{"0001_expand_init.sql": {Data: []byte(conformance.StateSQL)}}}}
	var err error
	if callers.Durable.Entries, err = (sd.Spec{Schema: &sd.Schema{Version: 1, Catalog: conformance.State,
		Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: conformance.StateSQL}}}}).Entries(); err != nil {
		t.Fatal(err)
	}
	s := &outboxSite{jobsSite: newJobsSite(t, map[string]any{"workers": int64(workers)}, callers, moduleOf(t, eventsoutbox.Plugin))}
	if n := s.count("pg_namespace WHERE nspname = '" + events.OutboxName + "'"); n != 1 {
		t.Fatal("durable made no outbox of the definition before the row mounts")
	}
	s.env = s.on(t, s.pgSite, callers)
	s.env.Purge = s.jobsSite.env.Purge // through durablePurge
	return s
}

// second starts a second process of the site.
func (s *outboxSite) second(t *testing.T) conformance.Env {
	t.Helper()
	p, _ := s.replica(t, nil)
	return s.on(t, p, s.linked[0])
}

// on mounts events-outbox in the process p.
func (s *outboxSite) on(t *testing.T, p *pgSite, callers launch.ModuleInfo) conformance.Env {
	t.Helper()
	registered := p.launcher.Registration()
	mount := func(*testing.T) *kernel.Fiber {
		return p.mount(eventsoutbox.Plugin, nil, moduleOf(t, eventsoutbox.Plugin))
	}
	env := conformance.Env{Root: p.root, Provider: mount(t), Remount: mount, Drained: registered.Drained, Disposed: registered.Disposed,
		Caller: func(t *testing.T, plugin kernel.Plugin) (*kernel.Fiber, string) {
			info := callers
			info.Scope = plugin.ID
			return p.mount(plugin, nil, info), plugin.ID
		},
		Settle: func(context.Context) error { time.Sleep(10 * time.Millisecond); return nil },
		Residue: func(ctx context.Context, scope string) (int, error) {
			return s.ask(ctx, "p_events_outbox", `SELECT count(DISTINCT s.id) + count(a.seq) FROM events_outbox.subscription s
				LEFT JOIN events_outbox.ack a ON a.subscription_id = s.id WHERE s.scope = $1`, scope)
		},
		Sweep: func(ctx context.Context) error {
			_, err := s.ask(ctx, "m_events_outbox", "SELECT events_outbox.sweep('0 s')")
			return err
		},
		CallerRows: func(ctx context.Context) (int, error) {
			return s.ask(ctx, "p_events_outbox", "SELECT count(*) FROM events_outbox.outbox")
		},
		ReadOutside: func(ctx context.Context) error {
			_, err := s.ask(ctx, "m_events_outbox", "SELECT count(*) FROM "+derived(t, outboxCallers)+".conformance_state")
			if err != nil && !outboxDenied(err) {
				t.Errorf("the relay's read of another plugin's table = %v, want it denied", err)
			}
			return err
		},
		WriteAs: func(ctx context.Context, provider bool, topic string) error {
			role := "p_" + derived(t, outboxCallers)
			if provider {
				role = "p_events_outbox"
			}
			_, err := s.ask(ctx, role, "SELECT o_seq FROM events_outbox.emit('written', $1, 'x')", topic)
			return err
		}}
	p.mount(kernel.Define(kernel.Plugin{ID: "conformance/platform", Inject: []kernel.Dep{kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error { env.Platform = sql.PlatformKey.Of(c); return nil }}), nil, callers)
	return env
}

// ask runs a query that gives one number under a role of the site and the tenant of ctx.
func (s *outboxSite) ask(ctx context.Context, role, query string, args ...any) (n int, err error) {
	h, _ := tenants.FromContext(ctx)
	err = pgx.BeginFunc(ctx, s.admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config($1, $2, true), set_config('role', $3, true)", driver.TenantSetting, h.Tenant(), s.db.RolePrefix+role); err != nil {
			return err
		}
		return tx.QueryRow(ctx, query, args...).Scan(&n)
	})
	return n, err
}

// reader is a subscriber that keeps what it gets, by tenant and in order.
type reader struct {
	plugin kernel.Plugin
	fiber  *kernel.Fiber

	mu      sync.Mutex
	view    events.Events
	db      sql.DB
	verdict func(tenant string, e events.Event) error // nil accepts
	calls   int
	taken   map[string][]string // payloads
}

func (r *reader) judge(verdict func(string, events.Event) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.verdict = verdict
}

func (r *reader) called() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *reader) took(tenant string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.taken[tenant])
}

// subscriber mounts a plugin that subscribes to topics, or to none and only emits.
func subscriber(t *testing.T, env conformance.Env, name string, verdict func(string, events.Event) error, topics ...string) *reader {
	t.Helper()
	r := &reader{verdict: verdict, taken: map[string][]string{}}
	r.plugin = kernel.Define(kernel.Plugin{ID: "conformance/" + name, Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			view, db := events.Key.Of(c), sql.Key.Of(c)
			r.mu.Lock()
			r.view, r.db = view, db
			r.mu.Unlock()
			for _, topic := range topics {
				if err := view.Subscribe(c, topic, func(ctx context.Context, e events.Event) error {
					h, _ := tenants.FromContext(ctx)
					r.mu.Lock()
					r.calls++
					verdict := r.verdict
					r.mu.Unlock()
					if verdict != nil {
						if err := verdict(h.Tenant(), e); err != nil {
							return err
						}
					}
					r.mu.Lock()
					defer r.mu.Unlock()
					r.taken[h.Tenant()] = append(r.taken[h.Tenant()], string(e.Payload))
					return nil
				}); err != nil {
					return err
				}
			}
			return nil
		}})
	r.fiber, _ = env.Caller(t, r.plugin)
	return r
}

// try commits one event in a transaction of the plugin.
func (r *reader) try(ctx context.Context, topic, payload string) error {
	r.mu.Lock()
	view, db := r.view, r.db
	r.mu.Unlock()
	return db.InTx(ctx, func(tx sql.Tx) error { return view.EmitTx(tx, events.Event{Topic: topic, Payload: []byte(payload)}) })
}

func (r *reader) emit(t *testing.T, tenant, topic string, payloads ...string) {
	t.Helper()
	for _, p := range payloads {
		if err := r.try(tenantsfake.As(t.Context(), tenant), topic, p); err != nil {
			t.Fatalf("emit %s for %s: %v", p, tenant, err)
		}
	}
}

// emitAll commits the events in one transaction, so that one attempt goes on from the first.
func (r *reader) emitAll(t *testing.T, tenant, topic string, payloads ...string) {
	t.Helper()
	if err := r.db.InTx(tenantsfake.As(t.Context(), tenant), func(tx sql.Tx) error {
		for _, p := range payloads {
			if err := r.view.EmitTx(tx, events.Event{Topic: topic, Payload: []byte(p)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func numbered(prefix string, n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprintf("%s-%03d", prefix, i))
	}
	return out
}

// once drops the repeats, which a delivery at least once may have.
func once(all []string) (out []string) {
	for _, p := range all {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// TestEventsOutboxSuiteOnDSN is the suite of events on the real chain: the outbox is made
// by durable, the jobs run on River, and a purge goes through durablePurge.
func TestEventsOutboxSuiteOnDSN(t *testing.T) {
	t.Parallel()
	needDSN(t)
	conformance.Run(t, func(t *testing.T) conformance.Env { return newOutboxSite(t, 10).env })
}

// TestEventsOutboxRegistersAgainOnDSN: a purge that another process runs ends the
// registration of a subscriber that is live here, and the next pass of the relay makes it
// again (ADR-064 decision 12). It does so under a lease on the subscriber, so it brings
// back none that left and was purged.
func TestEventsOutboxRegistersAgainOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	purge := func(ctx context.Context, scope string) error {
		_, err := s.ask(ctx, "p_events_outbox", "SELECT events_outbox.purge($1, '{}')", scope)
		return err
	}
	purgedElsewhere(t, s.env, purge)

	leaves := subscriber(t, s.env, "leaves", nil, "work")
	ctx := tenantsfake.As(t.Context(), "tenant-a")
	// The reconciler of this process knows the subscriber: its registration stays the same
	// row, and is not made again by a pass that comes later.
	registration := func() []string {
		return s.column("SELECT xmin::text FROM events_outbox.subscriber WHERE scope = 'conformance/leaves'")
	}
	before := registration()
	if err := s.env.Purge(ctx, "conformance/leaves"); err != nil || len(before) != 1 {
		t.Fatalf("the purge of a live scope = %v, with %d registrations before", err, len(before))
	}
	s.same("the registration after a purge", registration(), before...)
	gone := make(chan struct{})
	if err := pgx.BeginFunc(ctx, s.admin, func(tx pgx.Tx) error {
		// SHARE holds up the registration alone: the rest of a pass reads, and holds no subscriber.
		if _, err := tx.Exec(ctx, "LOCK TABLE events_outbox.subscriber IN SHARE MODE"); err != nil {
			return err
		}
		s.until("a pass that waits to register the subscribers", func() bool {
			return s.count("pg_locks WHERE NOT granted AND relation = 'events_outbox.subscriber'::regclass") > 0
		})
		go func() { defer close(gone); s.unload(leaves.fiber) }()
		select {
		case <-gone:
			t.Error("the subscriber left while the relay was registering it")
		case <-time.After(500 * time.Millisecond):
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	<-gone
	if err := purge(ctx, "conformance/leaves"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond) // two passes at least
	if n := s.count("events_outbox.subscriber WHERE scope = 'conformance/leaves'"); n != 0 {
		t.Error("a pass brought back a subscriber that left and was purged")
	}
}

// TestEventsOutboxOnDSN holds the relay to what one bad neighbour must not do: a topic
// with no subscriber, a handler that fails or panics, a subscriber that left and a purge.
func TestEventsOutboxOnDSN(t *testing.T) {
	t.Parallel()
	const a, b = "tenant-a", "tenant-b"
	s := newOutboxSite(t, 10)
	poison := func(tenant string, e events.Event) error {
		if tenant == a && strings.HasPrefix(string(e.Payload), "poison") {
			return errParticular
		}
		return nil
	}
	good := subscriber(t, s.env, "good", nil, "work")
	fails := subscriber(t, s.env, "fails", poison, "work")
	panics := subscriber(t, s.env, "panics", func(tenant string, e events.Event) error {
		if poison(tenant, e) != nil {
			panic("the handler panics")
		}
		return nil
	}, "work")

	for _, tenant := range []string{a, b} {
		good.emit(t, tenant, "nobody", numbered("unheard", 10)...)
	}
	good.emit(t, a, "work", "poison")
	want := map[string][]string{a: append([]string{"poison"}, numbered("a", 20)...), b: numbered("b", 20)}
	good.emit(t, a, "work", want[a][1:]...)
	good.emit(t, b, "work", want[b]...)
	begun := time.Now()
	eventually(t, 10*time.Second, "every event at the good subscriber, and those of the other tenant at each", func() bool {
		return len(good.took(a)) >= 21 && len(good.took(b)) >= 20 && len(fails.took(b)) >= 20 && len(panics.took(b)) >= 20
	})
	t.Logf("41 events reached the good subscriber in %s", time.Since(begun))
	for tenant, all := range want {
		s.same("the events of "+tenant+" in order", good.took(tenant), all...)
	}
	eventually(t, 10*time.Second, "both failures", func() bool { return fails.called() > 20 && panics.called() > 20 })
	if got := append(fails.took(a), panics.took(a)...); len(got) != 0 {
		t.Errorf("events %q were taken while the one before them fails", got)
	}
	if st, err := s.env.Provider.State(t.Context()); err != nil || st != kernel.Active {
		t.Fatalf("the provider is %s, %v, after a handler panicked", st, err)
	}
	if ok, err := s.env.Drained(t.Context()); err != nil || ok {
		t.Errorf("Drained() with a poison event = %t, %v", ok, err)
	}

	// One job for each event and subscription, in the queue and under the scope of the row,
	// that names both and no scope. That of an event which an attempt went on to names its job.
	const jobs = " FROM " + jobsTable + " WHERE kind = 'events_outbox.deliver'"
	s.same("queues, scopes and arguments", s.column("SELECT DISTINCT queue || ' ' || scope || ' ' || (SELECT string_agg(k, ',' ORDER BY k) FROM jsonb_object_keys(p) k) FROM "+
		"(SELECT queue, scope, convert_from(decode(args->>'payload', 'base64'), 'UTF8')::jsonb AS p"+jobs+") j ORDER BY 1"),
		"stable_deliver aiops/events-outbox after,event_id,made,seq,subscription", "stable_deliver aiops/events-outbox event_id,made,seq,subscription")
	if n := s.count(jobsTable + ` WHERE convert_from(decode(args->>'payload', 'base64'), 'UTF8') LIKE '%conformance/%'`); n != 0 {
		t.Errorf("%d jobs name the scope of a subscriber", n)
	}
	const pairs = `(SELECT DISTINCT p->>'event_id', p->>'subscription' FROM (SELECT convert_from(decode(args->>'payload', 'base64'), 'UTF8')::jsonb AS p` + jobs + `) j) d`
	if n := s.count(pairs); n != 41+2*(1+20) {
		t.Errorf("jobs for %d pairs of an event and a subscription, want %d", n, 41+2*(1+20))
	}

	// A subscriber that comes back gets its events now, not after the backoff of the job.
	// The third attempt comes 17 s after the first.
	eventually(t, time.Minute, "the jobs of both failures in a long backoff", func() bool {
		return s.count(jobsTable+` WHERE state = 'retryable' AND attempt >= 3 AND scheduled_at > now() + interval '20 s'`) == 2
	})
	s.unload(fails.fiber)
	fails.judge(nil)
	fails.fiber, _ = s.env.Caller(t, fails.plugin)
	eventually(t, 10*time.Second, "the held events at the subscriber that is back", func() bool { return len(fails.took(a)) >= 21 })
	s.same("the held events in order", once(fails.took(a)), want[a]...)

	// A subscriber that is away: its job waits, and ends with no delivery after a purge.
	s.unload(panics.fiber)
	calls := panics.called()
	if err := s.env.Purge(tenantsfake.As(t.Context(), a), "conformance/panics"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "true Drained()", func() bool { ok, err := s.env.Drained(t.Context()); return ok && err == nil })
	if _, err := s.admin.Exec(t.Context(), "UPDATE "+jobsTable+" SET scheduled_at = now(), state = 'available' WHERE state IN ('retryable', 'scheduled')"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "every deliver job final", func() bool {
		return s.count(jobsTable+" WHERE kind = 'events_outbox.deliver' AND finalized_at IS NULL") == 0
	})
	if n := panics.called(); n != calls {
		t.Errorf("a subscriber that left was called %d times", n-calls)
	}
}

// TestEventsOutboxKeepsUpOnDSN: two subscribers get 1,000 events at the 100 a second of
// the load row (ADR-064 decision 40), and every one within 30 s of the last emit, with an
// allowance on a machine short of processors. The events of a tenant come one after the other.
func TestEventsOutboxKeepsUpOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	one, two := subscriber(t, s.env, "one", nil, "work"), subscriber(t, s.env, "two", nil, "work")
	ids := numbered("e", 1000)
	begun := time.Now()
	for i, id := range ids {
		time.Sleep(time.Until(begun.Add(time.Duration(i) * 10 * time.Millisecond)))
		one.emit(t, "tenant-a", "work", id)
	}
	emitted := time.Now()
	eventually(t, withProcessorAllowance(30*time.Second), "every event at both", func() bool {
		return len(one.took("tenant-a")) >= 1000 && len(two.took("tenant-a")) >= 1000
	})
	t.Logf("1000 events emitted in %s, and delivered %s later", emitted.Sub(begun), time.Since(emitted))
	for _, r := range []*reader{one, two} {
		if got := r.took("tenant-a"); !slices.Equal(got, ids) {
			t.Errorf("%d deliveries, not each event once and in order", len(got))
		}
	}
	// The job of an event that was delivered behind another ends with its acknowledgement, which
	// comes just after the last call of the handler, and does not wait out its claim of a minute.
	eventually(t, 10*time.Second, "no job of a delivered event waits", func() bool {
		return s.count(jobsTable+" WHERE kind = 'events_outbox.deliver' AND state = 'scheduled'") <= 2
	})
}

// TestEventsOutboxHandsOverOnDSN: a backlog takes several attempts, and none of them waits for
// long until the one before it is known to have ended. An attempt goes on for 5 s, so the time of
// eight is enough, however many events the machine delivers in it.
func TestEventsOutboxHandsOverOnDSN(t *testing.T) {
	t.Parallel()
	const n, most = 5000, 40 * time.Second
	s := newOutboxSite(t, 10)
	var last time.Time // the handler is called by one attempt at a time
	var longest time.Duration
	r := subscriber(t, s.env, "reader", func(string, events.Event) error {
		if now := time.Now(); !last.IsZero() {
			longest = max(longest, now.Sub(last))
		}
		time.Sleep(3 * time.Millisecond)
		last = time.Now()
		return nil
	}, "work")
	begun := time.Now()
	r.emitAll(t, "tenant-a", "work", numbered("e", n)...)
	eventually(t, 30*time.Second, "the first event", func() bool { return r.called() > 0 })
	for first := time.Now(); r.called() < n && time.Since(first) < most; {
		time.Sleep(50 * time.Millisecond)
	}
	ended, called := time.Now(), r.called()
	s.unload(r.fiber) // which waits for the handler
	if called < n {
		longest = max(longest, ended.Sub(last))
	}
	t.Logf("%d events in %s, and at the most %s without one", called, ended.Sub(begun), longest)
	if longest > 3*time.Second {
		t.Errorf("nothing was delivered for %s", longest)
	}
}

// TestEventsOutboxKeepsUpOnASlowDiskOnDSN: on a slow disk an event of a backlog waits for the
// commit of its handler and for little more: not for a flush of its acknowledgement and one of
// the end of its job too, however long a flush takes. A wait added to each flush of the log
// makes the disk slow. The disk of the host adds its own, and may change from one second to
// the next, so the time of a commit is that of the handler's own ones, and a call that comes
// 10 ms or more after the one before it waited for a flush between the two, which is one of
// an acknowledgement. No other case runs beside it.
func TestEventsOutboxKeepsUpOnASlowDiskOnDSN(t *testing.T) {
	for _, c := range []struct {
		flush time.Duration
		n     int
	}{{10 * time.Millisecond, 300}, {60 * time.Millisecond, 60}} {
		t.Run(c.flush.String(), func(t *testing.T) {
			s := newOutboxSite(t, 10)
			s.slowLog(t, c.flush)
			ctx := tenantsfake.As(t.Context(), "tenant-a")
			var r *reader
			var last time.Time // the handler is called by one attempt at a time
			var commits, waits []time.Duration
			r = subscriber(t, s.env, "reader", func(_ string, e events.Event) error {
				begun := time.Now()
				if !last.IsZero() {
					waits = append(waits, begun.Sub(last))
				}
				err := r.try(ctx, "nobody", string(e.Payload))
				last = time.Now()
				commits = append(commits, last.Sub(begun))
				return err
			}, "work")
			ids := numbered("e", c.n)
			eventually(t, 30*time.Second, "an emit on new sessions", func() bool { return r.try(ctx, "work", ids[0]) == nil })
			eventually(t, 30*time.Second, "the first event", func() bool { return len(r.took("tenant-a")) > 0 })
			r.emitAll(t, "tenant-a", "work", ids[1:]...)
			eventually(t, 2*time.Minute, "every event", func() bool { return len(once(r.took("tenant-a"))) >= c.n })
			s.same("the events in order", once(r.took("tenant-a")), ids...)
			s.unload(r.fiber) // which waits for the handler

			// The first wait is that for the backlog.
			waits, commits = waits[1:], commits[1:]
			var work, idle, longest time.Duration
			for _, d := range commits {
				work += d
			}
			acks := 0
			for _, d := range waits {
				idle, longest = idle+d, max(longest, d)
				if d >= 10*time.Millisecond {
					acks++
				}
			}
			slices.Sort(commits)
			t.Logf("a commit of the handler takes %s, %s to %s; %d events waited %d times for an acknowledgement, %s in all and %s at the most",
				work/time.Duration(len(commits)), commits[0], commits[len(commits)-1], len(commits), acks, idle, longest)
			if each := float64(work+idle) / float64(work); each > 2.25 {
				t.Errorf("an event takes the time of %.1f commits", each)
			}
			if acks*3 > len(commits) {
				t.Errorf("an acknowledgement has %.1f events", float64(len(commits))/float64(acks))
			}
		})
	}
}

// TestEventsOutboxDatabaseCrashOnEmbedded ends the server as an immediate stop does, while a
// subscriber has events that it handled and that are not acknowledged. The attempt outlives the
// server: either it acknowledges those on a session made since, all of them, or the outbox delivers
// each of them again. None is missing or out of order, and none that was acknowledged comes back. It
// runs on a server of its own.
func TestEventsOutboxDatabaseCrashOnEmbedded(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") != "" && os.Getenv("AIOPS_TEST_EMBEDDED") != "1" {
		t.Skip("set AIOPS_TEST_EMBEDDED=1, or no AIOPS_TEST_DSN, to run on the embedded engine")
	}
	dsn, stop, err := embedded.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("AIOPS_TEST_DSN", dsn)
	s := newOutboxSite(t, 10)
	ids := numbered("e", 60)
	const at = 17
	reached, crashed := make(chan struct{}), make(chan struct{})
	recovered := sync.OnceFunc(func() { close(crashed) })
	defer recovered() // before the unload, which waits for the handler
	var first sync.Once
	r := subscriber(t, s.env, "reader", func(_ string, e events.Event) error {
		if string(e.Payload) == ids[at] {
			first.Do(func() { close(reached); <-crashed })
		}
		return nil
	}, "work")
	r.emitAll(t, "tenant-a", "work", ids...)
	<-reached
	acked := s.count("events_outbox.outbox o, events_outbox.subscription s WHERE o.seq <= s.acked_through")
	// A server whose process is killed ends every other one with no word to its client, drops
	// what the log holds in memory, and recovers from what it has on the disk.
	before := s.column("SELECT unnest(ARRAY[pg_backend_pid()::text, clock_timestamp()::text])")
	backend, err := strconv.Atoi(before[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(backend, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "every process of the server made again", func() (again bool) {
		conn, err := pgx.Connect(t.Context(), s.db.DSN)
		if err != nil {
			return false
		}
		defer conn.Close(t.Context())
		return conn.QueryRow(t.Context(), "SELECT min(backend_start)::text > $1 FROM pg_stat_activity", before[1]).Scan(&again) == nil && again
	})
	s.admin.Reset() // its sessions are gone
	begun := time.Now()
	recovered()
	eventually(t, 40*time.Second, "every event", func() bool { return len(once(r.took("tenant-a"))) >= len(ids) })
	took := r.took("tenant-a")
	t.Logf("%d of %d events were acknowledged at the crash, in event %d; every one was delivered %s after it, %d of them again", acked, len(ids), at+1, time.Since(begun), len(took)-len(ids))
	s.same("the events in order", once(took), ids...)
	times := map[string]int{}
	for _, id := range took {
		times[id]++
	}
	for i, id := range ids {
		if n := times[id]; i < acked && n != 1 || i >= acked && i <= at && n != times[ids[at]] {
			t.Errorf("%s was delivered %d times, that of the crash %d times, and %d events were acknowledged at the crash", id, n, times[ids[at]], acked)
		}
	}
	eventually(t, 30*time.Second, "true Drained()", func() bool { ok, err := s.env.Drained(t.Context()); return ok && err == nil })
}

// slowLog adds d to each flush of the log that a session of the runtime login makes. The
// sessions end, since one takes the setting when it begins.
func (s *outboxSite) slowLog(t *testing.T, d time.Duration) {
	t.Helper()
	login, err := s.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	db := pgx.Identifier{s.db.Database}.Sanitize()
	s.exec(fmt.Sprintf("ALTER DATABASE %s SET commit_delay = %d", db, d.Microseconds()))
	s.exec("ALTER DATABASE " + db + " SET commit_siblings = 0")
	s.column("SELECT pg_terminate_backend(pid, 3000)::text FROM pg_stat_activity WHERE datname = current_database() AND usename = $1", login)
}

// TestEventsOutboxRestartsOnDSN restarts the provider in place while events come in: every
// emit that was acknowledged is delivered, in order.
func TestEventsOutboxRestartsOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	r := subscriber(t, s.env, "reader", nil, "work")
	var acknowledged []string
	var emits atomic.Int64 // len(acknowledged), for this goroutine
	stop, stopped := make(chan struct{}), make(chan struct{})
	ctx := tenantsfake.As(context.Background(), "tenant-a")
	go func() {
		defer close(stopped)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			id := fmt.Sprintf("e-%05d", i)
			if err := r.try(ctx, "work", id); err == nil {
				acknowledged = append(acknowledged, id)
				emits.Add(1)
			} else if !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("emit during a restart = %v", err)
			}
		}
	}()
	// A second of emits, and more of it where they are slow.
	load := func() {
		begun := emits.Load()
		time.Sleep(time.Second)
		eventually(t, time.Minute, "25 emits", func() bool { return emits.Load() >= begun+25 })
	}
	for range 3 {
		load()
		s.unload(s.env.Provider) // and with it the reader, which needs it
		s.env.Provider = s.env.Remount(t)
		s.waitActive(r.fiber, "the reader")
	}
	load()
	close(stop)
	<-stopped
	eventually(t, 15*time.Second, "every acknowledged event", func() bool { return len(once(r.took("tenant-a"))) >= len(acknowledged) })
	s.same("the events in order", once(r.took("tenant-a")), acknowledged...)
	t.Logf("%d events and %d repeats over 3 restarts", len(acknowledged), len(r.took("tenant-a"))-len(acknowledged))
}

// TestEventsOutboxTwoProcessesOnDSN: the subscriber lives on one of two processes, and each
// of them may fetch its jobs. Then every session of both ends, the doorbells too.
func TestEventsOutboxTwoProcessesOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	other := s.second(t)
	emitter := subscriber(t, s.env, "emitter", nil)
	r := subscriber(t, other, "reader", nil, "work")
	ids := numbered("e", 100)
	emitter.emit(t, "tenant-a", "work", ids[:50]...)
	eventually(t, 30*time.Second, "the first events", func() bool { return len(r.took("tenant-a")) >= 50 })

	bells := func() int {
		return s.count(`pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND query LIKE '%LISTEN%` + events.Doorbell + `%'`)
	}
	if n := bells(); n != 2 {
		t.Errorf("%d sessions listen on the doorbell, want one for each process", n)
	}
	login, err := s.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	if ended := s.column("SELECT pg_terminate_backend(pid, 3000)::text FROM pg_stat_activity WHERE datname = current_database() AND usename = $1", login); len(ended) < 4 {
		t.Fatalf("ended %d sessions, want those of two processes", len(ended))
	}
	eventually(t, 10*time.Second, "an emit after the outage", func() bool {
		return emitter.try(tenantsfake.As(t.Context(), "tenant-a"), "work", ids[50]) == nil
	})
	emitter.emit(t, "tenant-a", "work", ids[51:]...)
	eventually(t, 30*time.Second, "the events after the outage", func() bool { return len(once(r.took("tenant-a"))) >= 100 })
	s.same("the events in order", once(r.took("tenant-a")), ids...)
	eventually(t, 20*time.Second, "both doorbells again", func() bool { return bells() == 2 })
	for _, env := range []conformance.Env{s.env, other} {
		if st, err := env.Provider.State(t.Context()); err != nil || st != kernel.Active {
			t.Errorf("a provider is %s, %v, after the outage", st, err)
		}
	}
}

// TestEventsOutboxJobsStayWithTheRowOnDSN: a process whose row events-outbox has stopped, and
// whose provider of jobs goes on, takes no job of a subscription. It would have to give each one
// back, and the process with the row would find it by chance (ADR-064 decision 12).
func TestEventsOutboxJobsStayWithTheRowOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	var with []string // the client of the process that keeps its row
	s.until("a sign of life of the client", func() bool { with = s.column("SELECT client FROM jobs_queue.client_beat"); return len(with) == 1 })
	p, _ := s.replica(t, nil)
	other := s.on(t, p, s.linked[0])
	r := subscriber(t, s.env, "reader", nil, "work")
	subscriber(t, other, "reader", nil, "work")
	s.unload(other.Provider)
	taken := func() string {
		return s.column("SELECT count(*)::text FROM "+jobsTable+", unnest(attempted_by) AS client WHERE client <> $1", with[0])[0]
	}
	s.exec("UPDATE " + jobsTable + " SET attempted_by = '{}'") // what it took while it had the row
	ids := numbered("e", 40)
	for _, id := range ids {
		r.emit(t, "tenant-a", "work", id)
		time.Sleep(50 * time.Millisecond)
	}
	eventually(t, 30*time.Second, "every event", func() bool { return len(once(r.took("tenant-a"))) == len(ids) })
	s.same("the attempts of the process whose row has stopped", []string{taken()}, "0")
}

// TestEventsOutboxLetsASubscriberGoOnDSN: work that holds a subscriber ends soon after that
// begins to unload, though the database does not answer: a pass that registers it, the
// acknowledgement of an event and a purge. The drain deadline, past which the process is
// replaced, is over twice as long (ADR-064 decision 8).
func TestEventsOutboxLetsASubscriberGoOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	ctx := tenantsfake.As(t.Context(), "tenant-a")
	for _, c := range []struct {
		name, table string
		act         func(r *reader) error
	}{
		{"registers", "subscriber", func(*reader) error { return nil }},
		{"acknowledged", "ack", func(r *reader) error { return r.try(ctx, "work", "one") }},
		{"purged", "subscriber", func(*reader) error { return s.env.Purge(ctx, "conformance/purged") }},
	} {
		r := subscriber(t, s.env, c.name, nil, "work")
		if c.name == "acknowledged" { // the subscription is there
			r.emit(t, "tenant-a", "work", "first")
			eventually(t, 10*time.Second, "the first event", func() bool { return len(r.took("tenant-a")) == 1 })
		}
		done := make(chan error, 1)
		if err := pgx.BeginFunc(ctx, s.admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "LOCK TABLE events_outbox."+c.table+" IN SHARE MODE"); err != nil {
				return err
			}
			go func() { done <- c.act(r) }()
			if c.name == "acknowledged" {
				done <- <-done // the emit is over, which the unload would refuse
			}
			waiting := 1
			if c.name == "purged" { // beside a pass that registers
				waiting = 2
			}
			s.until("a statement that waits", func() bool {
				return s.count("pg_locks WHERE NOT granted AND relation = 'events_outbox."+c.table+"'::regclass") >= waiting
			})
			begun := time.Now()
			s.unload(r.fiber)
			if took := time.Since(begun); took > 5*time.Second {
				t.Errorf("%s: the subscriber left after %s", c.name, took)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; (err != nil) != (c.name == "purged") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// TestEventsOutboxGoesOnAfterACleanStopOnDSN: both of two processes have the subscriber, and
// the one that works off a backlog stops cleanly, as in a rolling update: its row unloads, its
// provider of jobs too, or the subscriber alone. The other goes on within seconds, and through
// more than one slice to the last event, beside what the first process still runs. How long that
// takes is the machine's: only a stall fails it.
func TestEventsOutboxGoesOnAfterACleanStopOnDSN(t *testing.T) {
	t.Parallel()
	const n, stall = 1500, 10 * time.Second
	for _, stops := range []string{"the row", "the jobs", "the subscriber"} {
		t.Run(stops, func(t *testing.T) {
			t.Parallel()
			s := newOutboxSite(t, 10)
			p, jobsOther := s.replica(t, nil)
			other := s.on(t, p, s.linked[0])
			var inOther atomic.Bool // the last call of a handler
			slow := func(other bool) func(string, events.Event) error {
				return func(string, events.Event) error {
					inOther.Store(other)
					time.Sleep(6 * time.Millisecond) // so the events left after the stop take over a slice
					return nil
				}
			}
			a, b := subscriber(t, s.env, "reader", slow(false), "work"), subscriber(t, other, "reader", slow(true), "work")
			a.emitAll(t, "tenant-a", "work", numbered("e", n)...)
			eventually(t, 30*time.Second, "a backlog in work", func() bool { return a.called()+b.called() > 100 })
			// The attempt stays with one process for its slice.
			goes, fibers := b, map[string]*kernel.Fiber{"the row": s.env.Provider, "the jobs": s.jobsSite.env.Provider, "the subscriber": a.fiber}
			if inOther.Load() {
				goes, fibers = a, map[string]*kernel.Fiber{"the row": other.Provider, "the jobs": jobsOther.Provider, "the subscriber": b.fiber}
			}
			s.unload(fibers[stops]) // that of the jobs takes the row with it
			begun, had := time.Now(), goes.called()
			eventually(t, 90*time.Second, "the other process at work", func() bool { return goes.called() > had })
			took := time.Since(begun)
			t.Logf("the other process went on after %s", took)
			if took > stall {
				t.Errorf("a clean stop held the subscription up for %s", took)
			}
			for seen, since := 0, time.Now(); seen < n; time.Sleep(50 * time.Millisecond) {
				got := map[string]bool{} // an event may come again, which is none of the others
				for _, e := range slices.Concat(a.took("tenant-a"), b.took("tenant-a")) {
					got[e] = true
				}
				if len(got) > seen {
					seen, since = len(got), time.Now()
				} else if time.Since(since) > stall {
					t.Fatalf("no event came for %s, after %d of %d", stall, seen, n)
				}
			}
			t.Logf("every event after %s", time.Since(begun))
		})
	}
}

// TestEventsOutboxLongHandlerOnTwoProcessesOnDSN: the subscriber lives on two processes, and
// an event that an attempt goes on to takes longer than the claim on its job. Neither the
// relay of the other process nor the end of the claim has it delivered a second time.
func TestEventsOutboxLongHandlerOnTwoProcessesOnDSN(t *testing.T) {
	t.Parallel()
	s := newOutboxSite(t, 10)
	verdict := func(_ string, e events.Event) error {
		if string(e.Payload) == "long" {
			time.Sleep(75 * time.Second)
		}
		return nil
	}
	a, b := subscriber(t, s.env, "reader", verdict, "work"), subscriber(t, s.second(t), "reader", verdict, "work")
	a.emitAll(t, "tenant-a", "work", "quick", "long", "after")
	took := func() []string { return slices.Concat(a.took("tenant-a"), b.took("tenant-a")) }
	eventually(t, 100*time.Second, "the last event", func() bool { return slices.Contains(took(), "after") })
	if n := a.called() + b.called(); n != 3 {
		t.Errorf("three events were delivered %d times: %q and %q", n, a.took("tenant-a"), b.took("tenant-a"))
	}
}
