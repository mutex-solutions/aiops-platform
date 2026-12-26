// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// outbox is events.Outbox on a throwaway database, made as durable makes it on a site, with
// the roles of one provider and a login that enters them.
type outbox struct {
	bundle             *sqlfake.Bundle
	owner, writer      string // roles
	caller, maintainer string // the roles of the provider
	stranger           string // the role of a plugin that is no provider of events
	runtime            *pgxpool.Pool
}

func outboxIdent(name string) string { return pgx.Identifier{name}.Sanitize() }

func outboxDSN(t *testing.T) {
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
}

func newOutbox(t *testing.T) *outbox {
	ctx := t.Context()
	o := &outbox{bundle: sqlfake.New(t)}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := o.bundle.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: events.OutboxName, Owned: []durable.Namespace{events.Outbox}})
	must(err)
	// The caller plugins of the suite share one schema, whose role is the stranger.
	spec, _, err := o.bundle.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "conformance", Catalog: conformance.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.StateSQL}}})
	must(err)
	o.stranger = spec.Role
	o.owner, err = o.bundle.BootstrapRole(driver.PrincipalMigrationOwner)
	must(err)
	o.writer, err = o.bundle.Role(driver.RoleKindWriter, events.OutboxName)
	must(err)
	o.caller, o.maintainer, err = o.bundle.ParticipantRoles(events.OutboxName)
	must(err)
	dsn, err := BootstrapDSN(o.bundle.DSN, o.bundle.RolePrefix, driver.PrincipalRuntimeLogin)
	must(err)
	o.runtime, err = pgxpool.New(ctx, dsn)
	must(err)
	t.Cleanup(o.runtime.Close)
	return o
}

// tx runs fn in a transaction of the runtime login under a role and a tenant, "" for none.
func (o *outbox) tx(ctx context.Context, role, tenant string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, o.runtime, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config($1, $2, true)", driver.TenantSetting, tenant); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+outboxIdent(role)); err != nil {
			return err
		}
		return fn(tx)
	})
}

// outboxAsk runs one query under a role and a tenant and returns its one value.
func outboxAsk[T any](ctx context.Context, o *outbox, role, tenant, query string, args ...any) (v T, err error) {
	err = o.tx(ctx, role, tenant, func(tx pgx.Tx) error { return tx.QueryRow(ctx, query, args...).Scan(&v) })
	return v, err
}

func outboxDenied(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "42501" // insufficient_privilege
}

