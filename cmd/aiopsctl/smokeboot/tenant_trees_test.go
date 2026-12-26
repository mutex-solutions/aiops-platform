// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// treesSite is a process of the test distribution on the profile two-tenants, with a caller
// for each of the two tenants and one that calls for none.
type treesSite struct {
	*lifecycleSite
	p    *harness.Proc
	dirs map[string]string // of the callers
	ops  uint64
}

func newTreesSite(t *testing.T) *treesSite {
	s := &treesSite{lifecycleSite: newLifecycleSite(t), dirs: map[string]string{"acme": t.TempDir(), "globex": t.TempDir(), "": t.TempDir()}}
	var err error
	s.p, err = harness.Start(s, harness.Binary(t), harness.Options{Profile: "two-tenants", Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: s.refs,
		Install: func(home string) error { return write(home, map[string]string{s.layer(): s.patch("")}) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", s.p.Output())
		}
		s.p.Release()
	})
	s.until("the sagas", time.Minute, "SELECT id FROM tenant_directory.tenant_index ORDER BY 1", "acme", "globex")
	s.row("the callers and the copies", func(got harness.Snapshot) bool {
		return got.RowState("caller-acme") == "ACTIVE" && copied(got, "@acme/toy") == "ACTIVE" && copied(got, "@globex/toy") == "ACTIVE"
	})
	return s
}

// copied is the state of a copy in the status of the process, "" for none.
func copied(got harness.Snapshot, id string) string {
	for _, r := range got.Status.Rows {
		if r.ID == id {
			return r.State
		}
	}
	return ""
}

func (s *treesSite) layer() string { return "profiles/two-tenants/aiops.patch.yml" }

