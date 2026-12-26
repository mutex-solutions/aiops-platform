// SPDX-License-Identifier: Apache-2.0

package audittest

import (
	"context"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The provider runs as it does in the test distribution, but for how often it seals.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Env { return mount(t, time.Hour) })
}

func mount(t *testing.T, sealEvery time.Duration) conformance.Env {
	s, m, root := newStore(), conformance.NewMemory(), kerneltest.New(t)
	lf, lp := launchfake.New()
	lf.TableFn = m.Table
	db := sqlfake.New(t)
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "conformance", Catalog: conformance.State,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: conformance.StateSQL}}}); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(root, lp, db.Plugin)
	return m.Env(t, root, provider(func() *store { return s }, sealEvery), func(ctx context.Context) error {
		h, _ := tenants.FromContext(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		if c := s.chains[h.Tenant()]; c != nil {
			c.seal(h.Tenant())
		}
		return nil
	})
}

// The provider seals on its own.
func TestSealsOnATimer(t *testing.T) {
	env := mount(t, time.Millisecond)
	var view audit.Audit
	env.Caller(t, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { view = audit.Key.Of(c); return nil }}))
	if err := env.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := tenantsfake.As(t.Context(), "tenant-a")
	if err := view.Append(ctx, audit.Record{Action: "a"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		p, err := view.Export(ctx, 0, 10)
		if err != nil || time.Now().After(end) {
			t.Fatalf("no seal: %+v, %v", p, err)
		}
		if p.Head.Seq == 1 {
			return
		}
	}
}
