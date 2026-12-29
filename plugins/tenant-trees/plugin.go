// SPDX-License-Identifier: Apache-2.0

// Package tenanttrees is the row tenant-trees of aiops-base, which every role runs
// (03-c3-kernel.md section 3; 00-decisions.md section 5.1; ADR-065 decisions 4, 5 and 6). It
// mounts one copy of each row of tenant scope in the tree of each tenant of the directory, where
// it provides the seven bound keys, and says with tenantTrees whether the tree of a tenant is
// mounted. Until S4b every tree is mounted ahead.
//
// This file holds the row; the trees are in internal/trees.
package tenanttrees

import (
	"slices"

	"github.com/mutex-solutions/aiops-platform/plugins/tenant-trees/internal/trees"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/tenant-trees"

// Config is the row config, which has no key. part is set on what the row mounts of itself in
// the tree of a tenant, which no row config can say.
type Config struct{ part trees.Part }

// New returns the row. Its activations share what they need to follow a reload operation that
// restarts the row, so each boot needs its own value.
//
// Only the entry of this row may provide a bound key, and a fiber provides a key only in the
// realm that it was mounted in. So the row mounts its own value in each tree: one fiber gives
// the seven keys a realm, and what it mounts there provides them (ADR-065 decision 4).
//
// It needs no process key but tenants and sidecars: each copy needs those below the bound keys
// that it takes, and a view is made of the one that the copy has (trees.wanted).
func New() kernel.Plugin {
	var self kernel.Plugin
	m := &trees.Memory{}
	as := func(p trees.Part, needs ...kernel.Dep) kernel.Plugin {
		out := self // the same entry
		for _, d := range needs {
			out.Inject = append(slices.DeleteFunc(slices.Clone(out.Inject), func(o kernel.Dep) bool { return o.Key().Name() == d.Key().Name() }), d)
		}
		out.Decode = func(any) (any, error) { return &Config{part: p}, nil }
		return out
	}
	self = plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(loader.Key), kernel.Need(reload.Key), kernel.Need(tenants.MintKey), kernel.Need(tenants.RootsKey),
			kernel.Need(tenants.Key), kernel.Need(composition.Key), kernel.Need(launch.CatalogKey), kernel.Need(kernel.LoggerKey), kernel.Want(sidecars.Key), kernel.Want(metrics.Key)},
		Provides: []kernel.AnyKey{def.Key, sql.Bound, kv.Bound, blob.Bound, secrets.Bound, audit.Bound, sidecars.Bound, tenants.Bound},
		Hooks: []kernel.HookUse{loader.PatchContext.Use(kernel.DefaultStage), reload.Operation.Use(kernel.DefaultStage),
			lifecycle.Create.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, cfg *Config) error {
			if cfg.part != nil {
				return cfg.part(c)
			}
			return trees.Apply(c, m, as)
		},
	})
	return self
}