// The files of version 1 on PostgreSQL, under the roles that ADR-064 decisions 12 and 23
// give them.
func TestOutboxSQLOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	outboxDSN(t)
	ctx := t.Context()
	const a, b = "tenant-a", "tenant-b"
	want := func(t *testing.T, what string, got, want any, err error) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", what, got, err, want)
		}
	}
	emit := func(t *testing.T, o *outbox, tenant, topic string) int64 {
		t.Helper()
		seq, err := outboxAsk[int64](ctx, o, o.caller, tenant, "SELECT o_seq FROM events_outbox.emit('emitter', $1, 'x')", topic)
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	register := func(t *testing.T, o *outbox, scope, topic string) {
		t.Helper()
		if err := o.tx(ctx, o.caller, "", func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT events_outbox.register($1, $2)", scope, topic)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	subscribe := func(t *testing.T, o *outbox, tenant, scope, topic string) string {
		t.Helper()
		register(t, o, scope, topic)
		id, err := outboxAsk[string](ctx, o, o.caller, tenant, "SELECT events_outbox.subscribe($1, $2)::text", scope, topic)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const ack = "SELECT events_outbox.ack($1::uuid, $2)"

	t.Run("only a provider writes, and only through the functions", func(t *testing.T) {
		o := newOutbox(t)
		emit(t, o, a, "work")
		const call, insert = "SELECT o_seq FROM events_outbox.emit('s', 'work', 'x')",
			"INSERT INTO events_outbox.outbox (tenant_id, seq, scope, topic, payload) VALUES ('tenant-a', 9, 's', 'work', 'x') RETURNING seq"
		for name, c := range map[string]struct{ role, query string }{
			"emit by a plugin that is no provider": {o.stranger, call},
			"emit by the maintenance role":         {o.maintainer, call},
			"insert by the provider":               {o.caller, insert},
			"insert by the maintenance role":       {o.maintainer, insert},
			"relay query by the caller role":       {o.caller, "SELECT count(*) FROM events_outbox.due(NULL, NULL)"},
			"read by a plugin that is no provider": {o.stranger, "SELECT count(*) FROM events_outbox.outbox"},
			"counter read by the provider":         {o.caller, "SELECT count(*) FROM events_outbox.tenant_seq"},
			"insert of a subscriber":               {o.caller, "INSERT INTO events_outbox.subscriber (scope, topic) VALUES ('s', 't') RETURNING 1"},
			"delete by the provider":               {o.caller, "WITH d AS (DELETE FROM events_outbox.outbox RETURNING 1) SELECT count(*) FROM d"},
		} {
			if _, err := outboxAsk[int64](ctx, o, c.role, a, c.query); !outboxDenied(err) {
				t.Errorf("%s = %v, want it denied", name, err)
			}
		}
		// The owner gave the writer role back, so no later migration can write as it.
		dsn, err := BootstrapDSN(o.bundle.DSN, o.bundle.RolePrefix, driver.PrincipalMigrationLogin)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, "SET ROLE "+outboxIdent(o.owner)); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, "SET ROLE "+outboxIdent(o.writer)); !outboxDenied(err) {
			t.Errorf("the migration owner enters the writer role: %v", err)
		}
	})

	t.Run("a call without a tenant is refused", func(t *testing.T) {
		o := newOutbox(t)
		emit(t, o, a, "work")
		for _, q := range []string{"SELECT o_id::text FROM events_outbox.emit('s', 'work', 'x')",
			"SELECT events_outbox.subscribe('s', 'work')::text", "SELECT events_outbox.purge('s', '{}')::text"} {
			_, err := outboxAsk[string](ctx, o, o.caller, "", q)
			if !outboxDenied(err) || strings.Contains(q, "emit") && !strings.Contains(err.Error(), "rule 4") {
				t.Errorf("%s = %v, want a refusal", q, err)
			}
		}
		n, err := outboxAsk[int](ctx, o, o.caller, "", "SELECT count(*) FROM events_outbox.outbox")
		want(t, "events that the caller path sees with no handle", n, 0, err)
		n, err = outboxAsk[int](ctx, o, o.caller, b, "SELECT count(*) FROM events_outbox.outbox")
		want(t, "events of tenant-a that the caller path of tenant-b sees", n, 0, err)
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT count(*) FROM events_outbox.outbox")
		want(t, "events that the maintenance role sees", n, 1, err)
	})

	t.Run("seq order is commit order", func(t *testing.T) {
		o := newOutbox(t)
		// A reader that sees an event sees every event of the tenant with a lower seq: the
		// seqs of each snapshot are 1 to n. A number taken from a sequence breaks this, as
		// one transaction commits after another that took a higher number.
		var writers sync.WaitGroup
		for w := range 8 {
			writers.Go(func() {
				for range 25 {
					err := o.tx(ctx, o.caller, []string{a, b}[w%2], func(tx pgx.Tx) error {
						if _, err := tx.Exec(ctx, "SELECT events_outbox.emit('s', 'work', 'x')"); err != nil {
							return err
						}
						time.Sleep(rand.N(2 * time.Millisecond))
						if w >= 6 && rand.N(2) == 0 {
							return errOutboxRollback
						}
						return nil
					})
					if err != nil && !errors.Is(err, errOutboxRollback) {
						t.Error(err)
					}
				}
			})
		}
		done := make(chan struct{})
		go func() { writers.Wait(); close(done) }()
		snapshots := 0
		for ended := false; !ended; snapshots++ {
			select {
			case <-done:
				ended = true
			default:
			}
			holes, err := outboxAsk[int](ctx, o, o.maintainer, "", `SELECT count(*) FROM
				(SELECT tenant_id FROM events_outbox.outbox GROUP BY tenant_id HAVING max(seq) <> count(*)) AS t`)
			if err != nil || holes != 0 {
				t.Errorf("snapshot %d: %d tenants miss an event below their highest seq, %v", snapshots, holes, err)
				break
			}
		}
		<-done
		if snapshots < 10 {
			t.Errorf("%d snapshots, too few to judge", snapshots)
		}
	})

	t.Run("subscriptions acknowledge apart", func(t *testing.T) {
		o := newOutbox(t)
		one, two, elsewhere := subscribe(t, o, a, "one", "work"), subscribe(t, o, a, "two", "work"), subscribe(t, o, b, "one", "work")
		if again := subscribe(t, o, a, "one", "work"); again != one {
			t.Errorf("subscribe again = %s, want %s", again, one)
		}
		for i, topic := range []string{"work", "other", "work", "work"} {
			want(t, "seq", emit(t, o, a, topic), int64(i+1), nil)
		}
		due := func(scope string) (seq int64) {
			t.Helper()
			seq, err := outboxAsk[int64](ctx, o, o.maintainer, "", `SELECT coalesce((SELECT seq FROM events_outbox.due(ARRAY[$1], ARRAY['work']) WHERE tenant_id = $2), 0)`, scope, a)
			if err != nil {
				t.Fatal(err)
			}
			return seq
		}
		for _, c := range []struct {
			what, tenant, id string
			seq              int64
			ok               bool
			one, two         int64 // the heads after it, 0 for none
		}{
			{"by another tenant", b, one, 1, false, 1, 1},
			{"of another tenant's subscription", b, elsewhere, 1, false, 1, 1},
			{"of an event of another topic", a, one, 2, false, 1, 1},
			{"of an event that is not there", a, one, 9, false, 1, 1},
			{"ahead of the head", a, one, 3, true, 1, 1},
			{"of the head", a, one, 1, true, 4, 1},
			{"again", a, one, 1, false, 4, 1},
			{"of the last", a, one, 4, true, 0, 1},
			{"by the other subscription", a, two, 1, true, 0, 3},
		} {
			ok, err := outboxAsk[bool](ctx, o, o.caller, c.tenant, ack, c.id, c.seq)
			want(t, "ack "+c.what, ok, c.ok, err)
			want(t, "head of one after the ack "+c.what, due("one"), c.one, nil)
			want(t, "head of two after the ack "+c.what, due("two"), c.two, nil)
		}
		n, err := outboxAsk[int](ctx, o, o.maintainer, "", "SELECT count(*) FROM events_outbox.ack")
		want(t, "acknowledgements kept below acked_through", n, 0, err)
		for _, r := range [][2]string{{"one", "work"}, {"one", "work"}, {"late", "nobody's"}} {
			register(t, o, r[0], r[1])
		}
		const drained = "SELECT events_outbox.drained()"
		ok, err := outboxAsk[bool](ctx, o, o.maintainer, "", drained)
		want(t, "drained with an event due to two", ok, false, err)
		for _, seq := range []int64{3, 4} {
			ok, err := outboxAsk[bool](ctx, o, o.caller, a, ack, two, seq)
			want(t, "ack of the rest", ok, true, err)
		}
		ok, err = outboxAsk[bool](ctx, o, o.maintainer, "", drained)
		want(t, "drained with nothing due", ok, true, err)
		register(t, o, "late", "other")
		ok, err = outboxAsk[bool](ctx, o, o.maintainer, "", drained)
		want(t, "drained with a subscriber that has no subscription yet", ok, false, err)
		late, err := outboxAsk[string](ctx, o, o.maintainer, "", "SELECT tenant_id || ' ' || scope || ' ' || topic FROM events_outbox.missing()")
		want(t, "missing", late, "tenant-a late other", err)
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT events_outbox.sweep('0 s')")
		want(t, "sweep", n, 3, err) // all but the event that the late one waits for
	})

	t.Run("a purge and a sweep take what no subscriber waits for", func(t *testing.T) {
		o := newOutbox(t)
		for _, tenant := range []string{a, b} {
			for _, scope := range []string{"gone", "stays"} {
				id := subscribe(t, o, tenant, scope, "work")
				if scope == "gone" {
					emit(t, o, tenant, "work")
				}
				emit(t, o, tenant, "work")
				if scope == "gone" { // an acknowledgement above a gap
					ok, err := outboxAsk[bool](ctx, o, o.caller, tenant, ack, id, 2)
					want(t, "ack", ok, true, err)
				}
			}
		}
		emit(t, o, a, "nobody's")
		emit(t, o, b, "nobody's")
		n, err := outboxAsk[int](ctx, o, o.caller, a, "SELECT events_outbox.purge('gone', NULL)") // as a nil slice
		want(t, "purge", n, 1, err)
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT count(*) FROM events_outbox.subscriber WHERE scope = 'gone'")
		want(t, "registrations of the purged scope", n, 0, err)
		left, err := outboxAsk[string](ctx, o, o.maintainer, "", "SELECT string_agg(tenant_id || ' ' || scope, ', ' ORDER BY 1) FROM (SELECT tenant_id, scope FROM events_outbox.subscription ORDER BY 1, 2) AS s")
		want(t, "subscriptions after the purge", left, "tenant-a stays, tenant-b gone, tenant-b stays", err)
		acks, err := outboxAsk[string](ctx, o, o.maintainer, "", "SELECT string_agg(tenant_id, ', ') FROM events_outbox.ack")
		want(t, "acknowledgements after the purge", acks, b, err)
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT events_outbox.sweep('1 hour')")
		want(t, "sweep of events younger than it takes", n, 0, err)
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT events_outbox.sweep('0 s')")
		want(t, "sweep", n, 2, err) // the event of each tenant that nobody subscribes to
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT count(*) FROM events_outbox.outbox")
		want(t, "events that a subscriber still waits for", n, 6, err)
	})

	t.Run("an acknowledgement of an event that a sweep takes is false", func(t *testing.T) {
		o := newOutbox(t)
		id := subscribe(t, o, a, "one", "work")
		for range 2 {
			emit(t, o, a, "work")
		}
		ok, err := outboxAsk[bool](ctx, o, o.caller, a, ack, id, 2) // above the gap of seq 1
		want(t, "ack ahead of the head", ok, true, err)
		type answer struct {
			ok  bool
			err error
		}
		again := make(chan answer, 1)
		if err := o.tx(ctx, o.maintainer, "", func(tx pgx.Tx) error {
			var n int
			if err := tx.QueryRow(ctx, "SELECT events_outbox.sweep('0 s')").Scan(&n); err != nil || n != 1 {
				t.Errorf("sweep = %d, %v; want the acknowledged event", n, err)
			}
			go func() {
				ok, err := outboxAsk[bool](ctx, o, o.caller, a, ack, id, 2)
				again <- answer{ok, err}
			}()
			return awaitWaiter(ctx, t, o, tx) // for the rows that the sweep deletes
		}); err != nil {
			t.Fatal(err)
		}
		got := <-again
		want(t, "ack of a swept event", got.ok, false, got.err)
	})

	t.Run("a relay pass that overlaps a purge brings nothing back", func(t *testing.T) {
		o := newOutbox(t)
		ask := func(what, role, tenant, query, want string, args ...any) {
			t.Helper()
			if got, err := outboxAsk[string](ctx, o, role, tenant, query, args...); err != nil || got != want {
				t.Errorf("%s = %q, %v; want %q", what, got, err, want)
			}
		}
		register(t, o, "gone", "work")
		ask("emit", o.caller, a, "SELECT o_seq::text FROM events_outbox.emit('s', 'work', 'x')", "1")
		ask("missing", o.maintainer, "", "SELECT tenant_id || ' ' || scope FROM events_outbox.missing()", "tenant-a gone")
		ask("purge", o.caller, a, "SELECT events_outbox.purge('gone', '{}')::text", "0")
		ask("subscribe in the rest of the pass", o.caller, a, "SELECT coalesce(events_outbox.subscribe('gone', 'work')::text, 'none')", "none")
		ask("subscriptions after it", o.maintainer, "", "SELECT count(*)::text FROM events_outbox.subscription", "0")
		ask("drained after it", o.maintainer, "", "SELECT events_outbox.drained()::text", "true")

		// The two at once: whichever comes first, the other waits for its end.
		const subscribe, purge = "SELECT coalesce(events_outbox.subscribe('gone', 'work')::text, 'none')", "SELECT events_outbox.purge('gone', '{}')::text"
		for _, first := range []string{subscribe, purge} {
			register(t, o, "gone", "work")
			second := map[string]string{subscribe: purge, purge: subscribe}[first]
			type answer struct {
				got string
				err error
			}
			ended := make(chan answer, 1)
			if err := o.tx(ctx, o.caller, a, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, first); err != nil {
					return err
				}
				go func() {
					got, err := outboxAsk[string](ctx, o, o.caller, a, second)
					ended <- answer{got, err}
				}()
				return awaitWaiter(ctx, t, o, tx)
			}); err != nil {
				t.Fatalf("%s, then %s: %v", first, second, err)
			}
			got, want := <-ended, map[string]string{subscribe: "1", purge: "none"}[first]
			if got.err != nil || got.got != want {
				t.Errorf("%s after %s = %q, %v; want %q", second, first, got.got, got.err, want)
			}
			ask("subscriptions after both", o.maintainer, "", "SELECT count(*)::text FROM events_outbox.subscription", "0")
		}
	})

	t.Run("a purge leaves the registration of the topics that are live", func(t *testing.T) {
		o := newOutbox(t)
		register(t, o, "half", "work")
		register(t, o, "half", "news")
		subscribe(t, o, a, "half", "work")
		n, err := outboxAsk[int](ctx, o, o.caller, a, "SELECT events_outbox.purge('half', ARRAY['work'])")
		want(t, "purge", n, 1, err)
		emit(t, o, b, "news")
		emit(t, o, b, "work")
		left, err := outboxAsk[string](ctx, o, o.maintainer, "", "SELECT string_agg(tenant_id || ' ' || scope || ' ' || topic, ', ') FROM events_outbox.missing()")
		want(t, "missing", left, "tenant-b half work", err)
		n, err = outboxAsk[int](ctx, o, o.maintainer, "", "SELECT events_outbox.sweep('0 s')")
		want(t, "sweep", n, 1, err)
	})

	t.Run("a commit rings the doorbell", func(t *testing.T) {
		o := newOutbox(t)
		pooled, err := o.runtime.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conn := pooled.Hijack()
		defer conn.Close(context.WithoutCancel(ctx))
		if _, err := conn.Exec(ctx, "LISTEN "+events.Doorbell); err != nil {
			t.Fatal(err)
		}
		if err := o.tx(ctx, o.caller, b, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT events_outbox.emit('s', 'work', 'x')"); err != nil {
				return err
			}
			return errOutboxRollback
		}); !errors.Is(err, errOutboxRollback) {
			t.Fatal(err)
		}
		id, err := outboxAsk[string](ctx, o, o.caller, a, "SELECT o_id::text FROM events_outbox.emit('s', 'work', 'secret')")
		if err != nil {
			t.Fatal(err)
		}
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		n, err := conn.WaitForNotification(wait)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(n.Payload), &got); err != nil || len(got) != 2 || got["tenant_id"] != a || got["event_id"] != id {
			t.Errorf("the notification is %s, %v; want the tenant and the event %s alone", n.Payload, err, id)
		}
	})
}

