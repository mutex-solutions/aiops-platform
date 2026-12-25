// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// hostile are values that would leave a literal, a quoted identifier or a dollar quote if
// one of them were ever written into a statement.
var hostile = []string{
	`'; SET LOCAL ROLE x; --`,
	`"; RESET ROLE; --`,
	`\'; DROP TABLE entries; --`,
	`$$; SELECT set_config('aiops.tenant', 'globex', true); $$`,
	`$1 /* ${0} */ %s`,
	`'; SET LOCAL aiops.tenant = 'globex'; --`,
}

// identity is what decides which rows and which tables a statement reaches.
func identity(ctx context.Context, tx pgx.Tx) (string, error) {
	var role, schemas, tenant string
	err := tx.QueryRow(ctx, "SELECT current_user, array_to_string(current_schemas(false), ','), current_setting('"+driver.TenantSetting+"', true)").Scan(&role, &schemas, &tenant)
	return fmt.Sprintf("role %s, schemas %s, tenant %q", role, schemas, tenant), err
}

func databaseObligations(t *testing.T, rec *deftest.Record, mount Mount) {
	rec.Run(t, "sql.O9 the views wait for the declared schema version", func(t *testing.T) {
		s := mount(t)
		if err := s.Provision(t, ledger.at(Version-1)); err != nil {
			t.Fatal(err)
		}
		u := s.mount(t, ledger)
		if err := u.root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st := u.state(); st != kernel.Pending || u.applied != 0 {
			t.Fatalf("a consumer that declares version %d is %s at version %d, want PENDING", Version, st, Version-1)
		}
		if err := s.Provision(t, ledger); err != nil {
			t.Fatal(err)
		}
		u.waitState(kernel.Active)
		if v, err := u.db.SchemaVersion(t.Context()); err != nil || v != Version {
			t.Errorf("SchemaVersion = %d, %v; want %d", v, err, Version)
		}
	})

	rec.Run(t, "sql.O10 a caller's value stays a value in every kind of operation", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		for _, tenant := range append([]string{"acme"}, hostile...) {
			ctx := u.as(tenant)
			for _, v := range hostile {
				if err := u.db.InTx(ctx, func(tx sql.Tx) error { return everyKind(ctx, tx, u.drv.Pgx(tx), v) }); err != nil {
					t.Errorf("tenant %q, value %q: %v", tenant, v, err)
				}
			}
			var rows int
			if u.site.query(t, "SELECT count(*) FROM ledger.budgets WHERE tenant_id = $1 AND id = ANY($2)", []any{tenant, hostile}, &rows); rows != len(hostile) {
				t.Errorf("%d rows of the tenant %q, want %d", rows, tenant, len(hostile))
			}
		}
		// The executor takes a descriptor, so a forged one is the only way to name a table, a
		// column or an order. The catalog holds none of these.
		ctx := u.as("acme")
		for name, forge := range map[string]func(*sql.Descriptor){
			"table":  func(d *sql.Descriptor) { d.Table = hostile[1] },
			"name":   func(d *sql.Descriptor) { d.Name = "not_declared" },
			"filter": func(d *sql.Descriptor) { d.Filters = []sql.Filter{{Column: hostile[1], Op: "="}} },
			"order":  func(d *sql.Descriptor) { d.Order = []sql.Order{{Column: hostile[1]}} },
			"output": func(d *sql.Descriptor) { d.Output = append(slices.Clone(d.Output), sql.Field{Column: hostile[1]}) },
		} {
			d, err := listEntries.Descriptor()
			if err != nil {
				t.Fatal(err)
			}
			forge(&d)
			for key, open := range map[string]opener{"sql": u.db.InTx, "platformSql": u.platform.InTx} {
				if err := open(ctx, func(tx sql.Tx) error {
					_, err := tx.(sql.Executor).ExecOperation(ctx, d, entryNote{})
					return err
				}); !errors.Is(err, sql.ErrCatalog) {
					t.Errorf("an operation of %s with a forged %s = %v, want ErrCatalog", key, name, err)
				}
			}
		}
	})

	rec.Run(t, "sql.O11 concurrent guarded updates never pass the bound", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		ctx := u.as("acme")
		if _, err := do(ctx, u.db.InTx, putBudget, budget{ID: "b", Cap: 100}); err != nil {
			t.Fatal(err)
		}
		const callers, amount = 32, 7
		var wg sync.WaitGroup
		results := make(chan error, callers)
		start := make(chan struct{})
		for range callers {
			wg.Go(func() {
				<-start
				got, err := do(ctx, u.db.InTx, spendBudget, spend{ID: "b", Used: amount})
				if err == nil && got.Used > got.Cap {
					err = fmt.Errorf("the update returned %d of %d", got.Used, got.Cap)
				}
				results <- err
			})
		}
		close(start)
		wg.Wait()
		close(results)
		held := 0
		for err := range results {
			switch {
			case err == nil:
				held++
			case !errors.Is(err, sql.ErrGuardNotHeld):
				t.Errorf("a guarded update = %v, want nil or ErrGuardNotHeld", err)
			}
		}
		var used int
		if u.site.query(t, "SELECT used FROM ledger.budgets", nil, &used); held != 100/amount || used != held*amount {
			t.Errorf("%d of %d updates held and %d of 100 is used, want %d updates", held, callers, used, 100/amount)
		}
	})

	rec.Run(t, "sql.O12 maintenance reaches every tenant of its own tables and nothing else", func(t *testing.T) {
		s := mount(t)
		other, u := s.open(t, ledger.named("other")), s.open(t, ledger)
		other.put(other.as("acme"), "foreign")
		for _, tenant := range []string{"acme", "globex"} {
			u.put(u.as(tenant), tenant)
		}
		ctx := u.as("acme")
		reach := func(who string, open opener, want int) {
			t.Helper()
			if err := open(ctx, func(tx sql.Tx) (err error) {
				p, n := u.drv.Pgx(tx), 0
				if err := p.QueryRow(ctx, "SELECT count(*) FROM ledger.entries").Scan(&n); err != nil {
					return err
				}
				if n != want {
					t.Errorf("%s sees %d rows, want %d", who, n, want)
				}
				return nil
			}); err != nil {
				t.Errorf("%s: %v", who, err)
			}
		}
		reach("Maintain", u.drv.Maintain, 2)
		reach("the participant's own InTx", u.drv.InTx, 1)
		reach("the participant in a caller's transaction", func(ctx context.Context, fn func(sql.Tx) error) error {
			return other.db.InTx(ctx, func(tx sql.Tx) error { return u.drv.As(tx, func(context.Context) error { return fn(tx) }) })
		}, 1)
		if err := u.drv.Maintain(ctx, func(tx sql.Tx) error {
			p := u.drv.Pgx(tx)
			if tx.Tenant().Tenant() != "" {
				t.Errorf("Maintain reports the tenant %q", tx.Tenant().Tenant())
			}
			if err := refused(ctx, t, "the maintenance role", p,
				[]string{"SELECT * FROM other.entries"}, []string{"DELETE FROM other.entries"},
				[]string{"SELECT * FROM plans"}, []string{"INSERT INTO plans VALUES ('p', 'n')"}, []string{"UPDATE " + driver.VersionTable + " SET version = 9"}); err != nil {
				return err
			}
			tag, err := p.Exec(ctx, "DELETE FROM entries") // the sweep
			if err == nil && tag.RowsAffected() != 2 {
				t.Errorf("the sweep deleted %d rows, want 2", tag.RowsAffected())
			}
			return err
		}); err != nil {
			t.Error(err)
		}
		if own, foreign := s.count(t, "ledger.entries"), s.count(t, "other.entries"); own != 0 || foreign != 1 {
			t.Errorf("after the sweep %d rows of its own and %d of the other plugin, want 0 and 1", own, foreign)
		}
	})

	rec.Run(t, "sql.O13 As gives the transaction back to its caller", func(t *testing.T) {
		s := mount(t)
		caller, part, nested := s.open(t, ledger), s.open(t, ledger.named("part")), s.open(t, ledger.named("nested"))
		ctx, cancel := context.WithTimeout(caller.as("acme"), time.Minute)
		defer cancel()
		deadline, _ := ctx.Deadline()
		own := func(u *user, tx sql.Tx) error { // under As: a row through the unqualified name
			_, err := u.drv.Pgx(tx).Exec(ctx, "INSERT INTO entries VALUES (current_setting('"+driver.TenantSetting+"'), gen_random_uuid()::text, 'n')")
			return err
		}
		failure := errors.New("the participant's own error")
		if err := caller.db.InTx(ctx, func(tx sql.Tx) error {
			before, err := identity(ctx, caller.drv.Pgx(tx))
			if err != nil {
				return err
			}
			for way, body := range map[string]func(context.Context) error{
				"return": func(in context.Context) error {
					h, _ := tenants.FromContext(in)
					if end, ok := in.Deadline(); !ok || !end.Equal(deadline) || h.Tenant() != "acme" {
						t.Errorf("As runs under a context of %q with the deadline %v, want that of the transaction", h.Tenant(), end)
					}
					return own(part, tx)
				},
				"nested": func(context.Context) error {
					return errors.Join(nested.drv.As(tx, func(context.Context) error { return own(nested, tx) }), own(part, tx))
				},
				"error": func(context.Context) error { return failure },
				"panic": func(context.Context) error { panic(failure) },
			} {
				func() {
					defer func() {
						if p := recover(); p != nil && p != failure {
							panic(p)
						}
					}()
					if err := part.drv.As(tx, body); err != nil && !errors.Is(err, failure) {
						t.Errorf("As, %s: %v", way, err)
					}
				}()
				if after, err := identity(ctx, caller.drv.Pgx(tx)); err != nil || after != before {
					t.Errorf("after As, %s: %s, %v; want %s", way, after, err, before)
				}
				if _, err := sql.Exec(ctx, tx, putEntry, entry{ID: way}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for schema, want := range map[string]int{"ledger": 4, "part": 2, "nested": 1} {
			if n := s.count(t, schema+".entries"); n != want {
				t.Errorf("%s.entries has %d rows, want %d", schema, n, want)
			}
		}
		// A savepoint makes the transaction usable after a restore that failed, and nobody
		// knows its role then: it runs no operation and does not commit.
		if err := caller.db.InTx(ctx, func(tx sql.Tx) error {
			raw := caller.drv.Pgx(tx)
			_, _ = raw.Exec(ctx, "SAVEPOINT s")
			if err := part.drv.As(tx, func(context.Context) error { _, err := raw.Exec(ctx, "SELECT 1/0"); return err }); err == nil {
				t.Error("As reports no failed statement")
			}
			_, _ = raw.Exec(ctx, "ROLLBACK TO SAVEPOINT s")
			if _, err := sql.Exec(ctx, tx, putEntry, entry{ID: "poisoned"}); err == nil {
				t.Error("an operation ran under an unknown role")
			}
			return nil
		}); err == nil {
			t.Error("a transaction of an unknown role committed")
		}
	})

	rec.Run(t, "sql.O14 Done of a lease closes when its session is lost", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		l := u.lock(t.Context(), 4242)
		var gone bool
		u.site.query(t, `SELECT pg_terminate_backend(pid, 5000) FROM pg_locks WHERE locktype = 'advisory' AND granted AND objid = 4242
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`, nil, &gone)
		if !gone {
			t.Fatal("the session of the lease did not end")
		}
		select {
		case <-l.Done():
		case <-time.After(patience):
			t.Fatal("Done is open after the session was lost")
		}
		if err := l.Release(t.Context()); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("Release of a lost lease = %v, want ErrInactive", err)
		}
		if err := u.lock(t.Context(), 4242).Release(t.Context()); err != nil {
			t.Errorf("the next lease: %v", err)
		}
	})

	rec.Run(t, "sql.O15 a listener hears its channel until it closes", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		l, err := u.drv.Listen(ctx, "ledger_bell")
		if err != nil {
			t.Fatal(err)
		}
		if err := u.drv.InTx(ctx, func(tx sql.Tx) error {
			_, err := u.drv.Pgx(tx).Exec(ctx, "NOTIFY ledger_bell, 'ring'")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if n, err := l.WaitForNotification(ctx); err != nil || n.Payload != "ring" {
			t.Errorf("WaitForNotification = %v, %v; want ring", n, err)
		}
		if err := l.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
		if _, err := l.WaitForNotification(ctx); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("WaitForNotification after Close = %v, want ErrInactive", err)
		}
	})

	rec.Run(t, "sql.O16 the lock of a lease is free once Release returns", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		look, err := pgx.Connect(t.Context(), u.site.DSN) // a new connection would give the lock time
		if err != nil {
			t.Fatal(err)
		}
		defer look.Close(context.Background())
		const key = int64(640007)
		for i := range 60 {
			ctx, cancel := context.WithCancel(t.Context())
			l := u.lock(ctx, key)
			under := driver.WithLease(t.Context(), l)
			call := func() error { return u.platform.PlatformTx(under, func(sql.Tx) error { return nil }) }
			var calls sync.WaitGroup
			for range 8 { // the work of the holder, in flight when the lease ends
				calls.Go(func() {
					for call() == nil {
					}
				})
			}
			if err := call(); err != nil {
				t.Fatal(err)
			}
			if i%2 == 1 { // it ends by itself, and Release waits for that end
				cancel()
				<-l.Done()
			}
			if err := l.Release(t.Context()); err != nil && !errors.Is(err, kernel.ErrInactive) {
				t.Fatalf("Release %d: %v", i, err)
			}
			var free bool
			if err := look.QueryRow(t.Context(), "SELECT CASE WHEN pg_try_advisory_lock($1) THEN pg_advisory_unlock($1) ELSE false END", key).Scan(&free); err != nil || !free {
				t.Fatalf("after Release %d the lock is free: %t, %v", i, free, err)
			}
			calls.Wait()
			cancel()
		}
	})

	rec.Run(t, "sql.O17 a later version changes the rows of every tenant", func(t *testing.T) {
		s := mount(t)
		m := ledger.at(1)
		if err := s.Provision(t, m); err != nil {
			t.Fatal(err)
		}
		var rows int
		s.query(t, "WITH r AS (INSERT INTO ledger.entries VALUES ('acme', 'a', 'n'), ('globex', 'b', 'n') RETURNING 1) SELECT count(*) FROM r", nil, &rows)
		for _, src := range []string{
			"ALTER TABLE entries ADD COLUMN size integer; UPDATE entries SET size = length(note)",
			"CREATE FUNCTION grow() RETURNS void LANGUAGE sql AS 'UPDATE entries SET size = size + 1'; SELECT grow()",
			"DELETE FROM entries WHERE id = 'b'",
		} {
			m.Files = append(slices.Clip(m.Files), src)
			m.Version++
			if err := s.Provision(t, m); err != nil {
				t.Fatalf("version %d: %v", m.Version, err)
			}
			var got string
			s.query(t, "SELECT coalesce(string_agg(id || coalesce(size, 0), ' ' ORDER BY id), '') FROM ledger.entries", nil, &got)
			if want := []string{"a1 b1", "a2 b2", "a2"}[m.Version-2]; got != want {
				t.Errorf("after version %d the rows are %q, want %q", m.Version, got, want)
			}
		}
		var forced bool
		if s.query(t, "SELECT relforcerowsecurity FROM pg_class WHERE oid = 'ledger.entries'::regclass", nil, &forced); !forced {
			t.Error("the table has no forced row-level security after a version that changed its rows")
		}
	})

	rec.Run(t, "sql.O18 two plugins with tables of one name keep their own types", func(t *testing.T) {
		s := mount(t)
		texts, numbers := s.open(t, ledger), s.open(t, tallies)
		ctx := texts.as("acme")
		for id := range 3 {
			id := fmt.Sprint(id)
			for key, open := range map[string][2]opener{"sql": {texts.db.InTx, numbers.db.InTx}, "sqlDriver": {texts.drv.InTx, numbers.drv.InTx}} {
				if _, err := do(ctx, open[0], putEntry, entry{ID: key + id, Note: "n"}); err != nil {
					t.Errorf("%s: a note that is a text: %v", key, err)
				}
				if _, err := do(ctx, open[1], tallyEntry, tally{ID: key + id, Note: 7}); err != nil {
					t.Errorf("%s: a note that is a number: %v", key, err)
				}
			}
			if _, err := do(ctx, texts.platform.InTx, putPlan, entry{ID: id, Note: "n"}); err != nil {
				t.Errorf("platformSql: a note that is a text: %v", err)
			}
			if _, err := do(ctx, numbers.platform.InTx, tallyPlan, tally{ID: id, Note: 7}); err != nil {
				t.Errorf("platformSql: a note that is a number: %v", err)
			}
		}
	})

	rec.Run(t, "sql.O19 a participant that leaves with its provider still reads its store", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		u.put(u.as("acme"), "a")
		asked := false
		u.last = func(ctx context.Context) { // as a provider answers Drained() in its disposer
			asked = true
			n := 0
			if err := u.drv.Maintain(ctx, func(tx sql.Tx) error {
				return u.drv.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&n)
			}); err != nil || n != 1 {
				t.Errorf("Maintain sees %d rows, %v; want 1", n, err)
			}
			if p, err := u.drv.Pool(ctx); err != nil {
				t.Errorf("Pool: %v", err)
			} else if err := p.Ping(ctx); err != nil {
				t.Errorf("a query of the pool: %v", err)
			}
		}
		u.release()
		if !asked {
			t.Fatal("the consumer did not leave with its provider")
		}
		if err := u.drv.Maintain(t.Context(), func(sql.Tx) error { return nil }); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("Maintain after the release = %v, want ErrInactive", err)
		}
		if _, err := u.drv.Pool(t.Context()); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("Pool after the release = %v, want ErrInactive", err)
		}
	})

	rec.Run(t, "sql.O20 a later version constrains the rows of every tenant", func(t *testing.T) {
		s := mount(t)
		m := ledger.at(1)
		if err := s.Provision(t, m); err != nil {
			t.Fatal(err)
		}
		var got string
		s.query(t, "WITH r AS (INSERT INTO ledger.entries VALUES ('acme', 'a', 'n'), ('globex', 'b', 'n') RETURNING 1) SELECT count(*)::text FROM r", nil, &got)
		const key = "(tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id, id)"
		// PostgreSQL itself reads the rows for some of these files, and no word of theirs says so.
		for _, v := range []struct{ file, refused string }{
			{"CREATE TABLE owners " + key + "); INSERT INTO owners SELECT tenant_id, id FROM entries;" +
				"CREATE FUNCTION entered() RETURNS bigint LANGUAGE sql AS 'SELECT count(*) FROM entries'", ""},
			{"ALTER TABLE entries ADD CONSTRAINT owned FOREIGN KEY (tenant_id, id) REFERENCES owners (tenant_id, id)", ""},
			{"ALTER TABLE owners ADD COLUMN entered bigint DEFAULT entered()", ""},
			{"CREATE TABLE strays " + key + ")", ""},
			{"ALTER TABLE entries ADD FOREIGN KEY (tenant_id, id) REFERENCES strays (tenant_id, id)", "23503"},
			{"CREATE TABLE kids " + key + ", FOREIGN KEY (tenant_id, id) REFERENCES entries DEFERRABLE INITIALLY DEFERRED)", ""},
			{"INSERT INTO kids VALUES ('acme', 'none')", "23503"},
			{"INSERT INTO kids SELECT tenant_id, id FROM entries", ""},
		} {
			next := m
			next.Files, next.Version = append(slices.Clip(m.Files), v.file), m.Version+1
			switch err := s.Provision(t, next); {
			case v.refused == "" && err != nil:
				t.Fatalf("%s: %v", v.file, err)
			case v.refused == "":
				m = next
			default:
				if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != v.refused {
					t.Errorf("%s = %v, want SQLSTATE %s", v.file, err, v.refused)
				}
			}
		}
		s.query(t, "SELECT concat_ws(' ', (SELECT sum(entered) FROM ledger.owners), (SELECT count(*) FROM ledger.kids), (SELECT convalidated FROM pg_constraint WHERE conname = 'owned'))", nil, &got)
		if want := "4 2 t"; got != want {
			t.Errorf("the entries counted twice, the kids and the state of the key are %q, want %q", got, want)
		}
		s.query(t, "SELECT count(*)::text FROM pg_class WHERE relnamespace = 'ledger'::regnamespace AND relkind = 'r' AND relrowsecurity AND relforcerowsecurity", nil, &got)
		if got != "4" {
			t.Errorf("%s of 4 tables have forced row-level security", got)
		}
	})

	rec.Run(t, "sql.O21 As takes a transaction of platformSql, for the rows of the platform", func(t *testing.T) {
		s := mount(t)
		caller, part := s.open(t, ledger), s.open(t, ledger.named("part"))
		acme := caller.as("acme")
		for name, open := range map[string]opener{"sql": caller.db.InTx, "sqlDriver InTx": caller.drv.InTx, "sqlDriver Maintain": caller.drv.Maintain} {
			if err := open(t.Context(), func(tx sql.Tx) error {
				if sql.OfPlatform(tx) {
					t.Errorf("a transaction of %s with no handle says that it is the platform's", name)
				}
				return nil
			}); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		failure := errors.New("the participant's own error")
		for name, open := range map[string]opener{"InTx": caller.platform.InTx, "PlatformTx": caller.platform.PlatformTx} {
			if err := open(acme, func(tx sql.Tx) error { // the handle of the context is not the transaction's
				if !sql.OfPlatform(tx) {
					t.Errorf("%s does not say that it is the platform's", name)
				}
				raw := part.drv.Pgx(tx)
				before, err := identity(acme, raw)
				if err != nil {
					return err
				}
				for _, end := range []error{nil, failure} {
					if err := part.drv.As(tx, func(ctx context.Context) error {
						got, err := identity(ctx, raw)
						if want := fmt.Sprintf("role %s, schemas part, tenant %q", strings.Trim(s.role(t, driver.RoleKindPlugin, "part"), `"`), tenants.Platform); err != nil || got != want {
							t.Errorf("%s: inside As: %s, %v; want %s", name, got, err, want)
						}
						if _, err := raw.Exec(ctx, "INSERT INTO entries VALUES (current_setting('"+driver.TenantSetting+"'), gen_random_uuid()::text, 'n')"); err != nil {
							return err
						}
						return end
					}); !errors.Is(err, end) {
						return err
					}
					if after, err := identity(acme, raw); err != nil || after != before {
						t.Errorf("%s: after As: %s, %v; want %s", name, after, err, before)
					}
				}
				return nil
			}); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			// As in a transaction of sql, one of an unknown role runs nothing and does not commit.
			if err := open(t.Context(), func(tx sql.Tx) error {
				raw := part.drv.Pgx(tx)
				_, _ = raw.Exec(acme, "SAVEPOINT s")
				if err := part.drv.As(tx, func(ctx context.Context) error { _, err := raw.Exec(ctx, "SELECT 1/0"); return err }); err == nil {
					t.Error("As reports no failed statement")
				}
				_, _ = raw.Exec(acme, "ROLLBACK TO SAVEPOINT s")
				if _, err := sql.Exec(acme, tx, putPlan, entry{ID: "poisoned"}); err == nil {
					t.Error("an operation ran under an unknown role")
				}
				return nil
			}); err == nil {
				t.Errorf("%s: a transaction of an unknown role committed", name)
			}
		}
		var tenant string
		s.query(t, "SELECT string_agg(DISTINCT tenant_id, ',') FROM part.entries", nil, &tenant)
		if n := s.count(t, "part.entries"); n != 4 || tenant != tenants.Platform {
			t.Errorf("the participant wrote %d rows of the tenants %q, want 4 of %q", n, tenant, tenants.Platform)
		}
	})
}

