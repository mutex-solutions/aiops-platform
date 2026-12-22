// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestFakeProvidesAllFourKeys(t *testing.T) {
	_, p := fake.NewWith(1)
	if len(p.Provides) != 4 {
		t.Fatalf("Provides = %v, want four keys", p.Provides)
	}
	var db sql.DB
	var drv driver.Driver
	var mig driver.MigrationSQL
	consumer := kernel.Define(kernel.Plugin{
		ID: "t/four-consumer",
		Inject: []kernel.Dep{
			kernel.Need(sql.Key), kernel.Need(sql.PlatformKey),
			kernel.Need(driver.DriverKey), kernel.Need(driver.MigrationKey),
		},
		Apply: func(c *kernel.Context, _ any) error {
			db, drv, mig = sql.Key.Of(c), driver.DriverKey.Of(c), driver.MigrationKey.Of(c)
			return nil
		},
	})
	root := kerneltest.New(t)
	kerneltest.Mount(root, p, consumer)
	if db == nil || drv == nil || mig == nil {
		t.Fatal("a key resolved to nil")
	}
	var saw bool
	if err := drv.InTx(context.Background(), func(tx sql.Tx) error {
		saw = true
		if err := drv.As(tx, func(context.Context) error { return nil }); err != nil {
			t.Errorf("As = %v", err)
		}
		if drv.Pgx(tx) != nil {
			t.Error("Pgx of the in-memory fake is not nil")
		}
		return nil
	}); err != nil || !saw {
		t.Fatalf("driver InTx = %v, ran %v", err, saw)
	}
	if err := drv.Maintain(context.Background(), func(sql.Tx) error { return nil }); err != nil {
		t.Errorf("Maintain = %v", err)
	}
	if _, err := drv.Pool(context.Background()); err == nil {
		t.Error("Pool succeeded without an engine")
	}
	if err := mig.RoleTx(context.Background(), func(pgx.Tx) error { return nil }); err != nil {
		t.Errorf("RoleTx = %v", err)
	}
}
