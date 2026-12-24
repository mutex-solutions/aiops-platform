// SPDX-License-Identifier: Apache-2.0

package limiter_test

import (
	"testing"
	"time"

	limiter "github.com/mutex-solutions/aiops-platform/plugins/limiter"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// term is the default of the row.
const term = time.Minute

// The suite runs on the row itself, over its schema on PostgreSQL. With no PostgreSQL it
// fails, naming the variable: a pass on anything else would attest a provider that never ran.
// TestLimiterSuiteOnDSN of cmd/aiopsctl/smokeboot runs the same suite beside the real rows of
// sql and durable.
func TestConformance(t *testing.T) { conformance.Run(t, MountLimiter) }

// MountLimiter is the mount that step 5 of plugin check looks up by its name.
func MountLimiter(t *testing.T) *conformance.Env { return replica(t, provision(t)) }

// provision makes the schema of the row, as durable does, in a database of its own.
func provision(t *testing.T) *sqlfake.Bundle {
	t.Helper()
	db := sqlfake.New(t)
	module, err := plugin.DurableModule(limiter.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	if module.Migrations == nil {
		t.Fatal("the row declares no schema")
	}
	ms, err := driver.ParseMigrations(module.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := module.Catalog.(sql.Catalog)
	digest, err := catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "limiter", Maintenance: true, Migrations: ms, Catalog: catalog, CatalogDigest: digest}); err != nil {
		t.Fatal(err)
	}
	return db
}

// replica mounts the row on a root and a clock of its own over db.
func replica(t *testing.T, db *sqlfake.Bundle, opts ...kerneltest.Option) *conformance.Env {
	_, chain := auditfake.New()
	return replicaWith(t, db, chain, opts...)
}

// replicaWith is replica with the chain of another replica, or one that a test reads.
func replicaWith(t *testing.T, db *sqlfake.Bundle, chain kernel.Plugin, opts ...kerneltest.Option) *conformance.Env {
	t.Helper()
	_, directory := tenantsfake.New()
	clk, cp := clockfake.New()
	root := kerneltest.New(t, opts...)
	kerneltest.Mount(root, cp, chain, directory, db.Plugin)
	f := root.Plugin(limiter.Plugin, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &conformance.Env{Root: root, Provider: f, Term: term, Advance: func(d time.Duration) { advance(t, clk, d) },
		Peer: func(t *testing.T) *conformance.Env { return replica(t, db) }}
}

// advance moves the clock by d in steps of the renewals. The row starts its next timer when
// the renewals of the last one are done.
func advance(t *testing.T, clk *clockfake.Clock, d time.Duration) {
	t.Helper()
	armed := func() {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); clk.Pending() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the row does not wait for its next renewals")
			}
		}
	}
	for armed(); d > 0; armed() {
		step := min(d, term/3)
		clk.Advance(step)
		d -= step
	}
}
