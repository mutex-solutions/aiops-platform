// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

// auditedTx is oneTx with audit-chain as its fifth writer, the audit leg of ADR-045, and a
// participant of sqlDriver through which a case reaches the transaction of the driver.
type auditedTx struct {
	*oneTx
	probe *pgModule
}

func newAuditedTx(t testing.TB) *auditedTx {
	t.Helper()
	o := &auditedTx{oneTx: newOneTx(t, never)}
	o.probe = o.module("aiops-test/probe", tenantEntries, entryCatalog)
	return o
}

// steps are the writes of the transaction in their order, by name. Between two of them, and
// on both sides of them all, is a boundary at which the transaction may end.
//
// The payloads name another tenant and scope, which are data and give no identity.
func (o *auditedTx) steps(ctx context.Context) (names []string, run []func(sql.Tx) error) {
	add := func(name string, fn func(sql.Tx) error) { names, run = append(names, name), append(run, fn) }
	state := func(id string) func(sql.Tx) error {
		return func(tx sql.Tx) error {
			_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: id, Name: "n"})
			return err
		}
	}
	forged := []byte(`{"tenant_id": "initech", "aiops_tenant": "initech", "scope": "aiops-test/probe", "aiops_scope": "aiops-test/probe"}`)
	add("state", state("before"))
	add("job", func(tx sql.Tx) error {
		_, err := o.jobs.EnqueueTx(tx, jobs.Job{Kind: "nobody-handles-it", Payload: forged})
		return err
	})
	add("event", func(tx sql.Tx) error { return o.ev.EmitTx(tx, events.Event{Topic: "changed", Payload: forged}) })
	add("kv", func(tx sql.Tx) error { return o.kv.SetTx(tx, "k", []byte("v"), 0) })
	add("audit", func(tx sql.Tx) error {
		return o.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: "before", Detail: map[string]string{"payload": string(forged)}})
	})
	// The caller writes again under its own role and schema, which every participant gave back.
	add("second state", state("after"))
	return names, run
}

// session is what the next user of a connection from the pool starts with. With its own
// transaction rolled back, a connection shows what the ones before it left in the session.
func (o *auditedTx) session(ctx context.Context) (login bool, tenant, path string) {
	o.Helper()
	if err := o.view.InTx(ctx, func(tx sql.Tx) error {
		raw := o.probe.drv.Pgx(tx)
		if _, err := raw.Exec(ctx, "ROLLBACK"); err != nil {
			return err
		}
		if err := raw.QueryRow(ctx, "SELECT current_user = session_user, coalesce(current_setting('aiops.tenant', true), ''), current_setting('search_path')").Scan(&login, &tenant, &path); err != nil {
			return err
		}
		return errParticular
	}); !errors.Is(err, errParticular) {
		o.Errorf("read the session: %v", err)
	}
	return login, tenant, path
}

