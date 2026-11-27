// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ContributionSet is what the code behind a FromManifest value can carry for a
// manifest, as Go values: a manifest names keys and hooks, and a kernel.Plugin holds
// them. It is the contribution set of a remote plugin (08-profiles-roadmap-adrs.md:391)
// as far as that code serves it, and FromManifest takes nothing of a manifest that is
// outside it.
type ContributionSet struct {
	// Registries are the registry keys of the definitions marked contrib.
	Registries []kernel.AnyKey
	// Callbacks are the keys of the definitions marked callback, each as kernel.Need
	// and as kernel.Want: a uses entry takes the one that its "as" names.
	Callbacks []kernel.Dep
	// Hooks are the hooks marked remote, one HookUse per stage.
	Hooks []kernel.HookUse
}

// ManifestConfig is the config of a row of a FromManifest value, which its apply
// receives: the parsed config tree of the row, valid under the configSchema of the
// manifest. A commit in place hands the committed tree to the running activation
// (ADR-034 decision 21), so Tree follows the commits and Changed wakes a reader.
type ManifestConfig struct{}

// Tree returns the tree committed last, or the one the activation was applied with,
// each reference resolved as Apply receives it. A commit and every reader share it, so
// a reader must not modify it. The zero ManifestConfig holds none.
func (c *ManifestConfig) Tree() any { return nil }

// Changed returns a channel that holds a value after a commit in place, until one
// reader takes it: a wake for the goroutine that forwards Tree, not a count of the
// commits. A commit never waits for a reader.
func (c *ManifestConfig) Changed() <-chan struct{} { return nil }

// FromManifest returns the kernel.Plugin of a remote plugin's manifest: a copy of
// defined, the value that has the entry of the plugin whose code runs the manifest,
// under the id of m and with the declarations of m beside its own (ADR-063 decisions
// 10, 41 and 49; ADR-034 decision 21). It is declared here with its acceptance tests,
// which are marked as expected to fail (ADR-063 decision 29), and builds nothing yet.
func FromManifest(defined kernel.Plugin, m Manifest, set ContributionSet, apply func(*kernel.Context, Manifest, *ManifestConfig) error) (kernel.Plugin, error) {
	return kernel.Plugin{}, errors.New("plugin.FromManifest is not built")
}
