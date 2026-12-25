// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	createlistener "github.com/mutex-solutions/aiops-platform/test/dist/plugins/create-listener"
	tenanttoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenant-toy"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

const (
	sagas = "SELECT concat_ws(' ', tenant, saga, step, status, attempts) FROM tenant_lifecycle.lifecycle_step ORDER BY 1"
	index = "SELECT id || ' ' || status FROM tenant_directory.tenant_index ORDER BY 1"
	made  = " create tenant/create done 1"
)

// table is the table name of the plugin id.
func table(t testing.TB, id, name string) string {
	t.Helper()
	schema, err := driver.DerivedName(id)
	if err != nil {
		t.Fatal(err)
	}
	return schema + "." + name
}

// N1. The first boot of a site on an empty database makes the tenant default, and a listener of
// tenant/create is asked for its step once. A later boot asks nobody for a tenant that is there.
func TestFirstBootCreatesDefaultOnce(t *testing.T) {
	// The rows of aiops-base as they ship, with a toy that hears the hook. The later boot is
	// to make a second tenant, which stands behind default in the list: once that one is there,
	// default was looked at.
	t.Run("the toy listener", func(t *testing.T) {
		s := newSite(t)
		steps := "SELECT tenant_id || ' ' || calls FROM " + table(t, createlistener.ID, "made") + " ORDER BY 1"
		files := map[string]string{
			"profiles/first/profile.yaml": "bundles: [aiops-core, aiops-base, first]\n",
			"bundles/first/bundle.yaml": `- insert:
    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}, roles: [worker]}
    - {id: store, plugin: aiops-test/toy-provider, roles: [worker]}
    - {id: listener, plugin: aiops/example-create-listener, roles: [worker]}
`,
		}
		p := s.toys("first", "", files)
		s.until("the saga of the first boot", sagas, "default"+made)
		s.is("the step of the listener", steps, "default 1")
		s.is("the tenants", index, "default active")
		p.ready("tenant-lifecycle", "tenant-trees", "tenant-directory", "listener")
		p.stop()

		p = s.toys("first", "- {id: tenant-lifecycle, config: {tenants: [default, acme]}}\n", files)
		s.until("the sagas of the second boot", sagas, "acme"+made, "default"+made)
		s.is("the steps of the listener", steps, "acme 1", "default 1")
		s.is("the tenants of the second boot", index, "acme active", "default active")
		p.stop()
	})
	// The release: dev on a machine with no gateway, with the issuer and the administrator of the site.
	t.Run("the shipped dev", func(t *testing.T) {
		s := newSite(t)
		o := harness.NewOperators(t)
		ann, bob := o.Subject("default", "ann"), o.Subject("default", "bob")
		layer := fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}]}}\n- insert:\n", ann) +
			o.Rows("[edge, api, worker]", "default")
		p := s.shipped("dev", layer, nil)
		s.until("the saga of the first boot", sagas, "default"+made)
		s.is("the tenants", index, "default active")
		p.ready("tenant-lifecycle", "tenant-trees", "tenant-directory", "admin-api", "operators-default")

		answers := func(who, route string, code int, answer string) {
			t.Helper()
			if got, text := o.At(p.Proc, "default", who).Ask(route, ""); got != code || answer != "" && strings.TrimSpace(text) != answer {
				t.Errorf("%q asks %s and is answered %d %q, want %d %q", who, route, got, text, code, answer)
			}
		}
		const bindings = "/v1/admin/bindings"
		answers("ann", "GET "+bindings, 200, fmt.Sprintf(`{"bindings":[{"subject":%q,"role":"tenant-admin"}]}`, ann))
		answers("bob", "GET "+bindings, 403, "")
		answers("", "GET "+bindings, 401, "")
		answers("ann", "PUT "+bindings+"/"+url.PathEscape(bob)+"/tenant-admin", 204, "")
		answers("bob", "GET "+bindings, 200, "")
		p.stop()

		p = s.shipped("dev", layer, nil)
		p.ready("tenant-lifecycle", "tenant-trees", "tenant-directory", "admin-api", "operators-default")
		answers("bob", "GET "+bindings, 200, "")
		s.is("the saga after the second boot", sagas, "default"+made)
		s.is("the tenants of the second boot", index, "default active")
		s.is("the bindings on the chain", "SELECT object FROM audit_chain.audit_event WHERE tenant_id = 'default' AND action = 'tenant_binding.added' ORDER BY seq", ann, bob)
		p.stop()
	})
}