// awaitWaiter returns once another transaction waits for the end of tx.
func awaitWaiter(ctx context.Context, t *testing.T, o *outbox, tx pgx.Tx) error {
	id := txid(ctx, t, tx)
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		waits, err := outboxAsk[bool](ctx, o, o.maintainer, "", "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pid <> pg_backend_pid() AND transactionid = $1::xid)", id)
		if err != nil || waits {
			return err
		}
		if time.Now().After(end) {
			return errors.New("no transaction waits for this one")
		}
	}
}

// txid is the id of the transaction tx, in the form that pg_locks shows.
func txid(ctx context.Context, t *testing.T, tx pgx.Tx) (id string) {
	t.Helper()
	if err := tx.QueryRow(ctx, "SELECT pg_current_xact_id()::xid::text").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

var errOutboxRollback = errors.New("roll back")

// sqlRelay is the smallest provider of events over events.Outbox: it polls the functions
// of the namespace and keeps no state of its own but its live subscribers.
type sqlRelay struct {
	o    *outbox
	mu   sync.Mutex
	live map[[3]string]sqlSubscriber // by the tree of a tenant, "" for the process, scope and topic
}

type sqlSubscriber struct {
	c *kernel.Context
	h events.Handler
}

type sqlView struct {
	r     *sqlRelay
	act   *kernel.Context
	drv   driver.Driver
	tree  string
	scope func() string
}

func (r *sqlRelay) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/events-sql", Provides: []kernel.AnyKey{events.Key},
		Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey)},
		Apply: func(c *kernel.Context, _ any) error {
			drv, modules := driver.DriverKey.Of(c), launch.ModuleTableKey.Of(c)
			if err := launch.DrainedKey.Of(c).Register(c, events.Key, r.drained); err != nil {
				return err
			}
			c.Go("events-sql relay", func(std context.Context) error {
				for std.Err() == nil {
					_ = r.pass(std) // a failed delivery is tried again by the next pass
					select {
					case <-std.Done():
					case <-time.After(10 * time.Millisecond):
					}
				}
				return nil
			})
			return events.Key.ProvideFor(c, func(caller *kernel.Context) events.Events {
				tree, _ := tenants.Scope.From(caller)
				return &sqlView{r: r, act: c, drv: drv, tree: tree.Tenant(), scope: func() string {
					e, _ := kernel.EntryOf(caller)
					info, _ := modules.Lookup(e, "")
					return info.Scope
				}}
			})
		}})
}

