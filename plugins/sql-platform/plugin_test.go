// SPDX-License-Identifier: Apache-2.0

package sqlplatform_test

import (
	"errors"
	"slices"
	"testing"

	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestRowProvidesPlatformAndMigrationKeysAndInjectsTheAllowedKeys(t *testing.T) {
	if in := sqlplatform.Plugin.Inject; len(in) != 2 || in[0].Key().Name() != launch.ModuleTableKey.Name() || in[1].Key().Name() != metrics.Key.Name() {
		t.Errorf("Inject = %v, want moduleTable and metrics", in)
	}
	if len(sqlplatform.Plugin.Provides) != 2 ||
		sqlplatform.Plugin.Provides[0] != kernel.AnyKey(sql.PlatformKey) ||
		sqlplatform.Plugin.Provides[1] != kernel.AnyKey(driver.MigrationKey) {
		t.Fatalf("Provides = %v, want platformSql and migrationSql", sqlplatform.Plugin.Provides)
	}
}

func TestConfigValidationAndSchema(t *testing.T) {
	valid := map[string]any{
		"platformDsn":  "postgres://u:p@localhost:5432/db",
		"migrationDsn": "postgres://m:p@localhost:5432/db",
		"roleAdminDsn": "postgres://a:p@localhost:5432/db",
		"rolePrefix":   "sitea_",
	}
	if _, err := sqlplatform.Plugin.Decode(valid); err != nil {
		t.Fatalf("Decode(valid) = %v", err)
	}
	for _, tc := range []map[string]any{
		{},
		{"platformDsn": "postgres://u:p@localhost:5432/db", "migrationDsn": "postgres://m:p@localhost:5432/db", "rolePrefix": "sitea_"},
		{"platformDsn": "postgres://u:p@localhost:5432/db", "migrationDsn": "postgres://m:p@localhost:5432/db", "roleAdminDsn": "postgres://a:p@localhost:5432/db"},
		{"platformDsn": "bad", "migrationDsn": "postgres://m:p@localhost:5432/db", "roleAdminDsn": "postgres://a:p@localhost:5432/db", "rolePrefix": "sitea_"},
		{"platformDsn": "postgres://u:p@localhost:5432/db", "migrationDsn": "postgres://m:p@localhost:5432/db", "roleAdminDsn": "postgres://a:p@localhost:5432/db", "rolePrefix": "Bad!"},
		{"platformDsn": "postgres://u:p@localhost:5432/db", "migrationDsn": "postgres://m:p@localhost:5432/db", "roleAdminDsn": "postgres://a:p@localhost:5432/db", "rolePrefix": "sitea_", "extra": true},
	} {
		if _, err := sqlplatform.Plugin.Decode(tc); err == nil {
			t.Errorf("Decode(%v) accepted invalid config", tc)
		}
	}
	g, err := plugin.Generate(sqlplatform.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	props, _ := g.ConfigSchema["properties"].(map[string]any)
	var got []string
	for k := range props {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{"migrationDsn", "platformDsn", "roleAdminDsn", "rolePrefix"}
	if !slices.Equal(got, want) {
		t.Errorf("configSchema properties = %v, want %v", got, want)
	}
}

func TestViewsRefuseWithErrInactiveAfterRelease(t *testing.T) {
	root := kerneltest.New(t)
	_, launchPlugin := launchfake.New()
	kerneltest.Mount(root, launchPlugin)
	pf := root.Plugin(sqlplatform.Plugin, map[string]any{
		"platformDsn":  "postgres://u:p@localhost:5432/db",
		"migrationDsn": "postgres://m:p@localhost:5432/db",
		"roleAdminDsn": "postgres://a:p@localhost:5432/db",
		"rolePrefix":   "sitea_",
	})
	if err := pf.Await(t.Context()); err != nil {
		t.Fatalf("provider: %v", err)
	}
	var platform sql.Platform
	var migration driver.MigrationSQL
	consumer := kernel.Define(kernel.Plugin{
		ID:     "test/platform-consumer",
		Inject: []kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(driver.MigrationKey)},
		Apply: func(c *kernel.Context, _ any) error {
			platform, migration = sql.PlatformKey.Of(c), driver.MigrationKey.Of(c)
			return nil
		},
	})
	cf := root.Plugin(consumer, nil)
	if err := cf.Await(t.Context()); err != nil {
		t.Fatalf("consumer: %v", err)
	}
	if err := pf.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = pf.Await(t.Context())
	_ = root.Settle(t.Context())
	ctx := t.Context()
	for name, run := range map[string]func() error{
		"InTx":        func() error { return platform.InTx(ctx, func(sql.Tx) error { return nil }) },
		"PlatformTx":  func() error { return platform.PlatformTx(ctx, func(sql.Tx) error { return nil }) },
		"Lock":        func() error { _, err := platform.Lock(ctx, 1); return err },
		"RoleTx":      func() error { return migration.RoleTx(ctx, nil) },
		"MigrationTx": func() error { return migration.MigrationTx(ctx, "durable", nil) },
	} {
		if err := run(); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s after release = %v, want ErrInactive", name, err)
		}
	}
}
