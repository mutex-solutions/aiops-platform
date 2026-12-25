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
	tenantlifecycle "github.com/mutex-solutions/aiops-platform/plugins/tenant-lifecycle"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	createlistener "github.com/mutex-solutions/aiops-platform/test/dist/plugins/create-listener"
)

// lifecycleSite is one database on which processes of the test distribution boot with
// aiops-base and a listener of tenant/create.
type lifecycleSite struct {
	*testing.T
	db          *sqlfake.Bundle
	refs        string
	saga, steps string // queries, for the sagas and for what the listener made
	bundles     string // more bundles of the release, each with ", " behind it
}

func newLifecycleSite(t *testing.T) *lifecycleSite {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run this case on PostgreSQL")
	}
	harness.Binary(t) // built before the case takes a slot
	smokeboot.BesideOthers(t)
	s := &lifecycleSite{T: t, db: sqlfake.New(t), refs: t.TempDir()}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, "http://nobody:nothing@127.0.0.1:1/none") // blob-s3 dials nothing before a call
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(s.refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	table := func(id, name string) string {
		schema, err := driver.DerivedName(id)
		if err != nil {
			t.Fatal(err)
		}
		return schema + "." + name
	}
	s.saga = "SELECT concat_ws(' ', tenant, saga, step, status, attempts, error) FROM " + table(tenantlifecycle.ID, "lifecycle_step") + " ORDER BY 1"
	s.steps = "SELECT tenant_id || ' ' || calls FROM " + table(createlistener.ID, "made") + " ORDER BY 1"
	return s
}

// boot starts a process that is to make the tenants, a list of YAML. listener and jobs are
// the configs of those two rows, and more are lines of the bundle behind them.
func (s *lifecycleSite) boot(tenants, listener, jobs string, more ...string) *harness.Proc {
	s.Helper()
	p, err := harness.Start(s, harness.Binary(s.T), harness.Options{Profile: "tenancy", Context: s.Context(), Limits: harness.ReleaseLimits, RefsDir: s.refs, Install: func(home string) error {
		return write(home, map[string]string{
			"profiles/tenancy/profile.yaml": "bundles: [aiops-core, aiops-base, " + s.bundles + "tenancy]\n",
			"profiles/tenancy/aiops.patch.yml": fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: jobs-queue, config: %[2]s}
- {id: tenant-lifecycle, config: {tenants: %[3]s}}
`, s.db.RolePrefix, jobs, tenants) + smokeboot.AnyPorts,
			"bundles/tenancy/bundle.yaml": fmt.Sprintf(`- insert:
    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}, roles: [worker]}
    - {id: store, plugin: aiops-test/toy-provider, roles: [worker]}
    - {id: state, plugin: aiops-test/test-state, roles: [worker]}
    - {id: listener, plugin: aiops/example-create-listener, roles: [worker], config: %s}
`, listener) + strings.Join(more, ""),
		})
	}})
	if err != nil {
		s.Fatal(err)
	}
	s.Cleanup(func() {
		if s.Failed() {
			s.Logf("the output of a process:\n%s", p.Output())
		}
		p.Release()
	})
	return p
}

// until waits until query gives want.
func (s *lifecycleSite) until(what string, limit time.Duration, query string, want ...string) {
	s.Helper()
	var got []string
	var err error
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got, err = smokeboot.Column(s.Context(), s.db, query); err == nil && slices.Equal(got, want) { // an error: no schema yet
			return
		}
	}
	s.Fatalf("%s: the database holds %q, %v; want %q", what, got, err, want)
}

func (s *lifecycleSite) is(what, query string, want ...string) {
	s.Helper()
	if got, err := smokeboot.Column(s.Context(), s.db, query); err != nil || !slices.Equal(got, want) {
		s.Errorf("%s: the database holds %q, %v; want %q", what, got, err, want)
	}
}

func (s *lifecycleSite) stop(p *harness.Proc) {
	s.Helper()
	if code := p.Stop(20 * time.Second); code != 0 {
		s.Errorf("the process ends with %d", code)
	}
}

const made = " create tenant/create done "

// TestFirstBootCreatesDefaultOnce: the first boot of a site on an empty database makes the
// tenant default, and the listener of tenant/create is asked for its step once.
func TestFirstBootCreatesDefaultOnce(t *testing.T) {
	s := newLifecycleSite(t)
	p := s.boot("[default]", "{}", "{}")
	s.until("the saga of the first boot", time.Minute, s.saga, "default"+made+"1 ")
	s.is("the step of the listener", s.steps, "default 1")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		return got.Running() && got.RowState("tenant-lifecycle") == "ACTIVE" && got.RowState("listener") == "ACTIVE"
	}); !ok {
		t.Errorf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	s.stop(p)
	s.is("the saga after the end of the process", s.saga, "default"+made+"1 ")
	s.is("the step of the listener after it", s.steps, "default 1")
}

// TestSecondBootDispatchesNothing: a later boot asks no listener for a tenant that is made and
// writes nothing about it. That boot is to make a second tenant, which stands behind default in
// the list, so once that one is there default was looked at.
func TestSecondBootDispatchesNothing(t *testing.T) {
	s := newLifecycleSite(t)
	p := s.boot("[default]", "{}", "{}")
	s.until("the saga of the first boot", time.Minute, s.saga, "default"+made+"1 ")
	s.stop(p)
	const jobs = "SELECT kind || ' ' || state FROM jobs_queue.river_job WHERE kind LIKE 'tenant_lifecycle.%' ORDER BY 1"
	at := "SELECT updated_at::text FROM tenant_lifecycle.lifecycle_step WHERE tenant = 'default'"
	before, err := smokeboot.Column(t.Context(), s.db, at)
	if err != nil || len(before) != 1 {
		t.Fatalf("the time of the saga is %q, %v", before, err)
	}
	const job = "tenant_lifecycle.create completed"
	s.is("the jobs of the first boot", jobs, job)
	p = s.boot("[default, acme]", "{}", "{}")
	s.until("the saga of the second boot", time.Minute, s.saga, "acme"+made+"1 ", "default"+made+"1 ")
	s.is("the steps of the listener", s.steps, "acme 1", "default 1")
	s.is("the time of the first saga", at, before...)
	s.stop(p)
	s.is("the jobs of both boots", jobs, job, job)
}

// TestACrashAfterDispatchRunsAgain kills the process once the listener has done its step and
// before the saga has written that. The next process asks again, and the step is one all the
// same. It has a short rescueAfter, or it would take a minute for the first one to count as
// gone.
func TestACrashAfterDispatchRunsAgain(t *testing.T) {
	s := newLifecycleSite(t)
	p := s.boot("[default]", "{stay: true}", "{}")
	s.until("the step of the listener", time.Minute, s.steps, "default 1")
	p.Kill()
	s.is("the saga of the killed process", s.saga, "default create tenant/create creating 1 ")
	p = s.boot("[default]", "{}", "{jobTimeout: 5s, rescueAfter: 6s}")
	s.until("the saga of the next process", 2*time.Minute, s.saga, "default"+made+"2 ")
	s.is("the step of the listener", s.steps, "default 2")
	s.stop(p)
}