func (v *sqlView) EmitTx(tx sql.Tx, e events.Event) error {
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	switch {
	case tx == nil:
		return events.ErrInvalidSpec
	case events.CheckTopic(e.Topic) != nil:
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx):
		return events.ErrRule4
	}
	ctx, raw := v.act.Std(), v.drv.Pgx(tx)
	if sql.OfPlatform(tx) {
		if _, err := raw.Exec(ctx, "SELECT set_config($1, $2, true)", driver.TenantSetting, tenants.Platform); err != nil {
			return err
		}
	}
	var prior string
	if err := raw.QueryRow(ctx, "SELECT current_user").Scan(&prior); err != nil {
		return err
	}
	if _, err := raw.Exec(ctx, "SET LOCAL ROLE "+outboxIdent(v.r.o.caller)); err != nil {
		return err
	}
	if _, err := raw.Exec(ctx, "SELECT events_outbox.emit($1, $2, $3)", v.scope(), e.Topic, append([]byte{}, e.Payload...)); err != nil {
		return err
	}
	_, err := raw.Exec(ctx, "SET LOCAL ROLE "+outboxIdent(prior))
	return err
}

func (v *sqlView) Subscribe(c *kernel.Context, topic string, h events.Handler) error {
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if events.CheckTopic(topic) != nil {
		return events.ErrTopicRequired
	}
	if h == nil {
		return events.ErrInvalidSpec
	}
	k := [3]string{v.tree, v.scope(), topic}
	if err := v.r.register(c.Std(), k[1], k[2]); err != nil {
		return err
	}
	return c.Effect("events:"+topic, func() (kernel.Disposer, error) {
		v.r.mu.Lock()
		defer v.r.mu.Unlock()
		if v.r.live[k].h != nil {
			return nil, events.ErrSubscribed
		}
		v.r.live[k] = sqlSubscriber{c, h}
		return func(context.Context) error {
			v.r.mu.Lock()
			defer v.r.mu.Unlock()
			delete(v.r.live, k)
			return nil
		}, nil
	})
}

