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

// TestPassOnDSN runs single passes of the relay: one sweeps what is past its retention and
// that no subscriber waits for, and a tenant that fails holds up no other.
func TestPassOnDSN(t *testing.T) {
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