// trees is a process on the profile two-tenants, with a caller for each tenant.
type trees struct {
	*proc
	dirs map[string]string // of the callers
}

func newTrees(t testing.TB) *trees {
	t.Helper()
	s := newSite(t)
	w := &trees{dirs: map[string]string{"acme": t.TempDir(), "globex": t.TempDir()}}
	w.proc = s.toys("two-tenants", w.more(""), nil)
	s.until("the tenants", index, "acme active", "globex active")
	w.ready("@acme/toy", "@globex/toy", "caller-acme", "caller-globex")
	return w
}

// more is the layer of the callers, with lines of a patch behind it.
func (w *trees) more(lines string) string {
	return fmt.Sprintf(`- insert:
    - {id: caller-acme, plugin: aiops/example-caller, roles: [worker], config: {dir: %q, tenant: acme}}
    - {id: caller-globex, plugin: aiops/example-caller, roles: [worker], config: {dir: %q, tenant: globex}}
`, w.dirs["acme"], w.dirs["globex"]) + lines
}

// submit applies the layer with lines behind it and returns the operation once it is final.
func (w *trees) submit(lines string) *teststate.Op {
	w.s.Helper()
	if err := write(w.Home, w.home, w.s.layer()+w.more(lines)); err != nil {
		w.s.Fatal(err)
	}
	w.ops++
	if err := w.Submit(fmt.Sprint(w.ops)); err != nil {
		w.s.Fatal(err)
	}
	return w.wait("the operation is final", func(got harness.Snapshot) bool { return got.OpDone(w.ops) }).State.Reload
}

// answers holds what the toy answers each tenant to want, by tenant.
func (w *trees) answers(msg string, want map[string]string) {
	w.s.Helper()
	for tenant, answer := range want {
		if got := w.s.ask(w.dirs[tenant], msg); got.Reply != answer {
			w.s.Errorf("the toy answers %q of the tenant %q with %+v, want %q", msg, tenant, got, answer)
		}
	}
}

// holds is what the toy of a tenant whose last put was v answers.
func holds(tenant, v, msg string) string {
	return fmt.Sprintf("%s holds notes [%q] kv %q secret %q token \"\": %s", tenant, v, v, v, msg)
}

func outcome(rows []teststate.Verdict, id string) string {
	i := slices.IndexFunc(rows, func(v teststate.Verdict) bool { return v.ID == id })
	if i < 0 {
		return "none"
	}
	return rows[i].Outcome
}

// N2. A plugin of tenant scope is ACTIVE in the trees of two tenants. It has the bound keys
// alone, and a generation that would give it the process form of one is refused. Neither tree
// reads what the other wrote, in the table, in kv, in secrets or on the audit chain.
func TestTwoTreesOnBoundViewsOnly(t *testing.T) {
	w := newTrees(t)
	bound := []string{"sql", "kv", "blob", "secrets", "audit", "sidecars", "tenants"}
	views := 0
	for _, d := range tenanttoy.Plugin.Inject {
		if name, is := strings.CutSuffix(d.Key().Name(), ".Bound"); slices.Contains(bound, name) && !is {
			t.Errorf("the toy injects the process form of %s", name)
		} else if is {
			views++
		}
	}
	if views != 5 {
		t.Errorf("the toy injects %d bound views, want 5: this test says what they keep apart", views)
	}
	w.answers("put one", map[string]string{"acme": "acme: put one"})
	w.answers("get 0", map[string]string{"acme": holds("acme", "one", "get 0"), "globex": `globex holds notes [] kv "" secret "" token "": get 0`})
	w.answers("put two", map[string]string{"globex": "globex: put two"})
	w.answers("get 1", map[string]string{"acme": holds("acme", "one", "get 1"), "globex": holds("globex", "two", "get 1")})
	w.s.is("the rows of the table", "SELECT tenant_id || ' ' || value FROM "+table(t, tenanttoy.ID, "note")+" ORDER BY 1", "acme one", "globex two")
	w.s.is("the entries of kv", "SELECT tenant_id || ' ' || convert_from(value, 'UTF8') FROM kv_postgres.entries WHERE scope = '"+tenanttoy.ID+"' ORDER BY 1", "acme one", "globex two")
	w.s.is("the records of the toy", "SELECT concat_ws(' ', tenant_id, row_id, action, object) FROM audit_chain.audit_event WHERE action = 'toy.put' ORDER BY 1",
		"acme @acme/toy toy.put one", "globex @globex/toy toy.put two")

	for _, key := range bound {
		op := w.submit("- {id: toy, inject: [" + key + "]}\n")
		if op.Status != "rejected" || !slices.Contains(op.Denied, "toy") || !strings.Contains(op.Error, "injects the process form of "+key) {
			t.Errorf("the toy with the process form of %s: %+v", key, op)
		}
	}
	w.answers("get 2", map[string]string{"acme": holds("acme", "one", "get 2"), "globex": holds("globex", "two", "get 2")})
	w.stop()
}