func (v *sqlView) Drained(ctx context.Context) (bool, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return false, kernel.ErrInactive
	}
	defer leave()
	return v.r.drained(ctx)
}

func (r *sqlRelay) subscribers() (scopes, topics []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	scopes, topics = []string{}, []string{}
	for k := range r.live {
		scopes, topics = append(scopes, k[1]), append(topics, k[2])
	}
	return scopes, topics
}

func (r *sqlRelay) drained(ctx context.Context) (bool, error) {
	return outboxAsk[bool](ctx, r.o, r.o.maintainer, "", "SELECT events_outbox.drained()")
}

type sqlRow struct {
	Tenant, ID, Scope, Topic string
	Seq                      int64
}

// register registers a subscriber of a scope.
func (r *sqlRelay) register(ctx context.Context, scope, topic string) error {
	return r.o.tx(ctx, r.o.caller, "", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SELECT events_outbox.register($1, $2)", scope, topic)
		return err
	})
}

// again registers a live subscriber once more. The lease holds it live until that is done:
// one that leaves meanwhile may be purged, and would come back.
func (r *sqlRelay) again(ctx context.Context, k [3]string, s sqlSubscriber) error {
	leave, ok := s.c.Enter()
	if !ok {
		return nil
	}
	defer leave()
	return r.register(ctx, k[1], k[2])
}

