// SPDX-License-Identifier: Apache-2.0

package jobsqueue_test

import (
	"context"
	"io/fs"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	sqldeffake "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, whose client works jobs on PostgreSQL, with the fakes of
// the other definitions around it. With no AIOPS_TEST_DSN it fails, naming the variable: a
// pass on anything else would attest a provider that never ran. TestJobsQueueSuiteOnDSN of
// cmd/aiopsctl/smokeboot runs the same suite beside the real rows of sql, kv and durable.
func TestConformance(t *testing.T) { conformance.Run(t, MountJobs) }

// sites bounds the cases that run at once: each has two processes, and one server, which
// takes 100 connections, serves them and the tests of other packages.
var sites = make(chan struct{}, 4)

// MountJobs is the mount that step 5 of plugin check looks up by its name.
func MountJobs(t *testing.T) *conformance.Env {
	sites <- struct{}{}
	t.Cleanup(func() { <-sites })
	db := sqlfake.New(t)
	module, err := plugin.DurableModule(jobsqueue.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	marks, err := fs.Glob(module.Migrations, "*")
	if err != nil {
		t.Fatal(err)
	}
	digest, err := conformance.Catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	// The fake of sql serves one schema, so the table of the callers stands beside those of
	// the provider.
	migrate := func(ctx context.Context, tx sql.Tx, step durable.MigrationStep) error {
		if step.Version <= len(marks) {
			return module.Migrator.(durable.Migrator)(ctx, tx, step)
		}
		_, err := tx.(interface{ Pgx() pgx.Tx }).Pgx().Exec(ctx, conformance.TableSQL+"GRANT SELECT, INSERT ON conformance_state TO "+pgx.Identifier{step.Role}.Sanitize())
		return err
	}
	spec, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "jobs_queue", Migrator: migrate, Version: len(marks) + 1,
		Catalog: conformance.Catalog, CatalogDigest: digest})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := driver.Compile(conformance.Catalog, digest, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Four connections in a pool, the least that pgx gives, and not one for each processor.
	// An idle one closes soon, so the site holds about four for each process.
	dsn, err := url.Parse(db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	q := dsn.Query()
	q.Set("pool_max_conns", "4")
	q.Set("pool_max_conn_idle_time", "1s")
	q.Set("pool_health_check_period", "1s")
	dsn.RawQuery = q.Encode()
	_, database := sqldeffake.NewPostgres(dsn.String(), db.RolePrefix, spec, plan)
	return process(t, database, &conformance.Solo{SQL: true})
}

// process mounts one process of a site on what database provides.
func process(t *testing.T, database kernel.Plugin, solo *conformance.Solo) *conformance.Env {
	launcher, launchPlugin := launchfake.New()
	launcher.TableFn, launcher.ModulesFn = solo.Lookup, solo.Modules
	declared, durablePlugin := conformance.NewDeclared()
	_, clockPlugin := clockfake.New()
	_, kvPlugin := kvfake.New()
	_, tenantsPlugin := tenantsfake.New()
	env := &conformance.Env{Root: kerneltest.New(t), Now: time.Now, Advance: time.Sleep, Purge: declared.Purge,
		Replica: func(t *testing.T) *conformance.Env { return process(t, database, solo) }}
	kerneltest.Mount(env.Root, launchPlugin, database, durablePlugin, clockPlugin, kvPlugin, tenantsPlugin)
	env.Consumer = solo.Consumer(env.Root)
	env.Mounts(t, launcher, jobsqueue.Plugin, map[string]any{"workers": int64(1)})
	return env
}