// N4. A generation in which a row of the process fails is restored, and so is one in which the
// copy of one tenant fails. The chain of the platform has the verdict on each generation, with
// what failed, and that on each restore.
func TestAFailedGenerationIsRestoredAndAudited(t *testing.T) {
	w := newTrees(t)
	w.answers("put one", map[string]string{"acme": "acme: put one", "globex": "globex: put one"})
	before := w.Snap().State.Digest

	op := w.submit("- insert:\n    - {id: broken, plugin: aiops-test/fail-apply, roles: [worker]}\n")
	if op.Status != "rolled back" || outcome(op.Verdict, "broken") != "fail" || op.Rollback == nil || op.Rollback.Error != "" {
		t.Fatalf("a generation with a row that fails: %+v, %+v", op, op.Rollback)
	}
	first := "sha256:" + op.Digest
	op = w.submit("- {id: toy, config: {failFor: globex}}\n")
	if op.Status != "rolled back" || outcome(op.Verdict, "@acme/toy") != "pass" || outcome(op.Verdict, "@globex/toy") != "fail" ||
		op.Rollback == nil || op.Rollback.Error != "" || outcome(op.Rollback.Verdict, "@globex/toy") != "pass" {
		t.Fatalf("a generation with a copy that fails: %+v, %+v", op, op.Rollback)
	}
	second := "sha256:" + op.Digest

	w.ready("@acme/toy", "@globex/toy")
	got := w.wait("the restored generation", func(got harness.Snapshot) bool { return got.State.Digest == before })
	if is := states(got)["broken"]; is != "" {
		t.Errorf("the row that failed is %s after the restore", is)
	}
	w.answers("get 1", map[string]string{"acme": holds("acme", "one", "get 1"), "globex": holds("globex", "one", "get 1")})
	w.s.is("the verdicts on the chain of the platform", `SELECT concat_ws(' ', action, detail::json->>'digest', detail::json->>'verdict', detail::json->>'failed') FROM audit_chain.audit_event
		WHERE tenant_id = 'platform' AND action LIKE 'composition.%' ORDER BY seq`,
		"composition.applied "+first+" fail broken", "composition.restored sha256:"+before+" pass",
		"composition.applied "+second+" fail @globex/toy", "composition.restored sha256:"+before+" pass")
	w.stop()
}

// N5. Two processes of the release run dev on one database. The second one is not ready, says
// that several processes need composer, and leaves the first one ready. Once the first has gone it
// is the committer, and ready.
func TestASecondProcessFailsReadiness(t *testing.T) {
	s := newSite(t)
	first := s.shipped("dev", "", nil)
	first.ready("tenant-lifecycle", "tenant-trees", "reload")
	second := s.shipped("dev", "", nil)
	second.wait("the second process names composer", func(got harness.Snapshot) bool {
		return got.Running() && strings.Contains(got.Output, "composer")
	})
	for range 100 { // for three seconds, longer than the two after which the lock is tried again
		if second.Snap().Status.Ready {
			t.Fatalf("the second process is ready beside the first: %+v", second.Snap().Status)
		}
		if !first.Snap().Status.Ready {
			t.Fatalf("the first process is not ready beside the second: %+v", first.Snap().Status)
		}
		select {
		case <-second.Exited():
			t.Fatalf("the second process ended with %d", second.Code())
		case <-first.Exited():
			t.Fatalf("the first process ended with %d", first.Code())
		case <-time.After(30 * time.Millisecond):
		}
	}
	first.stop()
	second.ready("tenant-lifecycle", "tenant-trees", "reload")
	s.is("the tenants of both", index, "default active")
	second.stop()
}