// pass makes the missing subscriptions and delivers the head of each one.
func (r *sqlRelay) pass(ctx context.Context) error {
	r.mu.Lock()
	live := maps.Clone(r.live)
	r.mu.Unlock()
	for k, s := range live {
		if err := r.again(ctx, k, s); err != nil {
			return err
		}
	}
	scopes, topics := r.subscribers()
	list := func(query string, args ...any) (out []sqlRow, err error) {
		err = r.o.tx(ctx, r.o.maintainer, "", func(tx pgx.Tx) error {
			rows, _ := tx.Query(ctx, query, args...)
			out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[sqlRow])
			return err
		})
		return out, err
	}
	missing, err := list("SELECT tenant_id, '', scope, topic, 0::bigint FROM events_outbox.missing()")
	if err != nil {
		return err
	}
	for _, m := range missing {
		if _, err := outboxAsk[*string](ctx, r.o, r.o.caller, m.Tenant, "SELECT events_outbox.subscribe($1, $2)::text", m.Scope, m.Topic); err != nil {
			return err
		}
	}
	due, err := list("SELECT tenant_id, subscription_id::text, scope, topic, seq FROM events_outbox.due($1, $2)", scopes, topics)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range due {
		errs = append(errs, r.deliver(ctx, d))
	}
	return errors.Join(errs...)
}

