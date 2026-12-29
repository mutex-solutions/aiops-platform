// SPDX-License-Identifier: Apache-2.0

package secrets_test

import (
	"bytes"
	"context"
	"testing"

	secrets "github.com/mutex-solutions/aiops-platform/plugins/secrets"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	configrefsfake "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over its schema on PostgreSQL and with the fakes of the
// other definitions around it. With no PostgreSQL it fails, naming the variable: a pass
// on anything else would attest a provider that never ran. TestSecretsSuiteOnDSN of
// cmd/aiopsctl/smokeboot runs the same suite beside the real rows of sql, durable and kek.
func TestConformance(t *testing.T) {
	conformance.Run(t, MountSecrets)
}

// MountSecrets is the mount that step 5 of plugin check looks up by its name.
func MountSecrets(t *testing.T) *conformance.Env {
	_, kek := kekfake.New()
	return replica(t, provision(t), kek).Env
}

// provision makes the schema of the row, as durable does, in a database of its own.
func provision(t *testing.T) *sqlfake.Bundle {
	t.Helper()
	db := sqlfake.New(t)
	module, err := plugin.DurableModule(secrets.Plugin)
	if err != nil {
		t.Fatal(err)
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
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "secrets", Migrations: ms, Catalog: catalog, CatalogDigest: digest}); err != nil {
		t.Fatal(err)
	}
	return db
}

// site is the row on a root of its own, which is one process of a site.
type site struct {
	*conformance.Env
	dir  *tenantsfake.Fake
	refs configrefsfake.DryRun
	db   sql.DB // of another consumer of the schema
}

func replica(t *testing.T, db *sqlfake.Bundle, kek kernel.Plugin) *site {
	_, chain := auditfake.New()
	return replicaWith(t, db, kek, chain)
}

// replicaWith is replica with a chain that the test reads.
func replicaWith(t *testing.T, db *sqlfake.Bundle, kek, chain kernel.Plugin) *site {
	t.Helper()
	launcher, lp := launchfake.New()
	_, dp := durablefake.New()
	directory, tp := tenantsfake.New()
	for _, id := range conformance.Tenants() {
		directory.Put(tenants.Record{ID: id, Status: tenants.StatusActive}, tenants.Limits{})
	}
	refs, rp := configrefsfake.New()
	root := kerneltest.New(t)
	rows := conformance.NewRows(t, root)
	launcher.TableFn = rows.Table(secrets.ID)
	s := &site{Env: &conformance.Env{Root: root, Rows: rows}, dir: directory, refs: refs}
	var purge durable.Purge
	kerneltest.Mount(root, lp, dp, tp, rp, kek, chain, db.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/reader",
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(durable.PurgeKey)},
		Apply:  func(c *kernel.Context, _ any) error { s.db, purge = sql.Key.Of(c), durable.PurgeKey.Of(c); return nil }}))
	s.Provider = root.Plugin(secrets.Plugin, nil)
	if err := s.Provider.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := root.Settle(t.Context()); err != nil { // the row has declared its reconciler
		t.Fatal(err)
	}
	rewrite := func(t *testing.T, from, to conformance.At, change func([]byte) []byte) {
		t.Helper()
		if err := secrets.Rewrite(s.db, as(t, from.Tenant), as(t, to.Tenant), from.Scope, from.Name, to.Scope, to.Name, change); err != nil {
			t.Fatal(err)
		}
	}
	s.Damage = func(t *testing.T, at conformance.At) {
		t.Helper()
		rewrite(t, at, at, func(b []byte) []byte { b = bytes.Clone(b); b[len(b)/2] ^= 1; return b })
	}
	s.Copy = func(t *testing.T, from, to conformance.At) {
		t.Helper()
		rewrite(t, from, to, bytes.Clone)
	}
	s.Purge = func(ctx context.Context, scope, tenant string) error {
		_, err := purge.Purge(ctx, scope, tenant)
		return err
	}
	return s
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }
