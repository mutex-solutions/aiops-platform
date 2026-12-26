// SPDX-License-Identifier: Apache-2.0

// Package durable is the leader of aiops-base that owns durable state (ADR-064 decisions
// 9 and 26 to 28): it provides durable and durablePurge. On the worker role it takes the
// leader lock, applies its own schema, and then makes what the mounted rows declare: roles
// and schemas through migrationSql, and every other namespace kind through the reconciler
// that the provider of the kind declares.
//
// This file holds the row; the leader is in internal/core.
package durable

import (
	"errors"
	"time"

	core "github.com/mutex-solutions/aiops-platform/plugins/durable/internal/core"
	"github.com/mutex-solutions/aiops-platform/plugins/durable/internal/ledger"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Memory is the ledger of the leader, which a test may supply and read, and NamespaceRow
// a row of its table durable_namespace.
type (
	Memory       = core.Memory
	NamespaceRow = core.NamespaceRow
)

// NewMemory returns an empty in-memory durable ledger.
func NewMemory() *Memory { return ledger.NewMemory() }

// OwnCatalog returns the typed operation catalog of the durable plugin's own schema.
func OwnCatalog() sql.Catalog { return core.OwnCatalog() }

// ID is the plugin id.
const ID = core.ID

// LeaderLockKey is the advisory lock key of the durable leader on platformSql.
const LeaderLockKey = core.LeaderLockKey

// Config is the row config of the durable leader.
type Config struct {
	RolePrefix string `json:"rolePrefix" default:"aiops_"`
	// BootWait is how long the start of the row waits for the schemas and namespaces of the
	// rows, which boot counts as not served after that; the leader goes on with them. The
	// load deadline of the launcher has to be longer, and both longer than the migrations of
	// the required rows.
	BootWait time.Duration `json:"bootWait" default:"5s"`
}

// Plugin is the plugin value of the module table. Each binary holds one value.
var Plugin = plugin.Define(pluginSpec(nil))

// The linked plugin is shared across launcher runs. Each activation rebuilds
// its own ledger from the database unless a test supplies one explicitly, and shares
// the operation in flight with the others of its run.
func pluginSpec(m *Memory) plugin.Spec[Config] {
	flights := &core.Flights{}
	return plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{
			kernel.Need(sql.PlatformKey),
			kernel.Need(driver.MigrationKey),
			kernel.Need(launch.ModuleTableKey),
			kernel.Need(launch.ModuleSchemasKey),
			kernel.Need(launch.AvailabilityRecheckKey),
			kernel.Need(launch.ReadyKey),
			kernel.Need(tenants.MintKey),
			kernel.Need(composition.Key),
			kernel.Need(kernel.LoggerKey),
			kernel.Want(metrics.Key), // its series (decision 18)
		},
		Provides: []kernel.AnyKey{sd.Key, sd.PurgeKey},
		Hooks:    []kernel.HookUse{loader.EntryInit.Use(kernel.DefaultStage), reload.Operation.Use(kernel.DefaultStage)},
		Durable:  core.OwnDurable(),
		Validate: func(cfg *Config) error {
			if cfg.RolePrefix == "" {
				cfg.RolePrefix = "aiops_"
			}
			if cfg.BootWait == 0 {
				cfg.BootWait = 5 * time.Second
			}
			if cfg.BootWait < 0 {
				return errors.New("durable: bootWait must be positive")
			}
			return driver.ValidateRolePrefix(cfg.RolePrefix)
		},
		Apply: func(c *kernel.Context, cfg *Config) error {
			if m == nil {
				return core.Apply(c, cfg.RolePrefix, cfg.BootWait, NewMemory(), flights)
			}
			return core.Apply(c, cfg.RolePrefix, cfg.BootWait, m, flights)
		},
	}
}

// NewWithMemory returns the plugin backed by m.
func NewWithMemory(m *Memory) kernel.Plugin {
	if m == nil {
		m = NewMemory()
	}
	return plugin.Define(pluginSpec(m))
}
