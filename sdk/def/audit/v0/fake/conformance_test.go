// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestConformance(t *testing.T) { conformance.Run(t, mount) }

// The suite holds for bound views too: each call goes through the view that Bind makes for
// its tenant, under a context that carries the handle of another.
func TestConformanceThroughBind(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Env {
		env := mount(t)
		var trees *kernel.Context // stands for the activation of tenant-trees
		kerneltest.Mount(kerneltest.New(t), kernel.Define(kernel.Plugin{ID: "test/trees", Apply: func(c *kernel.Context, _ any) error { trees = c; return nil }}))
		env.View = func(a audit.Audit) audit.Audit { return perTenant{trees, a} }
		return env
	})
}

type perTenant struct {
	trees *kernel.Context
	inner audit.Audit
}

func (p perTenant) bind(ctx context.Context) (context.Context, audit.Audit) {
	h, _ := tenants.FromContext(ctx)
	return tenantsfake.As(ctx, "of the caller"), audit.Bind(p.trees, p.inner, h)
}

func (p perTenant) AppendTx(tx sql.Tx, r audit.Record) error {
	id, err := audit.ChainOf(tx)
	if err != nil {
		return p.inner.AppendTx(tx, r)
	}
	_, bound := p.bind(tenantsfake.As(context.Background(), id))
	return bound.AppendTx(tx, r)
}

func (p perTenant) Append(ctx context.Context, r audit.Record) error {
	ctx, bound := p.bind(ctx)
	return bound.Append(ctx, r)
}

func (p perTenant) Export(ctx context.Context, after int64, limit int) (audit.Page, error) {
	ctx, bound := p.bind(ctx)
	return bound.Export(ctx, after, limit)
}

// mount runs the fake with the fakes of launch and sql around it.
func mount(t *testing.T) conformance.Env {
	m, root := conformance.NewMemory(), kerneltest.New(t)
	lf, lp := launchfake.New()
	lf.TableFn = m.Table
	db := sqlfake.New(t)
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "conformance", Catalog: conformance.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.StateSQL}}}); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(root, lp, db.Plugin)
	f, p := fake.NewWithModules()
	return m.Env(t, root, p, f.Seal)
}
