// SPDX-License-Identifier: Apache-2.0

// Package contrib is the distribution of the server binary cmd/aiops-contrib: the release
// distribution of package dist with a wider module table, which adds the in-process
// plugins under contrib/ that dist/contrib.yaml lists (08-profiles-roadmap-adrs.md section
// 1.5), and the signed distribution manifest that the binary embeds. go run
// ./tools/plugingen --write . generates the table, Modules in modules.go, and writes
// distribution.yaml from the package graph of the binary; make check fails when either
// differs. The limits and the shipped bundles and profiles are the release's, with the rows
// of each contrib plugin, all disabled (Shipped), so none runs until an operator enables one.
package contrib

import (
	_ "embed" // distribution.yaml is embedded
	"fmt"
	"io/fs"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
)

//go:embed distribution.yaml
var signed []byte

// Shipped returns the bundles and profiles of the release with the rows of the plugins under
// contrib/, each disabled (dist.Shipped).
func Shipped() fs.FS { return dist.Shipped(Modules()...) }

// Load returns the registry of Modules with the factory of the release's table, the signed
// distribution manifest of aiops-contrib and the limits of the release.
func Load() (boot.Registry, []byte, boot.Limits, error) {
	_, _, lim, err := dist.Load()
	if err != nil {
		return boot.Registry{}, nil, boot.Limits{}, err
	}
	table := func() (boot.Registry, error) { return dist.Table(dist.Remote(), Modules()...) }
	reg, err := table()
	if err != nil {
		return boot.Registry{}, nil, boot.Limits{}, fmt.Errorf("dist/contrib: %w", err)
	}
	reg.NewModules = func() (boot.ModuleTable, error) {
		fresh, err := table()
		return fresh.Modules, err
	}
	return reg, signed, lim, nil
}
