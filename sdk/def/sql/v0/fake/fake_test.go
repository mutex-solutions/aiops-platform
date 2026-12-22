// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func mountFake(t *testing.T, version int) (*fake.Fake, sql.DB, sql.Platform, *kernel.Context) {
	t.Helper()
	f, p := fake.NewWith(version)
	var db sql.DB
	var pl sql.Platform
	var c *kernel.Context
	consumer := kernel.Define(kernel.Plugin{
		ID:     "t/sql-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey)},
		Apply: func(cc *kernel.Context, _ any) error {
			c, db, pl = cc, sql.Key.Of(cc), sql.PlatformKey.Of(cc)
			return nil
		},
	})
	root := kerneltest.New(t)
	kerneltest.Mount(root, p, consumer)
	return f, db, pl, c
}

func TestFakeRunsCallbacksAndReportsItsVersion(t *testing.T) {
	f, db, _, _ := mountFake(t, 3)
	if got, err := db.SchemaVersion(context.Background()); err != nil || got != 3 || f.Version != 3 {
		t.Fatalf("SchemaVersion = %d, %v; fake version %d", got, err, f.Version)
	}
	var order []string
	err := db.InTx(context.Background(), func(tx sql.Tx) error {
		tx.AfterCommit(func() { order = append(order, "a") })
		tx.OnRollback(func() { order = append(order, "r1") })
		tx.AfterCommit(func() { order = append(order, "b") })
		tx.OnRollback(func() { order = append(order, "r2") })
		return nil
	})
	if err != nil || !slices.Equal(order, []string{"a", "b"}) {
		t.Fatalf("commit: err %v, order %v", err, order)
	}
	order = nil
	sentinel := errors.New("rollback")
	err = db.InTx(context.Background(), func(tx sql.Tx) error {
		tx.AfterCommit(func() { order = append(order, "a") })
		tx.OnRollback(func() { order = append(order, "r1") })
		tx.OnRollback(func() { order = append(order, "r2") })
		return sentinel
	})
	if !errors.Is(err, sentinel) || !slices.Equal(order, []string{"r2", "r1"}) {
		t.Fatalf("rollback: err %v, order %v", err, order)
	}
}

func TestFakePanicRollsBack(t *testing.T) {
	_, db, _, _ := mountFake(t, 1)
	rolledBack := false
	func() {
		defer func() { _ = recover() }()
		_ = db.InTx(context.Background(), func(tx sql.Tx) error {
			tx.OnRollback(func() { rolledBack = true })
			panic("boom")
		})
	}()
	if !rolledBack {
		t.Error("a panic in InTx did not run OnRollback")
	}
}

func TestFakeRefusesStaleLease(t *testing.T) {
	_, _, pl, _ := mountFake(t, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l, err := pl.Lock(ctx, 19)
	if err != nil {
		t.Fatal(err)
	}
	guarded := driver.WithLease(t.Context(), l)
	var reverted bool
	err = pl.InTx(guarded, func(tx sql.Tx) error { tx.OnRollback(func() { reverted = true }); cancel(); return nil })
	if !errors.Is(err, kernel.ErrInactive) || !reverted {
		t.Fatalf("lost lease: %v rollback=%t", err, reverted)
	}
	other, err := pl.Lock(t.Context(), 19)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release(t.Context())
	if err := pl.PlatformTx(guarded, func(sql.Tx) error { t.Fatal("ran stale callback"); return nil }); !errors.Is(err, kernel.ErrInactive) {
		t.Fatal(err)
	}
}

func TestFakeLockIsExclusiveAndReleaseFreesIt(t *testing.T) {
	_, _, pl, _ := mountFake(t, 1)
	ctx := context.Background()
	lease, err := pl.Lock(ctx, 9)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pl.Lock(ctx, 9); !errors.Is(err, sql.ErrLocked) {
		t.Fatalf("second Lock = %v, want ErrLocked", err)
	}
	if err := lease.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pl.Lock(ctx, 9); err != nil {
		t.Fatalf("Lock after release = %v", err)
	}
}

func TestFakeTransactionsRecordTheTenantHandle(t *testing.T) {
	_, db, pl, _ := mountFake(t, 1)
	ctx := tenantsfake.As(context.Background(), "acme")
	want, ok := tenants.FromContext(ctx)
	if !ok || want.Tenant() != "acme" {
		t.Fatalf("FromContext(As(acme)) = %q, %v; want acme, true", want.Tenant(), ok)
	}
	var got tenants.Handle
	if err := db.InTx(ctx, func(tx sql.Tx) error {
		got = tx.Tenant()
		return nil
	}); err != nil {
		t.Fatalf("InTx = %v", err)
	}
	if got != want {
		t.Fatalf("db.InTx tx.Tenant() = %q, want %q", got.Tenant(), want.Tenant())
	}
	got = want
	if err := db.InTx(context.Background(), func(tx sql.Tx) error {
		got = tx.Tenant()
		return nil
	}); err != nil {
		t.Fatalf("InTx without a handle = %v", err)
	}
	if got != (tenants.Handle{}) {
		t.Fatalf("db.InTx without a handle tx.Tenant() = %q, want the zero handle", got.Tenant())
	}
	for _, tc := range []struct {
		name string
		run  func(context.Context, func(sql.Tx) error) error
	}{
		{"platform InTx", pl.InTx},
		{"PlatformTx", pl.PlatformTx},
	} {
		got = want
		if err := tc.run(ctx, func(tx sql.Tx) error {
			got = tx.Tenant()
			return nil
		}); err != nil {
			t.Fatalf("%s = %v", tc.name, err)
		}
		if got != (tenants.Handle{}) {
			t.Errorf("%s under a handle tx.Tenant() = %q, want the zero handle", tc.name, got.Tenant())
		}
	}
}

func TestFakeScriptedExecutorDrivesExec(t *testing.T) {
	f, db, _, _ := mountFake(t, 1)
	type inRow struct {
		ID string `sql:"id"`
	}
	type outRow struct {
		ID string `sql:"id"`
	}
	op := sql.Get[inRow, outRow]("get_row", "rows", []string{"id"})
	var sawTenant tenants.Handle
	f.SetExec(func(ctx context.Context, tx sql.Tx, desc sql.Descriptor, inVal any) (any, error) {
		if desc.Name != "get_row" || inVal.(inRow).ID != "a" {
			t.Errorf("script saw %q %#v", desc.Name, inVal)
		}
		sawTenant = tx.Tenant()
		if ctx.Value("fail") != nil {
			return nil, sql.ErrNotFound
		}
		return outRow{ID: "a"}, nil
	})
	ctx := tenantsfake.As(context.Background(), "acme")
	if err := db.InTx(ctx, func(tx sql.Tx) error {
		got, err := sql.Exec(context.Background(), tx, op, inRow{ID: "a"})
		if err != nil || got.ID != "a" {
			return errors.New("bad result")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if sawTenant.Tenant() != "acme" {
		t.Errorf("tenant = %q, want acme", sawTenant.Tenant())
	}
	if err := db.InTx(context.Background(), func(tx sql.Tx) error {
		_, err := sql.Exec(context.WithValue(context.Background(), "fail", true), tx, op, inRow{ID: "a"})
		if !errors.Is(err, sql.ErrNotFound) {
			t.Errorf("scripted error = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
