// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

// chainSite is audit-chain beside the real rows of sql, jobs, kv, events and durable, which
// makes the namespace, and a consumer that also has platformSql.
type chainSite struct {
	*testing.T
	*oneTx
}

func (s *chainSite) as(tenant string) context.Context { return tenantsfake.As(s.T.Context(), tenant) }

func (s *chainSite) append(tenant string, objects ...string) {
	s.T.Helper()
	for _, o := range objects {
		if err := s.view.InTx(s.as(tenant), func(tx sql.Tx) error { return s.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: o}) }); err != nil {
			s.T.Fatal(err)
		}
	}
}

// export is a whole chain, and what Verify says of it.
func (s *chainSite) export(tenant string) (audit.Page, error) {
	s.T.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.T.Fatal(err)
	}
	return page, audit.Verify(page)
}

func objectsOf(p audit.Page) (out []string) {
	for _, e := range p.Events {
		if e.Action != audit.Sealed {
			out = append(out, e.Object)
		}
	}
	return out
}

func (s *chainSite) want(tenant string, objects ...string) {
	s.T.Helper()
	if page, err := s.export(tenant); err != nil || !slices.Equal(objectsOf(page), objects) {
		s.T.Errorf("the chain of %s holds %q, %v; want %q", tenant, objectsOf(page), err, objects)
	}
}

// sealed waits until the job of the row has sealed the event seq of a chain and it is at rest.
func (s *chainSite) sealed(tenant string, seq int64) (page audit.Page) {
	s.T.Helper()
	eventually(s.T, 30*time.Second, fmt.Sprintf("the chain of %s sealed up to %d", tenant, seq), func() bool {
		var err error
		if page, err = s.export(tenant); err != nil {
			s.T.Fatal(err)
		}
		return page.Head.Seq >= seq && page.Events[len(page.Events)-1].Seq == page.Head.Seq+1
	})
	return page
}

// under runs statements as the superuser of the server who has set the role, "" for none, and the
// settings, and rolls back unless they all ran.
func (s *chainSite) under(role string, settings map[string]string, statements ...string) error {
	return pgx.BeginFunc(s.T.Context(), s.admin, func(tx pgx.Tx) error {
		for name, value := range settings {
			if _, err := tx.Exec(s.T.Context(), "SELECT set_config($1, $2, true)", name, value); err != nil {
				return err
			}
		}
		if role != "" {
			if _, err := tx.Exec(s.T.Context(), "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
				return err
			}
		}
		for _, st := range statements {
			if _, err := tx.Exec(s.T.Context(), st); err != nil {
				return err
			}
		}
		return nil
	})
}

func denied(err error) bool {
	pg := (*pgconn.PgError)(nil)
	return errors.As(err, &pg) && pg.Code == "42501" // insufficient_privilege
}