func (r *sqlRelay) deliver(ctx context.Context, d sqlRow) (err error) {
	e := events.Event{Seq: d.Seq, Topic: d.Topic}
	if err := r.o.tx(ctx, r.o.caller, d.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT event_id::text, payload FROM events_outbox.outbox WHERE seq = $1", d.Seq).Scan(&e.ID, &e.Payload)
	}); err != nil {
		return err
	}
	r.mu.Lock()
	s, ok := r.live[[3]string{d.Tenant, d.Scope, d.Topic}]
	if !ok {
		s = r.live[[3]string{"", d.Scope, d.Topic}]
	}
	r.mu.Unlock()
	if s.h == nil {
		return nil
	}
	leave, ok := s.c.Enter()
	if !ok {
		return nil
	}
	defer leave()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	if err := s.h(events.Delivered(tenantsfake.As(ctx, d.Tenant)), e); err != nil {
		return err
	}
	_, err = outboxAsk[bool](ctx, r.o, r.o.caller, d.Tenant, "SELECT events_outbox.ack($1::uuid, $2)", d.ID, d.Seq)
	return err
}

// The suite of the definition holds for the SQL of the definition: a provider that adds
// only a polling relay to events.Outbox passes it on PostgreSQL.
func TestOutboxSQLPassesTheSuiteOnDSN(t *testing.T) {
	BesideOthers(t)
	outboxDSN(t)
	conformance.Run(t, func(t *testing.T) conformance.Env { _, env := mountSQLRelay(t); return env })
}

// A purge that another process runs knows no subscriber of this one, so it ends their
// registrations. The relay registers the live ones again in each pass, and an event of a
// tenant with no subscription yet still reaches them.
func TestOutboxSQLRelayRegistersAgainOnDSN(t *testing.T) {
	outboxDSN(t)
	o, env := mountSQLRelay(t)
	purgedElsewhere(t, env, func(ctx context.Context, scope string) error {
		h, _ := tenants.FromContext(ctx)
		_, err := outboxAsk[int](ctx, o, o.caller, h.Tenant(), "SELECT events_outbox.purge($1, '{}')", scope)
		return err
	})
}

// purgedElsewhere holds a provider of events to its live subscribers through a purge that
// its reconciler did not run. purge purges a scope in the tenant of ctx with no live topic.
func purgedElsewhere(t *testing.T, env conformance.Env, purge func(ctx context.Context, scope string) error) {
	var view events.Events
	var db sql.DB
	got := make(chan string, 16)
	_, scope := env.Caller(t, kernel.Define(kernel.Plugin{ID: "conformance/live", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			view, db = events.Key.Of(c), sql.Key.Of(c)
			return view.Subscribe(c, "work", func(ctx context.Context, _ events.Event) error {
				h, _ := tenants.FromContext(ctx)
				got <- h.Tenant()
				return nil
			})
		}}))
	for _, tenant := range []string{"tenant-a", "tenant-b", "tenant-c"} {
		if err := db.InTx(tenantsfake.As(t.Context(), tenant), func(tx sql.Tx) error {
			return view.EmitTx(tx, events.Event{Topic: "work"})
		}); err != nil {
			t.Fatal(err)
		}
		for end := time.After(30 * time.Second); ; {
			if err := env.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			select {
			case to := <-got:
				if to != tenant {
					continue // the event of the purged tenant, which comes once more
				}
			case <-end:
				t.Fatalf("the event of %s did not reach the live subscriber", tenant)
			default:
				continue
			}
			break
		}
		if err := purge(tenantsfake.As(t.Context(), tenant), scope); err != nil {
			t.Fatal(err)
		}
	}
}

