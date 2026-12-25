// SPDX-License-Identifier: Apache-2.0

package jobstest

import (
	"time"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The Spec stands apart from what it runs, which TestThirdPartyJobsMigrator copies below the package
// of a third-party plugin, where no Spec may stand (ADR-065 decision 5).

// ID is the plugin id.
const ID = "aiops-test/jobs-test"

// Plugin is the test provider. Each activation starts with an empty store.
var Plugin = provider(func() *store { return &store{now: time.Now} })

func provider(open func() *store) kernel.Plugin {
	return kernel.Define(kernel.Plugin{
		ID:       ID,
		Inject:   []kernel.Dep{kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey)},
		Provides: []kernel.AnyKey{jobs.Key},
		Apply:    func(c *kernel.Context, _ any) error { return provide(c, open()) },
	})
}