// TestOneTransactionOnDSN is the leg of ADR-064 decision 25 on the real providers: a state
// change, its job, its event, its kv entry and its audit record commit together, or none of
// them is there. Each way in which a transaction can end
// early is tried at every boundary, and leaves the pool usable for the next one.
func TestOneTransactionOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	o := newAuditedTx(t)
	none := map[string]int{}
	for table := range o.rows {
		none[table] = 0
	}
	// run opens the transaction and calls at once the first n steps have been made.
	run := func(ctx context.Context, n int, at func(sql.Tx) error) (err error, committed, rolledBack bool) {
		err = o.view.InTx(ctx, func(tx sql.Tx) error {
			tx.AfterCommit(func() { committed = true })
			tx.OnRollback(func() { rolledBack = true })
			names, steps := o.steps(ctx)
			for i, step := range steps {
				if i == n {
					if err := at(tx); err != nil {
						return err
					}
				}
				if err := step(tx); err != nil {
					if i < n {
						t.Errorf("%s before the end of the transaction: %v", names[i], err)
					}
					return err
				}
			}
			if n == len(steps) {
				return at(tx)
			}
			return nil
		})
		return err, committed, rolledBack
	}
	as := func() context.Context { return tenantsfake.As(t.Context(), "acme") }

	names, _ := o.steps(as())
	for n := 0; n <= len(names); n++ {
		boundary := "before the first write"
		if n > 0 {
			boundary = "after " + names[n-1]
		}
		ends := map[string]func(context.CancelFunc) func(sql.Tx) error{
			"the caller fails": func(context.CancelFunc) func(sql.Tx) error {
				return func(sql.Tx) error { return errParticular }
			},
			"the context ends": func(cancel context.CancelFunc) func(sql.Tx) error {
				return func(sql.Tx) error { cancel(); return nil }
			},
			"the backend is killed": func(context.CancelFunc) func(sql.Tx) error {
				return func(tx sql.Tx) error {
					var gone bool
					pid := o.probe.drv.Pgx(tx).Conn().PgConn().PID()
					if err := o.admin.QueryRow(context.Background(), "SELECT pg_terminate_backend($1, 5000)", int64(pid)).Scan(&gone); err != nil || !gone {
						t.Errorf("end the backend: %t, %v", gone, err)
					}
					return nil
				}
			},
			// The caller goes on as if nothing had failed, and returns no error.
			"a statement fails and the caller hides it": func(context.CancelFunc) func(sql.Tx) error {
				return func(tx sql.Tx) error {
					_ = o.probe.drv.As(tx, func(ctx context.Context) error {
						_, err := o.probe.drv.Pgx(tx).Exec(ctx, "SELECT 1/0")
						return err
					})
					return nil
				}
			},
		}
		for end, make := range ends {
			ctx, cancel := context.WithCancel(as())
			err, committed, rolledBack := run(ctx, n, make(cancel))
			cancel()
			if err == nil || committed || !rolledBack {
				t.Errorf("%s, %s: InTx = %v, AfterCommit %t, OnRollback %t; want an error after a rollback", boundary, end, err, committed, rolledBack)
			}
			if end == "the caller fails" && !errors.Is(err, errParticular) {
				t.Errorf("%s: InTx = %v, want the error of the caller", boundary, err)
			}
			if got := o.counts(); !maps.Equal(got, none) {
				t.Fatalf("%s, %s: rows %v, want none", boundary, end, got)
			}
			if login, tenant, path := o.session(as()); !login || tenant != "" || path != `"$user", public` {
				t.Errorf("%s, %s: the pool has a session with its login's role %t, tenant %q and path %q", boundary, end, login, tenant, path)
			}
		}
	}

	// The backend dies inside COMMIT, on a lock that the test holds.
	free := o.holdCommit(derived(t, "aiops-test/caller") + ".entries")
	ended := make(chan error, 1)
	go func() {
		err, committed, _ := run(as(), -1, nil)
		if committed {
			t.Error("AfterCommit ran for a commit that did not end")
		}
		ended <- err
	}()
	o.waitHeld(ended)
	if _, err := o.admin.Exec(t.Context(), `SELECT pg_terminate_backend(pid, 5000) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; err == nil {
		t.Error("InTx returned no error for a backend that was killed inside COMMIT")
	}
	free()
	if got := o.counts(); !maps.Equal(got, none) {
		t.Fatalf("the backend killed inside COMMIT: rows %v, want none", got)
	}

	// A Tx that its caller kept reaches nothing of the transaction that has its connection next.
	var kept sql.Tx
	pid := func(tx sql.Tx) uint32 { return o.probe.drv.Pgx(tx).Conn().PgConn().PID() }
	var first, second uint32
	if err := o.view.InTx(as(), func(tx sql.Tx) error { kept, first = tx, pid(tx); return nil }); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); second != first; {
		if time.Now().After(deadline) {
			t.Fatal("no transaction got the connection of the one before it")
		}
		if err := o.view.InTx(tenantsfake.As(t.Context(), "globex"), func(tx sql.Tx) error {
			if second = pid(tx); second != first {
				return nil
			}
			names, steps := o.steps(as())
			for i, step := range steps {
				if err := step(kept); err == nil {
					t.Errorf("%s ran on a Tx whose transaction is over", names[i])
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("the transaction beside a kept Tx: %v", err)
		}
	}
	if got := o.counts(); !maps.Equal(got, none) {
		t.Fatalf("a kept Tx: rows %v, want none", got)
	}

	// The same connections then commit all of it, for the tenant of each transaction alone.
	for i, tenant := range []string{"acme", "globex"} {
		if err, committed, rolledBack := run(tenantsfake.As(t.Context(), tenant), -1, nil); err != nil || !committed || rolledBack {
			t.Fatalf("the transaction of %s: %v, AfterCommit %t, OnRollback %t", tenant, err, committed, rolledBack)
		}
		for table, n := range o.rows {
			if got, all := o.count(table+" WHERE tenant_id = '"+tenant+"'"), o.count(table); got != n || all != n*(i+1) {
				t.Errorf("%s holds %d rows of %s and %d in all, want %d and %d", table, got, tenant, all, n, n*(i+1))
			}
		}
	}
	// The outbox, the queue and the chain keep who wrote, which the caller never says. The job
	// that seals a chain is of audit-chain.
	for _, table := range []string{"events_outbox.outbox WHERE scope", "jobs_queue.river_job WHERE args->'key' IS NULL AND scope", "audit_chain.audit_event WHERE plugin"} {
		if n := o.count(table + " <> 'aiops-test/caller'"); n != 0 {
			t.Errorf("%s holds %d rows of another scope", table, n)
		}
	}
	if n := o.count("jobs_queue.river_job WHERE args->'key' IS NOT NULL AND scope <> 'aiops/audit-chain'"); n != 0 {
		t.Errorf("%d jobs of a seal are of another scope", n)
	}
	// What was committed is worked, for its tenant: the job runs and the event is delivered.
	worked := make(chan string, 16)
	work := func(ctx context.Context, what string) error {
		h, _ := tenants.FromContext(ctx)
		worked <- what + " " + h.Tenant()
		return nil
	}
	if err := errors.Join(o.jobs.Handle(o.ctx, "nobody-handles-it", func(ctx context.Context, _ jobs.Job) error { return work(ctx, "job") }),
		o.ev.Subscribe(o.ctx, "changed", func(ctx context.Context, _ events.Event) error { return work(ctx, "event") })); err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 4 {
		select {
		case what := <-worked:
			got = append(got, what)
		case <-time.After(15 * time.Second):
			t.Fatalf("worked in 15 s: %q", got)
		}
	}
	slices.Sort(got)
	if want := []string{"event acme", "event globex", "job acme", "job globex"}; !slices.Equal(got, want) {
		t.Errorf("worked %q, want %q", got, want)
	}
}
