// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the sql definition: what every provider of the four
// keys sql, platformSql, sqlDriver and migrationSql and the fake must do
// (07-c4-plugin-sdk.md §8.2, T2 "every provider and the fake behave the same"). The
// obligations half holds a provider to transaction callbacks, the applied schema version,
// the advisory lock, the participants' roles and the typed operations. The guard half
// holds it to what it refuses: after the provider's release every key and value it served
// fails with kernel.ErrInactive, no value has a method outside its interface, and
// PostgreSQL itself refuses each way out of a role, a tenant and a schema that ADR-064
// decision 8 names. Run needs PostgreSQL: a row-level policy or a role that a Go value
// imitates proves nothing. The package imports the standard library, sdk/kernel, pgx and
// definitions only.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Version is the schema version that the suite declares and expects of the provider.
const Version = 3

// Run runs the suite, each case on a site of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "sql", "obligations", "guard")
	open := func(t *testing.T) *user { return mount(t).open(t, ledger) }
	rec.Run(t, "obligations", func(t *testing.T) {
		obligations(t, rec, open)
		databaseObligations(t, rec, mount)
	})
	rec.Run(t, "guard", func(t *testing.T) {
		guards(t, rec, open)
		databaseGuards(t, rec, mount)
	})
}

func obligations(t *testing.T, rec *deftest.Record, open func(*testing.T) *user) {
	rec.Run(t, "sql.O1 a commit runs AfterCommit callbacks in order", func(t *testing.T) {
		u := open(t)
		var events []string
		err := u.db.InTx(t.Context(), func(tx sql.Tx) error {
			tx.AfterCommit(func() { events = append(events, "first") })
			tx.AfterCommit(func() { events = append(events, "second") })
			tx.OnRollback(func() { events = append(events, "rollback") })
			return nil
		})
		if err != nil {
			t.Fatalf("InTx = %v", err)
		}
		if want := []string{"first", "second"}; !slices.Equal(events, want) {
			t.Errorf("callbacks after commit = %v, want %v", events, want)
		}
	})

	rec.Run(t, "sql.O2 a rollback runs OnRollback callbacks in reverse order", func(t *testing.T) {
		u := open(t)
		var events []string
		sentinel := errors.New("conformance: rollback")
		err := u.db.InTx(t.Context(), func(tx sql.Tx) error {
			tx.AfterCommit(func() { events = append(events, "commit") })
			tx.OnRollback(func() { events = append(events, "first") })
			tx.OnRollback(func() { events = append(events, "second") })
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("InTx = %v, want the function's error", err)
		}
		if want := []string{"second", "first"}; !slices.Equal(events, want) {
			t.Errorf("callbacks after rollback = %v, want %v", events, want)
		}
	})

	rec.Run(t, "sql.O3 a callback registered after the transaction ends is ignored", func(t *testing.T) {
		u := open(t)
		var kept sql.Tx
		if err := u.db.InTx(t.Context(), func(tx sql.Tx) error { kept = tx; return nil }); err != nil {
			t.Fatalf("InTx = %v", err)
		}
		called := false
		kept.AfterCommit(func() { called = true })
		kept.OnRollback(func() { called = true })
		if called {
			t.Error("a callback registered after the transaction ended ran")
		}
	})

	rec.Run(t, "sql.O22 a transaction says that it has ended", func(t *testing.T) {
		u := open(t)
		for name, run := range map[string]opener{"sql": u.db.InTx, "sqlDriver InTx": u.drv.InTx, "sqlDriver Maintain": u.drv.Maintain,
			"platformSql InTx": u.platform.InTx, "PlatformTx": u.platform.PlatformTx} {
			for end, fn := range map[string]func() error{"a commit": func() error { return nil }, "a rollback": func() error { return errors.New("the caller gives up") },
				"a panic": func() error { panic("the caller") }} {
				var kept sql.Tx
				called := false
				func() {
					defer func() { _ = recover() }()
					_ = run(t.Context(), func(tx sql.Tx) error {
						kept = tx
						if sql.Ended(tx) {
							t.Errorf("%s: a transaction that runs says that it has ended", name)
						}
						for _, on := range []func(func()){tx.AfterCommit, tx.OnRollback} {
							on(func() {
								if called = true; !sql.Ended(tx) {
									t.Errorf("%s: a callback of %s finds the transaction open", name, end)
								}
							})
						}
						return fn()
					})
				}()
				if !called || !sql.Ended(kept) {
					t.Errorf("%s: after %s: a callback ran %t, ended %t; want both", name, end, called, sql.Ended(kept))
				}
			}
		}
	})

	rec.Run(t, "sql.O4 SchemaVersion reports the applied version", func(t *testing.T) {
		u := open(t)
		got, err := u.db.SchemaVersion(t.Context())
		if err != nil || got != Version {
			t.Errorf("SchemaVersion = %d, %v; want %d, nil", got, err, Version)
		}
	})

	rec.Run(t, "sql.O5 platformSql transactions commit and roll back", func(t *testing.T) {
		u := open(t)
		for _, tc := range []struct {
			name string
			run  func(context.Context, func(sql.Tx) error) error
		}{
			{"InTx", u.platform.InTx},
			{"PlatformTx", u.platform.PlatformTx},
		} {
			var committed, rolledBack bool
			if err := tc.run(t.Context(), func(tx sql.Tx) error {
				tx.AfterCommit(func() { committed = true })
				tx.OnRollback(func() { rolledBack = true })
				return nil
			}); err != nil || !committed || rolledBack {
				t.Errorf("%s commit: err %v, committed %v, rolledBack %v", tc.name, err, committed, rolledBack)
			}
			committed, rolledBack = false, false
			sentinel := errors.New("conformance: rollback")
			if err := tc.run(t.Context(), func(tx sql.Tx) error {
				tx.AfterCommit(func() { committed = true })
				tx.OnRollback(func() { rolledBack = true })
				return sentinel
			}); !errors.Is(err, sentinel) || committed || !rolledBack {
				t.Errorf("%s rollback: err %v, committed %v, rolledBack %v", tc.name, err, committed, rolledBack)
			}
		}
	})

	rec.Run(t, "sql.O6 an advisory lock is exclusive and release frees it", func(t *testing.T) {
		u := open(t)
		const key = int64(4242)
		first, err := u.platform.Lock(t.Context(), key)
		if err != nil {
			t.Fatalf("Lock = %v", err)
		}
		if _, err := u.platform.Lock(t.Context(), key); !errors.Is(err, sql.ErrLocked) {
			t.Errorf("second Lock of a held key = %v, want ErrLocked", err)
		}
		other, err := u.platform.Lock(t.Context(), key+1)
		if err != nil {
			t.Errorf("Lock of another key = %v", err)
		} else if err := other.Release(t.Context()); err != nil {
			t.Errorf("Release of another key = %v", err)
		}
		if err := first.Release(t.Context()); err != nil {
			t.Fatalf("Release = %v", err)
		}
		again, err := u.platform.Lock(t.Context(), key)
		if err != nil {
			t.Fatalf("Lock after release = %v", err)
		}
		if err := again.Release(t.Context()); err != nil {
			t.Errorf("second Release = %v", err)
		}
	})

	rec.Run(t, "sql.O7 a transaction reports the tenant handle it was opened with", func(t *testing.T) {
		u := open(t)
		h, err := u.mint.Mint("acme")
		if err != nil || h.Tenant() != "acme" {
			t.Fatalf("Mint(acme) = %q, %v; want acme", h.Tenant(), err)
		}
		ctx := tenants.With(t.Context(), h)
		var got tenants.Handle
		if err := u.db.InTx(ctx, func(tx sql.Tx) error {
			got = tx.Tenant()
			return nil
		}); err != nil {
			t.Fatalf("db InTx = %v", err)
		}
		if got != h {
			t.Errorf("db.InTx tx.Tenant() = %q, want %q", got.Tenant(), h.Tenant())
		}
		got = h
		if err := u.db.InTx(t.Context(), func(tx sql.Tx) error {
			got = tx.Tenant()
			return nil
		}); err != nil {
			t.Fatalf("db InTx without a handle = %v", err)
		}
		if got != (tenants.Handle{}) {
			t.Errorf("db.InTx without a handle tx.Tenant() = %q, want the zero handle", got.Tenant())
		}
		for _, tc := range []struct {
			name string
			run  func(context.Context, func(sql.Tx) error) error
		}{
			{"platform InTx", u.platform.InTx},
			{"PlatformTx", u.platform.PlatformTx},
		} {
			got = h
			if err := tc.run(ctx, func(tx sql.Tx) error {
				got = tx.Tenant()
				return nil
			}); err != nil {
				t.Fatalf("%s = %v", tc.name, err)
			}
			if got != (tenants.Handle{}) {
				t.Errorf("%s under a handle tx.Tenant() = %q, want the zero handle", tc.name, got.Tenant())
			}
		}
	})

	rec.Run(t, "sql.O8 Done of a lease closes when the lease ends", func(t *testing.T) {
		u := open(t)
		calls, cancel := context.WithCancel(t.Context())
		defer cancel()
		for i, end := range []struct {
			name string
			ctx  context.Context
			do   func(sql.Lease) error
		}{
			{"Release", t.Context(), func(l sql.Lease) error { return l.Release(t.Context()) }},
			{"the end of its context", calls, func(sql.Lease) error { cancel(); return nil }},
			{"the unload of its holder", t.Context(), func(sql.Lease) error { deftest.Dispose(t, u.root, u.fiber); return nil }},
			{"the release of its provider", t.Context(), func(sql.Lease) error { u.release(); return nil }},
		} {
			if i == 3 {
				u = open(t)
			}
			l, err := u.platform.Lock(end.ctx, 11)
			if err != nil {
				t.Fatalf("Lock before %s = %v", end.name, err)
			}
			if ended(l) {
				t.Fatalf("Done is closed before %s", end.name)
			}
			if err := l.Check(t.Context()); err != nil {
				t.Errorf("Check before %s = %v", end.name, err)
			}
			if err := end.do(l); err != nil {
				t.Fatalf("%s: %v", end.name, err)
			}
			select {
			case <-l.Done():
			case <-time.After(patience):
				t.Errorf("Done is open after %s", end.name)
			}
			if err := l.Check(t.Context()); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Check after %s = %v, want ErrInactive", end.name, err)
			}
			if err := l.Release(t.Context()); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Release after %s = %v, want ErrInactive", end.name, err)
			}
		}
	})
}

