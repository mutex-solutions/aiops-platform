// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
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

// onDSN mounts a row with a subscriber on an outbox of its own, and starts no loop of it.
func onDSN(t *testing.T) (*row, *partMint, *jobsfake.Fake, *sqlfake.Bundle) {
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
	r := &row{cfg: Config{Retain: minRetain}, log: slog.New(slog.DiscardHandler), mint: mint, wake: make(chan struct{}, 1), live: map[topicKey]*subscriber{}}
	kerneltest.Mount(kerneltest.New(t), db.Plugin, jobsPlugin, tenantsPlugin, kernel.Define(kernel.Plugin{ID: ID,
		Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(jobs.Key), kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			r.act, r.drv, r.jobs, mint.site = c, driver.DriverKey.Of(c), jobs.Key.Of(c), tenants.Key.Of(c)
			return r.add(c, topicKey{"reader", "work"}, func(context.Context, events.Event) error { return nil })
		}}))
	return r, mint, fake, db
}

// TestPassOnDSN runs single passes of the relay: one sweeps what is past its retention and
// that no subscriber waits for, and a tenant that fails holds up no other.
func TestPassOnDSN(t *testing.T) {
	r, mint, fake, _ := onDSN(t)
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

// cell is a row of one column.
type cell struct{ V string }

// A process that has no live subscriber offers a job at once for longer than another process
// takes to look for jobs, in every round, and an old job in fewer rounds.
func TestElsewhere(t *testing.T) {
	for _, c := range []struct{ age, round time.Duration }{
		{0, offered + withheld}, {10 * withheld, offered + withheld}, {25 * time.Second, offered + 2*withheld}, {time.Hour, offered + longest},
	} {
		for _, at := range []time.Duration{0, offered - 1} {
			if got := elsewhere(7*c.round+at, c.age); got != 0 {
				t.Errorf("a job of %s, %s into a round, waits %s", c.age, at, got)
			}
		}
		for _, at := range []time.Duration{offered, c.round - 1} {
			if got := elsewhere(7*c.round+at, c.age); got != c.round-at {
				t.Errorf("a job of %s, %s into a round, waits %s, want %s", c.age, at, got, c.round-at)
			}
		}
	}
}

// The job of the next event is due as soon as the attempt that enqueued it commits, and may
// run before that attempt has left the subscription. It must not wait out a claim then.
func TestJobThatMeetsTheAttemptBeforeIt(t *testing.T) {
	k := topicKey{"reader", "work"}
	r := &row{live: map[topicKey]*subscriber{k: {running: map[string]context.CancelFunc{"s": func() {}}}}}
	if s, _, _, _, wait := r.begin(t.Context(), work{Subscription: "s"}, k); s != nil || wait > 2*time.Second {
		t.Errorf("a job whose subscription is at work gets the subscriber %v and waits %s, want none and a second or two", s, wait)
	}
}

// TestCallsReadNoBacklogOnDSN: what the relay and a delivery ask of the outbox reads the event
// that it is about and not the thousands beside it, acknowledged ones that the sweep has not
// taken yet and ones that wait. Otherwise a subscription at 100 events a second falls behind,
// and further with each event that it is behind. PostgreSQL knows nothing of the tables at
// first, as before the first autovacuum, and has their statistics then.
func TestCallsReadNoBacklogOnDSN(t *testing.T) {
	r, _, _, db := onDSN(t)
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
				i, err := r.next(ctx, tx, id)
				if err == nil && (i == nil || i.event.Seq != seq) {
					t.Errorf("the next event is %+v, want %d", i, seq)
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