// TestAuditChainOnDSN is T07 of S4a on the real providers: the row writes in its caller's
// transaction, nobody changes what it wrote, and a third party computes the chain again.
func TestAuditChainOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	site := newOneTx(t, "1s")
	role := func(id string) string {
		r, err := driver.PluginRole(site.db.RolePrefix, id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	run := func(name string, fn func(t *testing.T, s *chainSite)) {
		t.Run(name, func(t *testing.T) { fn(t, &chainSite{t, site}) })
	}

	run("a seal waits for an append that is open and seals it", func(t *testing.T, s *chainSite) {
		s.append("waits", "one") // whose seal is due within a second
		if err := s.view.InTx(s.as("waits"), func(tx sql.Tx) error {
			if err := s.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: "two"}); err != nil {
				return err
			}
			eventually(t, 20*time.Second, "the seal waits for the head of the chain", func() bool {
				return s.count("pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%audit_chain.hold()%' AND datname = current_database()") > 0
			})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		s.sealed("waits", 2)
		if n := s.count("jobs_queue.river_job WHERE tenant_id = 'waits' AND cardinality(errors) > 0"); n != 0 {
			t.Errorf("%d seals failed", n)
		}
	})

	run("append joins the caller", func(t *testing.T, s *chainSite) {
		ctx := s.as("joins")
		if err := s.view.InTx(ctx, func(tx sql.Tx) error {
			if err := s.chain.AppendTx(tx, audit.Record{Actor: "user:ada", Action: "entry.changed", Object: "one", Detail: map[string]string{"plan": "é<&>"}}); err != nil {
				return err
			}
			if n := s.count("audit_chain.audit_event WHERE tenant_id = 'joins'"); n != 0 {
				t.Errorf("another session sees %d events before the commit", n)
			}
			_, err := sql.Exec(ctx, tx, putEntry, pgEntry{ID: "one", Name: "n"}) // under the caller's role again
			return err
		}); err != nil {
			t.Fatal(err)
		}
		page, err := s.export("joins")
		if err != nil || len(page.Events) == 0 {
			t.Fatalf("the chain holds %d events, %v", len(page.Events), err)
		}
		e := page.Events[0]
		if e.Seq != 1 || e.Plugin != "aiops-test/caller" || e.Actor != "user:ada" || e.Object != "one" || !maps.Equal(e.Detail, map[string]string{"plan": "é<&>"}) || time.Since(e.At).Abs() > time.Minute {
			t.Errorf("the event is %+v", e)
		}
		if n := s.count(derived(t, "aiops-test/caller") + ".entries WHERE tenant_id = 'joins'"); n != 1 {
			t.Errorf("%d state rows beside the event", n)
		}
	})

	run("rollback appends nothing", func(t *testing.T, s *chainSite) {
		s.append("rollback", "first")
		if err := s.view.InTx(s.as("rollback"), func(tx sql.Tx) error {
			return errors.Join(s.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: "dropped"}), errParticular)
		}); !errors.Is(err, errParticular) {
			t.Fatal(err)
		}
		s.append("rollback", "last")
		s.want("rollback", "first", "last")
	})

	// The audit leg of ADR-045. TestOneTransactionOnDSN ends the same transaction at each of its
	// boundaries in each way, and TestArbitrationOnDSN against a revocation.
	run("state, job, event, kv and audit commit together", func(t *testing.T, s *chainSite) {
		rows := func() map[string]int {
			got := map[string]int{}
			for table := range s.rows {
				got[table] = s.count(table + " WHERE tenant_id = 'together'")
			}
			return got
		}
		none := map[string]int{}
		for table := range s.rows {
			none[table] = 0
		}
		ctx := s.as("together")
		if err := s.view.InTx(ctx, func(tx sql.Tx) error { return errors.Join(s.write(ctx, tx), errParticular) }); !errors.Is(err, errParticular) {
			t.Fatal(err)
		}
		if got := rows(); !maps.Equal(got, none) {
			t.Fatalf("a transaction that rolled back left %v", got)
		}
		// All of it is written, a statement behind it fails, and the caller hides that.
		if err := s.view.InTx(ctx, func(tx sql.Tx) error {
			if err := s.write(ctx, tx); err != nil {
				t.Error(err)
			}
			if err := s.write(ctx, tx); err == nil {
				t.Error("the same keys were written twice")
			}
			return nil
		}); err == nil {
			t.Error("a transaction with a statement that failed committed")
		}
		if got := rows(); !maps.Equal(got, none) {
			t.Fatalf("a transaction that failed left %v", got)
		}
		if err := s.view.InTx(ctx, func(tx sql.Tx) error { return s.write(ctx, tx) }); err != nil {
			t.Fatal(err)
		}
		s.sealed("together", 1)
		want := maps.Clone(s.rows)
		want["audit_chain.audit_event"]++ // the seal
		if got := rows(); !maps.Equal(got, want) {
			t.Errorf("the transaction and its seal left %v, want %v", got, want)
		}
	})

	run("update delete truncate refused as every role", func(t *testing.T, s *chainSite) {
		s.append("guard", "one", "two")
		before := s.sealed("guard", 2)
		names, err := s.admin.Query(t.Context(), "SELECT rolname::text FROM pg_roles WHERE starts_with(rolname, $1)", s.db.RolePrefix)
		if err != nil {
			t.Fatal(err)
		}
		roles, err := pgx.CollectRows(names, pgx.RowTo[string])
		if err != nil || !slices.Contains(roles, role(auditchain.ID)) {
			t.Fatalf("the roles of the site: %q, %v", roles, err)
		}
		const purging = "aiops.audit_purge"
		for _, r := range append(roles, "") {
			for _, st := range []string{"UPDATE audit_chain.audit_event SET object = 'x'", "DELETE FROM audit_chain.audit_event", "TRUNCATE audit_chain.audit_event",
				"TRUNCATE audit_chain.audit_event CASCADE"} {
				settings := map[string]string{driver.TenantSetting: "guard"}
				if err := s.under(r, settings, st); !denied(err) {
					t.Errorf("%s as %q = %v, want it denied", st, r, err)
				}
				// The setting of tenant_purge gives nothing to a role that is not its own, which nobody
				// may enter.
				if settings[purging] = "guard"; !strings.HasSuffix(r, "w_audit_chain") {
					if err := s.under(r, settings, st); !denied(err) {
						t.Errorf("%s as %q with the setting of a purge = %v, want it denied", st, r, err)
					}
				}
			}
			for _, st := range []string{"UPDATE audit_chain.audit_chain_head SET hash = hash", "SELECT audit_chain.append('p', '', '', 'a', '', '{}', sha256('{}'), now())",
				"SELECT audit_chain.tenant_purge('guard')"} {
				ours := r == "" || r == role(auditchain.ID) && !strings.HasPrefix(st, "UPDATE") || strings.HasSuffix(r, "w_audit_chain") || strings.HasSuffix(r, "s_migration_owner")
				if err := s.under(r, map[string]string{driver.TenantSetting: "guard"}, st, "SELECT 1/0"); denied(err) == ours {
					t.Errorf("%s as %q = %v, want it denied: %t", st, r, err, !ours)
				}
			}
		}
		// A session that replicates fires no other trigger.
		if err := s.under("", map[string]string{"session_replication_role": "replica"}, "DELETE FROM audit_chain.audit_event WHERE tenant_id = 'guard'"); !denied(err) {
			t.Errorf("a delete in a session that replicates = %v, want it denied", err)
		}
		var members []string
		if rows, err := s.admin.Query(t.Context(), `SELECT u.rolname::text FROM pg_auth_members m JOIN pg_roles u ON u.oid = m.member JOIN pg_roles w ON w.oid = m.roleid
			WHERE w.rolname = $1 AND (m.set_option OR m.inherit_option)`, s.db.RolePrefix+"w_audit_chain"); err != nil {
			t.Fatal(err)
		} else if members, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(members) != 0 {
			t.Errorf("%q may enter the writer role, %v", members, err)
		}
		if after, err := s.export("guard"); err != nil || len(after.Events) != len(before.Events) || after.Head != before.Head {
			t.Errorf("%d events with the head %d, %v; want %d and %d", len(after.Events), after.Head.Seq, err, len(before.Events), before.Head.Seq)
		}
	})

	run("no direct insert by another plugin's role", func(t *testing.T, s *chainSite) {
		const insert = `INSERT INTO audit_chain.audit_event (tenant_id, seq, at, plugin, row_id, actor, action, object, detail, digest)
			VALUES ('insert', 1, now(), 'p', '', '', 'a', '', '{}', sha256('{}'))`
		for _, id := range []string{"aiops-test/caller", auditchain.ID, "aiops/events-outbox", "aiops/jobs-queue"} {
			if err := s.under(role(id), map[string]string{driver.TenantSetting: "insert"}, insert); !denied(err) {
				t.Errorf("an insert by the role of %s = %v, want it denied", id, err)
			}
		}
		if n := s.count("audit_chain.audit_event WHERE tenant_id = 'insert'"); n != 0 {
			t.Errorf("%d events were written past the functions", n)
		}
	})

	run("seal in seq order under two writers", func(t *testing.T, s *chainSite) {
		const each = 60
		var wg sync.WaitGroup
		for w := range 2 {
			wg.Go(func() {
				for i := range each {
					if err := s.view.InTx(s.as("writers"), func(tx sql.Tx) error {
						return s.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: fmt.Sprintf("%d-%d", w, i)})
					}); err != nil {
						t.Errorf("the writer %d: %v", w, err)
					}
					time.Sleep(40 * time.Millisecond) // over more than two intervals
				}
			})
		}
		wg.Wait()
		page := s.sealed("writers", 2*each)
		var last [2]int
		var seals []int64
		for _, e := range page.Events {
			if c, ok := e.Checkpoint(); ok {
				seals = append(seals, c.Seq)
				if c.Seq != e.Seq-1 || e.Plugin != auditchain.ID {
					t.Errorf("the event %d of %s seals %d, not the one before it", e.Seq, e.Plugin, c.Seq)
				}
				continue
			}
			var w, i int
			if _, err := fmt.Sscanf(e.Object, "%d-%d", &w, &i); err != nil || i != last[w] {
				t.Errorf("the event %d is %q, want the number %d of its writer", e.Seq, e.Object, last[w])
			}
			last[w]++
		}
		if last != [2]int{each, each} || len(seals) < 2 || !slices.IsSorted(seals) {
			t.Errorf("the chain holds %v events of the writers, and seals at %v", last, seals)
		}

		// An append whose transaction outlasts the interval in which it made no job of its own,
		// since one waited, is sealed though nothing is appended after it.
		s.append("slow", "early")
		if err := s.view.InTx(s.as("slow"), func(tx sql.Tx) error {
			err := s.chain.AppendTx(tx, audit.Record{Action: "entry.changed", Object: "late"})
			time.Sleep(2500 * time.Millisecond)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		s.want("slow", "early", "late")
		page, _ = s.export("slow")
		s.sealed("slow", page.Events[slices.IndexFunc(page.Events, func(e audit.Event) bool { return e.Object == "late" })].Seq)
	})

	run("export verifies and a changed byte does not", func(t *testing.T, s *chainSite) {
		s.append("export", "one", "two", "three")
		s.sealed("export", 3)
		for column, value := range map[string]string{"at": "at + interval '1 microsecond'", "plugin": "plugin || 'x'", "row_id": "'x'", "actor": "'x'",
			"action": "action || 'x'", "object": "overlay(object placing 'T' from 1 for 1)", "detail": `'{"x":"y"}'`, "digest": "set_byte(digest, 31, get_byte(digest, 31) # 1)"} {
			change := func(to string) {
				t.Helper()
				// Only the owner of the table, or a superuser, can take the trigger away.
				if err := s.under("", nil, "ALTER TABLE audit_chain.audit_event DISABLE TRIGGER USER", "UPDATE audit_chain.audit_event SET "+column+" = "+to+" WHERE tenant_id = 'export' AND seq = 2",
					"ALTER TABLE audit_chain.audit_event ENABLE ALWAYS TRIGGER audit_event_stays", "ALTER TABLE audit_chain.audit_event ENABLE ALWAYS TRIGGER audit_event_whole"); err != nil {
					t.Fatal(err)
				}
			}
			var was string
			if err := s.admin.QueryRow(t.Context(), "SELECT quote_literal("+column+") || '::' || pg_typeof("+column+") FROM audit_chain.audit_event WHERE tenant_id = 'export' AND seq = 2").Scan(&was); err != nil {
				t.Fatal(err)
			}
			change(value)
			if _, err := s.export("export"); !errors.Is(err, audit.ErrBroken) {
				t.Errorf("an export with another %s in the event 2 = %v, want ErrBroken", column, err)
			}
			change(was)
			if _, err := s.export("export"); err != nil {
				t.Fatalf("the export with the %s as it was: %v", column, err)
			}
		}
	})

	run("platform chain from a platformSql tx", func(t *testing.T, s *chainSite) {
		for name, in := range map[string]func(context.Context, func(sql.Tx) error) error{"InTx": s.wide.InTx, "PlatformTx": s.wide.PlatformTx} {
			before, _ := s.export(audit.Platform)
			for _, end := range []error{errParticular, nil} {
				if err := in(s.as("not-this-one"), func(tx sql.Tx) error {
					return errors.Join(s.chain.AppendTx(tx, audit.Record{Action: "composition.applied", Object: name}), end)
				}); !errors.Is(err, end) {
					t.Fatalf("%s: %v", name, err)
				}
			}
			s.want(audit.Platform, append(objectsOf(before), name)...)
		}
		s.sealed(audit.Platform, 2) // by the job of the platform, which has no handle
		s.want("not-this-one")
		if err := s.view.InTx(t.Context(), func(tx sql.Tx) error { return s.chain.AppendTx(tx, audit.Record{Action: "a"}) }); !errors.Is(err, audit.ErrTenantRequired) {
			t.Errorf("AppendTx in a transaction of sql with no handle = %v, want ErrTenantRequired", err)
		}
	})

	run("purge is recorded", func(t *testing.T, s *chainSite) {
		s.append("gone", "one", "two")
		s.append("stays", "one")
		sealed := s.sealed("gone", 2)
		platform, _ := s.export(audit.Platform)
		const purge = "SELECT audit_chain.tenant_purge('gone')"
		if err := s.under(role("aiops-test/caller"), nil, purge); !denied(err) {
			t.Errorf("a purge by the role of another plugin = %v, want it denied", err)
		}
		for tenant, st := range map[string]string{"stays": purge, "": "SELECT audit_chain.tenant_purge('platform')", "platform": "SELECT audit_chain.tenant_purge('')"} {
			if err := s.under(role(auditchain.ID), map[string]string{driver.TenantSetting: tenant}, st); !denied(err) {
				t.Errorf("%s in a transaction of %q = %v, want it denied", st, tenant, err)
			}
		}
		if err := s.under(role(auditchain.ID), nil, purge, "SELECT 1/0"); err == nil {
			t.Error("a purge that rolls back committed")
		}
		s.want("gone", "one", "two")
		if err := s.under(role(auditchain.ID), nil, purge); err != nil {
			t.Fatal(err)
		}
		if n := s.count("audit_chain.audit_event WHERE tenant_id = 'gone'") + s.count("audit_chain.audit_chain_head WHERE tenant_id = 'gone'"); n != 0 {
			t.Errorf("the purge left %d rows", n)
		}
		s.want("stays", "one")
		after, err := s.export(audit.Platform)
		if err != nil || len(after.Events) <= len(platform.Events) {
			t.Fatalf("the chain of the platform holds %d events after the purge and %d before it, %v", len(after.Events), len(platform.Events), err)
		}
		e, want := after.Events[len(after.Events)-1], map[string]string{"events": fmt.Sprint(len(sealed.Events)), "sealed": fmt.Sprint(sealed.Head.Seq), "hash": fmt.Sprintf("%x", sealed.Head.Hash)}
		if e.Action != "chain.purged" || e.Object != "gone" || e.Plugin != auditchain.ID || !maps.Equal(e.Detail, want) {
			t.Errorf("the record of the purge is %+v, want the detail %v", e, want)
		}
		s.append("gone", "again")
		s.want("gone", "again") // a chain of its own, from the event 1
		if err := s.wide.InTx(t.Context(), func(tx sql.Tx) error { return s.chain.AppendTx(tx, audit.Record{Action: "after.the.purge"}) }); err != nil {
			t.Fatal(err)
		}
		s.sealed(audit.Platform, e.Seq)
	})
}