func guards(t *testing.T, rec *deftest.Record, open func(*testing.T) *user) {
	rec.Run(t, "sql.G1 after release the keys and the served values fail with ErrInactive", func(t *testing.T) {
		u := open(t)
		u.release()
		for _, k := range []struct {
			name string
			read func()
		}{
			{"sql", func() { sql.Key.Of(u.c) }}, {"platformSql", func() { sql.PlatformKey.Of(u.c) }},
			{"sqlDriver", func() { driver.DriverKey.Of(u.c) }}, {"migrationSql", func() { driver.MigrationKey.Of(u.c) }},
		} {
			if err := deftest.ReadError(k.read); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a read of the key %s after release = %v, want ErrInactive", k.name, err)
			}
		}
		for name, call := range u.calls() {
			if err := call(t.Context()); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("%s after release = %v, want ErrInactive", name, err)
			}
		}
	})

	rec.Run(t, "sql.G2 no side door", func(t *testing.T) {
		u := open(t)
		if doors := deftest.SideDoors[sql.DB](u.db); len(doors) > 0 {
			t.Errorf("the provided sql value has methods outside sql.DB: %v", doors)
		}
		if doors := deftest.SideDoors[sql.Platform](u.platform); len(doors) > 0 {
			t.Errorf("the provided platformSql value has methods outside sql.Platform: %v", doors)
		}
		if doors := deftest.SideDoors[driver.Driver](u.drv); len(doors) > 0 {
			t.Errorf("the provided sqlDriver value has methods outside driver.Driver: %v", doors)
		}
		if doors := deftest.SideDoors[driver.MigrationSQL](u.migration); len(doors) > 0 {
			t.Errorf("the provided migrationSql value has methods outside driver.MigrationSQL: %v", doors)
		}
		lease := u.lock(t.Context(), 7)
		if doors := deftest.SideDoors[sql.Lease](lease); len(doors) > 0 {
			t.Errorf("a lease has methods outside sql.Lease: %v", doors)
		}
		// The executor of the typed operations and what the transaction says that it is are the
		// methods beside Tx (ADR-064 decision 20; ADR-065 decision 10).
		for name, open := range map[string]opener{"sql": u.db.InTx, "platformSql": u.platform.InTx, "sqlDriver": u.drv.InTx} {
			if err := open(t.Context(), func(tx sql.Tx) error {
				if doors := deftest.SideDoors[interface {
					driver.Participant
					sql.Executor
				}](tx); len(doors) > 0 {
					t.Errorf("a transaction of %s has methods outside driver.Participant and sql.Executor: %v", name, doors)
				}
				return nil
			}); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	rec.Run(t, "sql.G3 Tx carries no SQL-string method", func(t *testing.T) {
		allowed := map[string]bool{"AfterCommit": true, "OnRollback": true, "Tenant": true}
		typ := reflect.TypeFor[sql.Tx]()
		seen := map[string]bool{}
		for i := 0; i < typ.NumMethod(); i++ {
			name := typ.Method(i).Name
			if !allowed[name] {
				t.Errorf("sql.Tx declares %s, a method beyond the closed transaction surface", name)
			}
			seen[name] = true
		}
		for name := range allowed {
			if !seen[name] {
				t.Errorf("sql.Tx lacks the required method %s", name)
			}
		}
	})
}