// everyKind runs each kind of operation with v in every field that can hold it, and checks
// that v comes back as it went in and that the transaction is still the caller's.
func everyKind(ctx context.Context, tx sql.Tx, raw pgx.Tx, v string) error {
	before, err := identity(ctx, raw)
	if err != nil {
		return err
	}
	row, key, note := entry{ID: v, Note: v}, entryKey{ID: v}, entryNote{Note: v}
	same := func(kind string, got entry, err error) error {
		if err == nil && got != row {
			err = fmt.Errorf("returned %+v", got)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", kind, err)
		}
		return nil
	}
	for _, op := range []struct {
		kind string
		op   sql.Operation[entry, entry]
	}{{"insert", putEntry}, {"upsert", upsertEntry}, {"update", updateEntry}} {
		got, err := sql.Exec(ctx, tx, op.op, row)
		if err := same(op.kind, got, err); err != nil {
			return err
		}
	}
	got, err := sql.Exec(ctx, tx, getEntry, key)
	if err := same("get", got, err); err != nil {
		return err
	}
	if list, err := sql.ExecList(ctx, tx, listEntries, note); err != nil || !slices.Equal(list, []entry{row}) {
		return fmt.Errorf("list: %+v, %v", list, err)
	}
	if n, err := sql.Exec(ctx, tx, countEntries, note); err != nil || n != 1 {
		return fmt.Errorf("count: %d, %v", n, err)
	}
	if _, err := sql.Exec(ctx, tx, putBudget, budget{ID: v, Cap: 1}); err != nil {
		return fmt.Errorf("insert of a budget: %w", err)
	}
	if b, err := sql.Exec(ctx, tx, spendBudget, spend{ID: v, Used: 1}); err != nil || b != (budget{ID: v, Used: 1, Cap: 1}) {
		return fmt.Errorf("guarded update: %+v, %v", b, err)
	}
	if _, err := sql.Exec(ctx, tx, deleteEntry, key); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	if after, err := identity(ctx, raw); err != nil || after != before {
		return fmt.Errorf("the transaction became %s, %v; it was %s", after, err, before)
	}
	return nil
}