// patch is the layer of the site, with more, the lines of a patch, behind it.
func (s *treesSite) patch(more string) string {
	var callers strings.Builder
	for _, tenant := range []string{"", "acme", "globex"} {
		fmt.Fprintf(&callers, "    - {id: caller-%s, plugin: aiops/example-caller, roles: [worker], config: {dir: %q, tenant: %q}}\n", name(tenant), s.dirs[tenant], tenant)
	}
	return fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
`, s.db.RolePrefix) + smokeboot.AnyPorts + "- insert:\n" + callers.String() + more
}

func name(tenant string) string {
	if tenant == "" {
		return "none"
	}
	return tenant
}

func (s *treesSite) row(what string, ok func(harness.Snapshot) bool) harness.Snapshot {
	s.Helper()
	got, held := s.p.Until(time.Minute, ok)
	if !held {
		s.Fatalf("not in a minute: %s: %+v", what, got.State)
	}
	return got
}

// submit applies the layer of the site with more behind it, and returns the operation.
func (s *treesSite) submit(more string) *teststate.Op {
	s.Helper()
	if err := write(s.p.Home, map[string]string{s.layer(): s.patch(more)}); err != nil {
		s.Fatal(err)
	}
	s.ops++
	if err := s.p.Submit(fmt.Sprint(s.ops)); err != nil {
		s.Fatal(err)
	}
	return s.row("the operation is final", func(got harness.Snapshot) bool { return got.OpDone(s.ops) }).State.Reload
}

// asks sends msg as each tenant and holds what the echoer of the toy answers to want, by tenant.
func (s *treesSite) asks(msg string, want map[string]string) {
	s.Helper()
	for tenant, answer := range want {
		file := filepath.Join(s.dirs[tenant], caller.Control)
		if err := os.WriteFile(file+".tmp", []byte(msg), 0o600); err != nil {
			s.Fatal(err)
		}
		if err := os.Rename(file+".tmp", file); err != nil {
			s.Fatal(err)
		}
		if got := answerOf(s.T, s.dirs[tenant], msg, "toy"); got.Reply != answer {
			s.Errorf("the toy answers %q of the tenant %q with %+v, want %q", msg, tenant, got, answer)
		}
	}
}

func holds(tenant, v, token, msg string) string {
	return fmt.Sprintf("%s holds notes [%q] kv %q secret %q token %q: %s", tenant, v, v, v, token, msg)
}

func verdictOf(rows []teststate.Verdict, id string) string {
	i := slices.IndexFunc(rows, func(v teststate.Verdict) bool { return v.ID == id })
	if i < 0 {
		return "none"
	}
	return rows[i].Outcome
}

// TestTenantTreesOnDSN: on the built binary and a real database a plugin of tenant scope runs in
// two trees, on the views of tenant-trees alone. Neither reads what the other wrote, in the
// table, in kv, in secrets, in the audit chain or through a reference of its config. A
// generation that fails in one tree is restored, and the chain of the platform says so.
func TestTenantTreesOnDSN(t *testing.T) {
	s := newTreesSite(t)
	s.asks("get 0", map[string]string{"acme": `acme holds notes [] kv "" secret "" token "": get 0`, "globex": `globex holds notes [] kv "" secret "" token "": get 0`})
	s.asks("put one", map[string]string{"acme": "acme: put one"})
	s.asks("put two", map[string]string{"globex": "globex: put two"})
	s.asks("get 1", map[string]string{"acme": holds("acme", "one", "", "get 1"), "globex": holds("globex", "two", "", "get 1")})
	s.asks("hi", map[string]string{"": ""}) // a call with no tenant reaches no tree

	s.is("the rows of the table", `SELECT tenant_id || ' ' || value FROM aiops_test__tenant_toy.note ORDER BY 1`, "acme one", "globex two")
	s.is("the records of the toy", "SELECT concat_ws(' ', tenant_id, plugin, row_id, action, object) FROM audit_chain.audit_event WHERE action = 'toy.put' ORDER BY 1",
		"acme aiops-test/tenant-toy @acme/toy toy.put one", "globex aiops-test/tenant-toy @globex/toy toy.put two")

	op := s.submit(`- {id: toy, config: {token: "${secret:value}"}}` + "\n")
	if op.Status != "passed" || verdictOf(op.Verdict, "@acme/toy") != "pass" || verdictOf(op.Verdict, "@globex/toy") != "pass" {
		t.Fatalf("a reference to the secret of each tenant: %+v", op)
	}
	s.asks("get 2", map[string]string{"acme": holds("acme", "one", "one", "get 2"), "globex": holds("globex", "two", "two", "get 2")})

	// A secret that a tenant does not hold is found by the verdict on the trees.
	op = s.submit(`- {id: toy, config: {token: "${secret:absent}"}}` + "\n")
	if op.Status != "rolled back" || verdictOf(op.Verdict, "@acme") != "fail" || verdictOf(op.Verdict, "@acme/toy") != "pass" { // the copy keeps its instance
		t.Fatalf("a reference to a secret that no tenant holds: %+v", op)
	}

	op = s.submit(`- {id: toy, config: {token: "${secret:value}", failFor: globex}}` + "\n")
	if op.Status != "rolled back" || verdictOf(op.Verdict, "@globex/toy") != "fail" || op.Rollback == nil || verdictOf(op.Rollback.Verdict, "@globex/toy") != "pass" {
		t.Fatalf("a generation that fails in one tree: %+v, %+v", op, op.Rollback)
	}
	s.asks("get 3", map[string]string{"acme": holds("acme", "one", "one", "get 3"), "globex": holds("globex", "two", "two", "get 3")})
	s.is("the verdicts of the platform", `SELECT concat_ws(' ', action, detail::json->>'verdict', detail::json->>'failed') FROM audit_chain.audit_event
		WHERE tenant_id = 'platform' AND action IN ('composition.applied', 'composition.restored') ORDER BY seq`,
		"composition.applied pass", "composition.applied fail @acme,@globex", "composition.restored pass",
		"composition.applied fail @globex/toy", "composition.restored pass")

	op = s.submit(`- {id: toy, enabled: false}` + "\n")
	if op.Status != "passed" {
		t.Fatalf("the row disabled: %+v", op)
	}
	s.row("the copies are gone", func(got harness.Snapshot) bool {
		return copied(got, "@acme/toy") == "" && copied(got, "@globex/toy") == ""
	})
	s.stop(s.p)
}

// TestATreeRowWithTheProcessFormIsRefused: a row of tenant scope that asks for the process form
// of a key that has a bound one is denied by gate check 8 of a live generation, and what runs
// goes on (ADR-065 decision 5).
func TestATreeRowWithTheProcessFormIsRefused(t *testing.T) {
	s := newTreesSite(t)
	for _, key := range []string{"kv", "tenants"} {
		op := s.submit(fmt.Sprintf("- {id: toy, inject: [%s]}\n", key))
		if op.Status != "rejected" || !slices.Contains(op.Denied, "toy") || !strings.Contains(op.Error, "injects the process form of "+key) {
			t.Errorf("the toy with the process form of %s: %+v", key, op)
		}
	}
	s.asks("hi", map[string]string{"acme": "acme: hi", "globex": "globex: hi"})
	s.stop(s.p)
}