// mountSQLRelay mounts the relay over the outbox of a new database.
func mountSQLRelay(t *testing.T) (*outbox, conformance.Env) {
	o := newOutbox(t)
	r := &sqlRelay{o: o, live: map[[3]string]sqlSubscriber{}}
	var mu sync.Mutex
	rows := map[kernel.Entry]launch.ModuleInfo{}
	lf, lp := launchfake.New()
	lf.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		mu.Lock()
		defer mu.Unlock()
		m, ok := rows[e]
		return m, ok
	}
	var platform sql.Platform
	views := kernel.Define(kernel.Plugin{ID: "conformance/views", Inject: []kernel.Dep{kernel.Need(sql.PlatformKey)},
		Apply: func(c *kernel.Context, _ any) error { platform = sql.PlatformKey.Of(c); return nil }})
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp, o.bundle.Plugin, views)
	mount := func(t *testing.T, p kernel.Plugin) *kernel.Fiber {
		f := root.Plugin(p, nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		return f
	}
	p, drained := r.plugin(), lf.Registration()
	tenant := func(ctx context.Context) string { h, _ := tenants.FromContext(ctx); return h.Tenant() }
	return o, conformance.Env{
		Root: root, Provider: mount(t, p), Platform: platform, Drained: drained.Drained, Disposed: drained.Disposed,
		Sweep: func(ctx context.Context) error {
			_, err := outboxAsk[int](ctx, o, o.maintainer, "", "SELECT events_outbox.sweep('0 s')")
			return err
		},
		Remount: func(t *testing.T) *kernel.Fiber { return mount(t, p) },
		Caller: func(t *testing.T, p kernel.Plugin) (*kernel.Fiber, string) {
			apply := p.Apply
			p.Apply = func(c *kernel.Context, cfg any) error {
				e, _ := kernel.EntryOf(c)
				mu.Lock()
				rows[e] = launch.ModuleInfo{ID: p.ID, Scope: p.ID}
				mu.Unlock()
				return apply(c, cfg)
			}
			return mount(t, p), p.ID
		},
		Settle: func(context.Context) error { time.Sleep(10 * time.Millisecond); return nil },
		Purge: func(ctx context.Context, scope string) error {
			live := []string{}
			scopes, topics := r.subscribers()
			for i, s := range scopes {
				if s == scope {
					live = append(live, topics[i])
				}
			}
			_, err := outboxAsk[int](ctx, o, o.caller, tenant(ctx), "SELECT events_outbox.purge($1, $2)", scope, live)
			return err
		},
		Residue: func(ctx context.Context, scope string) (int, error) {
			return outboxAsk[int](ctx, o, o.caller, tenant(ctx), `SELECT count(DISTINCT s.id) + count(a.seq) FROM events_outbox.subscription s
				LEFT JOIN events_outbox.ack a ON a.subscription_id = s.id WHERE s.scope = $1`, scope)
		},
		CallerRows: func(ctx context.Context) (int, error) {
			return outboxAsk[int](ctx, o, o.caller, tenant(ctx), "SELECT count(*) FROM events_outbox.outbox")
		},
		ReadOutside: func(ctx context.Context) error {
			_, err := outboxAsk[int](ctx, o, o.maintainer, "", "SELECT count(*) FROM conformance.conformance_state")
			if err != nil && !outboxDenied(err) {
				t.Errorf("the relay's read of another plugin's table = %v, want it denied", err)
			}
			return err
		},
		WriteAs: func(ctx context.Context, provider bool, topic string) error {
			role := o.stranger
			if provider {
				role = o.caller
			}
			_, err := outboxAsk[int64](ctx, o, role, tenant(ctx), "SELECT o_seq FROM events_outbox.emit('written', $1, 'x')", topic)
			return err
		},
	}
}