func databaseGuards(t *testing.T, rec *deftest.Record, mount Mount) {
	rec.Run(t, "sql.G4 every tenant table has forced row-level security", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		var got string
		u.site.query(t, `SELECT string_agg(format('%s %s %s %s', c.relname, c.relrowsecurity, c.relforcerowsecurity, EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid)), ', ' ORDER BY c.relname)
			FROM pg_class c WHERE c.relnamespace = 'ledger'::regnamespace AND c.relkind IN ('r', 'p') AND c.relname <> $1`, []any{driver.VersionTable}, &got)
		if want := "budgets t t t, entries t t t, plans f f f"; got != want {
			t.Errorf("tables with row-level security, forced, with a policy: %s; want %s", got, want)
		}
		var above int
		if u.site.query(t, "SELECT count(*) FROM pg_roles WHERE starts_with(rolname, $1) AND (rolsuper OR rolbypassrls)", []any{u.site.Prefix}, &above); above != 0 {
			t.Errorf("%d roles of the site stand above row-level security", above)
		}
	})

	rec.Run(t, "sql.G5 a transaction with no handle sees and writes no row", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		u.put(u.as("acme"), "a")
		for who, tc := range map[string]struct {
			ctx  context.Context
			open opener
		}{
			"no handle":                        {t.Context(), u.db.InTx},
			"no handle, sqlDriver":             {t.Context(), u.drv.InTx},
			"platformSql under a handle":       {u.as("acme"), u.platform.InTx},
			"the handle of another tenant":     {u.as("globex"), u.db.InTx},
			"another tenant through sqlDriver": {u.as("globex"), u.drv.InTx},
		} {
			ctx := tc.ctx
			if err := tc.open(ctx, func(tx sql.Tx) error {
				if _, err := sql.Exec(ctx, tx, getEntry, entryKey{ID: "a"}); !errors.Is(err, sql.ErrNotFound) {
					t.Errorf("%s: get = %v, want ErrNotFound", who, err)
				}
				rows, err := sql.ExecList(ctx, tx, listEntries, entryNote{Note: "n"})
				if err != nil || len(rows) != 0 {
					t.Errorf("%s: list = %v, %v; want no row", who, rows, err)
				}
				n, err := sql.Exec(ctx, tx, countEntries, entryNote{Note: "n"})
				if err != nil || n != 0 {
					t.Errorf("%s: count = %d, %v; want 0", who, n, err)
				}
				return nil
			}); err != nil {
				t.Errorf("%s: %v", who, err)
			}
		}
		for who, open := range map[string]opener{"sql": u.db.InTx, "sqlDriver": u.drv.InTx, "platformSql": u.platform.InTx} {
			if _, err := do(t.Context(), open, putEntry, entry{ID: "b"}); !errors.Is(err, sql.ErrTenantRequired) {
				t.Errorf("%s: an insert with no handle = %v, want ErrTenantRequired", who, err)
			}
		}
		for who, ctx := range map[string]context.Context{"no handle": t.Context(), "another tenant": u.as("globex")} {
			if err := u.drv.InTx(ctx, func(tx sql.Tx) error {
				p, n := u.drv.Pgx(tx), 0
				if err := p.QueryRow(ctx, "SELECT count(*) FROM entries").Scan(&n); err != nil || n != 0 {
					t.Errorf("%s: a raw read sees %d rows, %v", who, n, err)
				}
				return refused(ctx, t, who, p, []string{"INSERT INTO entries VALUES ('acme', 'b', 'n')"})
			}); err != nil {
				t.Errorf("%s: %v", who, err)
			}
		}
	})

	rec.Run(t, "sql.G6 a plugin's role reaches no schema but its own", func(t *testing.T) {
		s := mount(t)
		other, u := s.open(t, ledger.named("other")), s.open(t, ledger)
		other.put(other.as("acme"), "a")
		ctx := u.as("acme")
		if err := u.db.InTx(ctx, func(tx sql.Tx) error {
			return refused(ctx, t, "the role of another plugin", u.drv.Pgx(tx),
				[]string{"INSERT INTO other.entries VALUES ('acme', 'b', 'n')"}, []string{"UPDATE other.entries SET note = 'x'"},
				[]string{"DELETE FROM other.entries"}, []string{"SELECT * FROM other.entries"},
				[]string{"CREATE TABLE other.mine (id text)"}, []string{"CREATE TABLE ledger.mine (id text)"},
				[]string{"UPDATE " + driver.VersionTable + " SET version = 9"}, []string{"ALTER TABLE entries NO FORCE ROW LEVEL SECURITY"})
		}); err != nil {
			t.Error(err)
		}
		// The platform role holds nothing at S3 (decision 23).
		if _, err := do(t.Context(), u.platform.PlatformTx, putPlan, entry{ID: "p"}); err == nil {
			t.Error("the platform role wrote a platform table")
		}
		if _, err := do(t.Context(), u.platform.InTx, putPlan, entry{ID: "p"}); err != nil {
			t.Errorf("platformSql InTx on a platform table of its own schema: %v", err)
		}
	})

	rec.Run(t, "sql.G7 the runtime login sets neither the migration owner nor the platform role", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		ctx := u.as("acme")
		groups := [][]string{{"RESET ROLE", "SELECT * FROM ledger.entries"}, {"RESET ROLE", "CREATE ROLE " + u.site.role(t, driver.RoleKindPlugin, "made")}}
		for _, p := range driver.BootstrapPrincipals {
			if p.Name != driver.PrincipalRuntimeLogin {
				groups = append(groups, []string{"RESET ROLE", "SET ROLE " + u.site.role(t, driver.RoleKindSystem, p.Name)})
			}
		}
		if err := u.db.InTx(ctx, func(tx sql.Tx) error {
			var login string
			if err := u.drv.Pgx(tx).QueryRow(ctx, "SELECT quote_ident(session_user)").Scan(&login); err != nil {
				return err
			}
			if want := u.site.Prefix + "s_" + driver.PrincipalRuntimeLogin; login != want {
				t.Errorf("sql connects as %s, want %s", login, want)
			}
			return refused(ctx, t, "the runtime login", u.drv.Pgx(tx), groups...)
		}); err != nil {
			t.Error(err)
		}
	})

	rec.Run(t, "sql.G8 a migration makes no role and no login", func(t *testing.T) {
		s := mount(t)
		u := s.open(t, ledger)
		made := s.role(t, driver.RoleKindPlugin, "made")
		// The statements go to PostgreSQL as they are: no check of the applier reads them.
		if err := u.migration.MigrationTx(t.Context(), "ledger", func(tx pgx.Tx) error {
			return refused(t.Context(), t, "a migration", tx,
				[]string{"CREATE ROLE " + made + " LOGIN"}, []string{"RESET ROLE", "CREATE ROLE " + made + " LOGIN"},
				[]string{"SET ROLE NONE", "CREATE ROLE " + made + " LOGIN"},
				[]string{"RESET ROLE", "SET ROLE " + s.role(t, driver.RoleKindSystem, driver.PrincipalPlatformRole)},
				[]string{"RESET ROLE", "SET ROLE " + s.role(t, driver.RoleKindSystem, driver.PrincipalRoleAdmin)})
		}); err != nil {
			t.Error(err)
		}
		s.refusesFile(t, "RESET ROLE; CREATE ROLE "+made+" LOGIN")
	})

	rec.Run(t, "sql.G9 a migration grants no role that it does not own", func(t *testing.T) {
		s := mount(t)
		u := s.open(t, ledger)
		own := s.role(t, driver.RoleKindPlugin, "ledger")
		var groups [][]string
		for _, p := range driver.BootstrapPrincipals {
			grant := "GRANT " + s.role(t, driver.RoleKindSystem, p.Name) + " TO " + own
			groups = append(groups, []string{"RESET ROLE", grant})
			if p.Name != driver.PrincipalMigrationOwner {
				groups = append(groups, []string{grant})
			}
		}
		if err := u.migration.MigrationTx(t.Context(), "ledger", func(tx pgx.Tx) error {
			return refused(t.Context(), t, "a migration", tx, groups...)
		}); err != nil {
			t.Error(err)
		}
		s.refusesFile(t, "GRANT "+s.role(t, driver.RoleKindSystem, driver.PrincipalPlatformRole)+" TO "+own)
	})

	rec.Run(t, "sql.G10 the role-admin login cannot use a role that it made", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		ctx, made := t.Context(), u.site.role(t, driver.RoleKindPlugin, "made")
		if err := u.migration.RoleTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "CREATE ROLE "+made+" NOLOGIN"); err != nil {
				return err
			}
			return refused(ctx, t, "the role-admin login", tx, []string{"SET ROLE " + made}, []string{"CREATE TABLE ledger.mine (id text)"}, []string{"SELECT * FROM ledger.entries"},
				[]string{"SET ROLE " + u.site.role(t, driver.RoleKindSystem, driver.PrincipalMigrationOwner)}, []string{"SET ROLE " + u.site.role(t, driver.RoleKindSystem, driver.PrincipalPlatformRole)})
		}); err != nil {
			t.Fatal(err)
		}
		var held string
		u.site.query(t, `SELECT coalesce(string_agg(format('admin %s, inherit %s, set %s', admin_option, inherit_option, set_option), '; '), 'none')
			FROM pg_auth_members WHERE roleid = to_regrole($1) AND member = to_regrole($2)`,
			[]any{made, u.site.role(t, driver.RoleKindSystem, driver.PrincipalRoleAdmin)}, &held)
		if want := "admin t, inherit f, set f"; held != want {
			t.Errorf("the role-admin login holds %s in a role that it made, want %s", held, want)
		}
	})

	rec.Run(t, "sql.G11 a stopped database is an error on each call and unloads nothing", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		u.put(u.as("acme"), "a")
		start := u.site.stop(t)
		for name, call := range u.calls() {
			ctx, cancel := context.WithTimeout(u.as("acme"), patience)
			if err := call(ctx); err == nil || errors.Is(err, kernel.ErrInactive) || ctx.Err() != nil {
				t.Errorf("%s with the database stopped = %v, want the error of the database", name, err)
			}
			cancel()
		}
		// A provider asks for the check of its keys whenever it sees fit, also now.
		if err := errors.Join(u.root.Notify(t.Context(), sql.Key, driver.DriverKey), u.root.Settle(t.Context())); err != nil {
			t.Error(err)
		}
		states := func(when string) {
			t.Helper()
			for i, f := range append(slices.Clone(u.providers), u.fiber) {
				if st, err := f.State(t.Context()); err != nil || st != kernel.Active {
					t.Errorf("%s the fiber %d is %s, %v; want ACTIVE", when, i, st, err)
				}
			}
			if u.applied != 1 {
				t.Errorf("%s the consumer was applied %d times", when, u.applied)
			}
		}
		states("while the database is stopped")
		start()
		for name, call := range u.calls() {
			until(t, name+" after the database is back", func() bool { return call(u.as("acme")) == nil })
		}
		if got, err := do(u.as("acme"), u.db.InTx, getEntry, entryKey{ID: "a"}); err != nil || got.ID != "a" {
			t.Errorf("get after the database is back = %+v, %v", got, err)
		}
		states("after the database is back")
	})

	rec.Run(t, "sql.G12 no commit is admitted after the unload of the caller", func(t *testing.T) {
		for _, name := range []string{"sql", "sqlDriver", "platformSql"} {
			u := mount(t).open(t, ledger)
			open := map[string]opener{"sql": u.db.InTx, "sqlDriver": u.drv.InTx, "platformSql": u.platform.InTx}[name]
			op := map[bool]sql.Operation[entry, entry]{true: putPlan, false: putEntry}[name == "platformSql"]
			ctx := u.as("acme")
			unloaded := make(chan struct{})
			var after, rolledBack bool
			err := open(ctx, func(tx sql.Tx) error {
				tx.AfterCommit(func() { after = true })
				tx.OnRollback(func() { rolledBack = true })
				if _, err := sql.Exec(ctx, tx, op, entry{ID: "a"}); err != nil {
					return err
				}
				go func() { defer close(unloaded); deftest.Dispose(t, u.root, u.fiber) }()
				<-u.c.Std().Done()
				select {
				case <-unloaded:
					t.Errorf("%s: the unload returned with a transaction open", name)
				case <-time.After(100 * time.Millisecond):
				}
				return nil
			})
			<-unloaded
			if !errors.Is(err, kernel.ErrInactive) || after || !rolledBack {
				t.Errorf("%s: InTx = %v, AfterCommit %t, OnRollback %t; want ErrInactive after a rollback", name, err, after, rolledBack)
			}
			if err := open(ctx, func(sql.Tx) error { t.Errorf("%s: a transaction of an unloaded caller ran", name); return nil }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s: InTx after the unload = %v, want ErrInactive", name, err)
			}
			if n := u.site.count(t, "ledger.entries") + u.site.count(t, "ledger.plans"); n != 0 {
				t.Errorf("%s: %d rows of a refused commit", name, n)
			}
		}
		for name, open := range map[string]func(*user, context.Context, func(pgx.Tx) error) error{
			"RoleTx": func(u *user, ctx context.Context, fn func(pgx.Tx) error) error { return u.migration.RoleTx(ctx, fn) },
			"MigrationTx": func(u *user, ctx context.Context, fn func(pgx.Tx) error) error {
				return u.migration.MigrationTx(ctx, "made", fn)
			},
		} {
			u := mount(t).open(t, ledger)
			unloaded := make(chan struct{})
			err := open(u, t.Context(), func(pgx.Tx) error {
				go func() { defer close(unloaded); deftest.Dispose(t, u.root, u.fiber) }()
				<-u.c.Std().Done()
				select {
				case <-unloaded:
					t.Errorf("%s: the unload returned with a transaction open", name)
				case <-time.After(100 * time.Millisecond):
				}
				return nil
			})
			<-unloaded
			if !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s = %v, want ErrInactive after a rollback", name, err)
			}
			if err := open(u, t.Context(), func(pgx.Tx) error { t.Errorf("%s ran for an unloaded caller", name); return nil }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s after the unload = %v, want ErrInactive", name, err)
			}
			var made bool
			if u.site.query(t, "SELECT to_regnamespace('made') IS NOT NULL", nil, &made); made {
				t.Errorf("%s: a refused commit left its schema", name)
			}
		}
	})

	rec.Run(t, "sql.G13 a transaction under a lease ends with the lease", func(t *testing.T) {
		u := mount(t).open(t, ledger)
		ctx := t.Context()
		guarded := map[string]func(context.Context, func() error) error{
			"platformSql InTx": func(ctx context.Context, fn func() error) error {
				return u.platform.InTx(ctx, func(tx sql.Tx) error {
					if _, err := sql.Exec(ctx, tx, putPlan, entry{ID: "p"}); err != nil {
						return err
					}
					return fn()
				})
			},
			"platformSql PlatformTx": func(ctx context.Context, fn func() error) error {
				return u.platform.PlatformTx(ctx, func(sql.Tx) error { return fn() })
			},
			"migrationSql RoleTx": func(ctx context.Context, fn func() error) error {
				return u.migration.RoleTx(ctx, func(tx pgx.Tx) error {
					if _, err := tx.Exec(ctx, "CREATE ROLE "+u.site.role(t, driver.RoleKindPlugin, "made")); err != nil {
						return err
					}
					return fn()
				})
			},
			"migrationSql MigrationTx": func(ctx context.Context, fn func() error) error {
				return u.migration.MigrationTx(ctx, "ledger", func(tx pgx.Tx) error {
					if _, err := tx.Exec(ctx, "CREATE TABLE made (id text)"); err != nil {
						return err
					}
					return fn()
				})
			},
		}
		for name, open := range guarded {
			l := u.lock(ctx, 5)
			under := driver.WithLease(ctx, l)
			if err := open(under, func() error { return l.Release(ctx) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s whose lease ended inside it = %v, want ErrInactive", name, err)
			}
			if err := open(under, func() error { t.Errorf("%s ran under an ended lease", name); return nil }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s under an ended lease = %v, want ErrInactive", name, err)
			}
		}
		var left bool
		if u.site.query(t, "SELECT to_regclass('ledger.made') IS NOT NULL OR to_regrole($1) IS NOT NULL OR EXISTS (SELECT 1 FROM ledger.plans)",
			[]any{u.site.role(t, driver.RoleKindPlugin, "made")}, &left); left {
			t.Error("a transaction whose lease ended left something")
		}
		l := u.lock(ctx, 5)
		for name, open := range guarded {
			if err := open(driver.WithLease(ctx, l), func() error { return nil }); err != nil {
				t.Errorf("%s under a held lease = %v", name, err)
			}
		}
		// A context that ends one guarded call does not end the lease that guards it.
		short, cancel := context.WithCancel(driver.WithLease(ctx, l))
		if err := u.platform.PlatformTx(short, func(sql.Tx) error { cancel(); return nil }); err == nil {
			t.Error("a transaction of a cancelled call committed")
		}
		if ended(l) {
			t.Error("the end of one call ended the lease")
		}
		if err := l.Release(ctx); err != nil {
			t.Errorf("Release: %v", err)
		}
	})
}

