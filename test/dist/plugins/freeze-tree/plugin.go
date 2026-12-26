// SPDX-License-Identifier: Apache-2.0

// Package freezetree is aiops-test/freeze-toy at tenant scope: each tenant has a copy in its tree. A
// plugin is of one scope, which its manifest says, so the copy has an id of its own.
package freezetree

import (
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	freezetoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/freeze-toy"
)

// ID is the plugin id.
const ID = "aiops-test/freeze-tree"

// Plugin is the freeze of one tenant.
var Plugin = plugin.Define(plugin.Spec[freezetoy.Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(kernel.LoggerKey)},
	Hooks:    freezetoy.Hooks(),
	Validate: freezetoy.Validate,
	Apply:    freezetoy.Apply,
})
