// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"errors"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// inner notes the tenant of each call that reaches it.
type inner struct{ calls []string }

func (i *inner) note(h tenants.Handle, ok bool) {
	if !ok {
		i.calls = append(i.calls, "none")
		return
	}
	i.calls = append(i.calls, h.Tenant())
}

func (i *inner) AppendTx(tx sql.Tx, _ audit.Record) error { i.note(tx.Tenant(), true); return nil }
func (i *inner) Append(ctx context.Context, _ audit.Record) error {
	i.note(tenants.FromContext(ctx))
	return nil
}
func (i *inner) Export(ctx context.Context, _ int64, _ int) (audit.Page, error) {
	i.note(tenants.FromContext(ctx))
	return audit.Page{}, nil
}

type tx struct {
	sql.Tx
	h        tenants.Handle
	platform bool
}

func (t tx) Tenant() tenants.Handle { return t.h }
func (t tx) Platform() bool         { return t.platform }

func handle(t *testing.T, id string) tenants.Handle {
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), id))
	return h
}

// trees returns an activation that stands for the one of tenant-trees, and its release.
func trees(t *testing.T) (*kernel.Context, func()) {
	var c *kernel.Context
	root := kerneltest.New(t)
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/trees", Apply: func(cc *kernel.Context, _ any) error { c = cc; return nil }}), nil)
	deftest.Active(t, f)
	return c, func() { deftest.Dispose(t, root, f) }
}

func TestBoundIgnoresTheCallersHandle(t *testing.T) {
	in := &inner{}
	owner, _ := trees(t)
	b := audit.Bind(owner, in, handle(t, "acme"))
	for name, ctx := range map[string]context.Context{"no handle": t.Context(), "another tenant": tenantsfake.As(t.Context(), "other"),
		"the platform": tenantsfake.As(t.Context(), audit.Platform)} {
		in.calls = nil
		err := b.Append(ctx, audit.Record{Action: "a"})
		_, errExport := b.Export(ctx, 0, 1)
		if err != nil || errExport != nil || len(in.calls) != 2 || in.calls[0] != "acme" || in.calls[1] != "acme" {
			t.Errorf("%s: %v, %v, under %q; want both calls under acme", name, err, errExport, in.calls)
		}
	}
}

func TestBoundRefusesATxOfAnotherTenant(t *testing.T) {
	in := &inner{}
	owner, _ := trees(t)
	b := audit.Bind(owner, in, handle(t, "acme"))
	for name, c := range map[string]struct {
		tx   sql.Tx
		want error
	}{
		"its own tenant": {tx{h: handle(t, "acme")}, nil}, "another tenant": {tx{h: handle(t, "other")}, audit.ErrOtherTenant},
		"the platform": {tx{platform: true}, audit.ErrOtherTenant}, "no handle": {tx{}, audit.ErrTenantRequired}, "no transaction": {nil, audit.ErrInvalid},
	} {
		in.calls = nil
		err := b.AppendTx(c.tx, audit.Record{Action: "a"})
		if !errors.Is(err, c.want) || (len(in.calls) == 1) != (c.want == nil) {
			t.Errorf("%s: AppendTx = %v with the calls %q, want %v", name, err, in.calls, c.want)
		}
	}
}

// The view ends with the activation that provides it, though the provider of audit goes on.
func TestBoundEndsWithItsProvider(t *testing.T) {
	in := &inner{}
	owner, release := trees(t)
	b := audit.Bind(owner, in, handle(t, "acme"))
	release()
	_, export := b.Export(t.Context(), 0, 1)
	for name, err := range map[string]error{"AppendTx": b.AppendTx(tx{h: handle(t, "acme")}, audit.Record{Action: "a"}),
		"Append": b.Append(t.Context(), audit.Record{Action: "a"}), "Export": export} {
		if !errors.Is(err, kernel.ErrInactive) || len(in.calls) != 0 {
			t.Errorf("%s after the release = %v with the calls %q, want ErrInactive", name, err, in.calls)
		}
	}
}
