// SPDX-License-Identifier: Apache-2.0

// Package manager is the provider of pluginManager (03-c3-kernel.md section 2.1;
// 08-profiles-roadmap-adrs.md section 1.5; ADR-067 decisions 1 to 8 and 12). It has the operations
// library work on the files of the home of this process, on the profile that this process runs, and
// hands the library what that takes in a server: the reload queue, to which it submits, the
// dialer, through which alone it pulls, and durablePurge. No registry credential is among it.
//
// Every call needs a caller with platform.plugins. A change ends with its request until it has an id,
// which a purge never gets, and goes on without it from then on, as a purge does. It has one row on the
// audit chain of the platform and, once it completed, one plugin-manager/changed
// (internal/core/journal.go). A purge needs an approval too, whose one use is a lease of limiter
// (internal/core/purge.go). The rules on what may be disabled or removed are those of the definition of
// operations, which aiopsctl keeps too.
//
// Site, a read, says what the site added and whom it trusts, with no value of a config in it (ADR-073
// decision 23).
//
// Where no operations is composed the row is PENDING, and says so. With no dialer it takes the
// artifact alone that aiopsctl left under incoming/ of the home.
package manager

import (
	"github.com/mutex-solutions/aiops-platform/plugins/plugin-manager/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/plugin-manager"

// Config is the row config, which has none.
type Config struct{}

// New returns the row. Its activations share one journal, so that an operation that restarts the
// row, by the generation that it submits, has its row on the chain all the same.
func New() kernel.Plugin {
	j := core.NewJournal()
	return plugin.Define(plugin.Spec[Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(operations.Key), kernel.Need(reload.Key), kernel.Need(plugininventory.Key), kernel.Need(pluginindex.Key),
			kernel.Need(composition.Key), kernel.Need(tenants.AuthzKey), kernel.Need(audit.Key), kernel.Need(sql.PlatformKey), kernel.Need(launch.CmdlineKey), kernel.Need(kernel.LoggerKey), kernel.Want(limiter.Key)},
		Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply:    func(c *kernel.Context, _ *Config) error { return core.Apply(c, j) },
	})
}
