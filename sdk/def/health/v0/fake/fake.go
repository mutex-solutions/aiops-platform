// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the health definition: a table that a test reads
// with Read (07-c4-plugin-sdk.md §8.2). It imports the standard library, sdk/kernel and
// sdk/def only.
package fake

import (
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the probes of the callers.
type Fake struct{ health.Table }

// New returns the fake and the plugin that provides health.Key. It takes no argument, so the
// generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/health-fake",
		Provides: []kernel.AnyKey{health.Key},
		Apply:    func(c *kernel.Context, _ any) error { return health.Key.Provide(c, f.Serve(c)) },
	})
}