// refusesFile provisions a schema whose first version ends with src, and wants no trace.
func (s Site) refusesFile(t *testing.T, src string) {
	t.Helper()
	m := ledger.named("refused").at(1)
	m.Files = []string{ledger.Files[0] + "; " + src}
	if err := s.Provision(t, m); err == nil {
		t.Errorf("a file with %q was applied", src)
	}
	var left bool
	if s.query(t, "SELECT to_regclass('refused.entries') IS NOT NULL OR to_regrole($1) IS NOT NULL",
		[]any{s.role(t, driver.RoleKindPlugin, "made")}, &left); left {
		t.Errorf("a refused file with %q left something", src)
	}
}

// stop ends every session of the site's database and lets no new one begin, until the
// function that it returns. To the providers that is a server that is down.
func (s Site) stop(t *testing.T) (start func()) {
	t.Helper()
	ctx := context.Background()
	var name string
	s.query(t, "SELECT current_database()", nil, &name)
	allow := func(yes bool) {
		t.Helper()
		conn, err := pgx.Connect(ctx, s.Server)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, fmt.Sprintf("ALTER DATABASE %s WITH ALLOW_CONNECTIONS %t", pgx.Identifier{name}.Sanitize(), yes)); err != nil {
			t.Fatal(err)
		}
		if !yes {
			if _, err := conn.Exec(ctx, "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = $1", name); err != nil {
				t.Fatal(err)
			}
		}
	}
	allow(false)
	return func() { allow(true) }
}
