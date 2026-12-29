// SPDX-License-Identifier: Apache-2.0

// Package dist is the distribution of the production binaries cmd/aiops and
// cmd/aiopsctl, one module table for both (ADR-061 decision 24): the module table as Go
// values, the signed distribution manifest the binaries embed (distribution.yaml), the
// launcher's limits (limits.yaml) and the shipped bundles and profiles
// (07-c4-plugin-sdk.md:1339, :1355; 08-profiles-roadmap-adrs.md:1233). dist.yaml is
// the builder's input: the module list, the bindings and the required set of the
// release (ADR-060 decision 20); go run ./tools/plugingen --write . generates from it
// the module table, Modules in modules.go, each plugin with its manifest, which the root
// package embeds, with the factory of the table, Remote, and writes distribution.yaml
// from it and from the binary's package graph; make check fails when either differs.
// There is no init() registry: Table builds the table when called, from the list in
// Modules.
//
// This package, like cmd/aiops, must never import a test plugin, a fake or
// sdk/testkit (07-c4-plugin-sdk.md:47, :564). test/dist is the separate
// distribution that links the toy and fault plugins.
package dist

import (
	"embed" // distribution.yaml, limits.yaml, bundles/ and profiles/ are embedded
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/loader"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

//go:embed distribution.yaml
var signed []byte

//go:embed limits.yaml
var limitsYAML []byte

// embedded holds the bundles and the profiles of the release: aiops-core, aiops-cli, from
// S2b aiops-selfhost, from S3 aiops-base, and the profiles dev and cli (ADR-060 decision 27;
// ADR-061 decision 29; ADR-063 decision 39); from S6a self-host-full (ADR-067); from S7 aiops-stack
// (ADR-068 decision 39), and agent-base and agent-host with the agent profile agent-host (ADR-061
// decision 89); from S8a aiops-datasources; and from S8b agent-k8s (ADR-005 decision 5).
//
//go:embed all:bundles all:profiles
var embedded embed.FS

// withheld are the bundles whose plugins are built and that the release does not ship: the external harness,
// until a recording of its upstream shows that every model call goes to the one address that it is given
// (ADR-003 decision 4, point 4). They come into the release with the modules of their rows in dist.yaml, and
// TestTheReleaseWaitsForTheReadingOfTheExternalHarness holds the two together.
var withheld = []string{"aiops-harness-external", "aiops-harness-external-cli"}

// files returns the embedded files, those of the withheld bundles or the others.
func files(held bool) fs.FS {
	out := fstest.MapFS{}
	if err := fs.WalkDir(embedded, ".", func(name string, e fs.DirEntry, err error) error {
		of, in := strings.CutPrefix(name, "bundles/")
		of, _, _ = strings.Cut(of, "/")
		if err != nil || e.IsDir() || (in && slices.Contains(withheld, of)) != held {
			return err
		}
		b, err := embedded.ReadFile(name)
		out[name] = &fstest.MapFile{Data: b, Mode: 0o444}
		return err
	}); err != nil {
		panic(fmt.Errorf("dist: the embedded files: %w", err)) // of the binary itself
	}
	return out
}

var shipped = sync.OnceValue(func() fs.FS { return files(false) })

// Withheld returns the bundles that the release does not ship, for the test distribution.
func Withheld() fs.FS { return files(true) }

// Module is one plugin of the module table: its value and its manifest, plugin.yaml
// (07-c4-plugin-sdk.md:1344).
type Module struct {
	Plugin   kernel.Plugin
	Manifest []byte
	// Bundle is the bundle.yaml of a plugin under contrib/, whose rows Shipped adds, each
	// disabled; nil for every other plugin, whose rows are in a bundle of dist/bundles.
	Bundle []byte
	// Durable is the module's Spec.Durable value (added for launch 0.7; ADR-064
	// decision 3). Its zero value declares nothing.
	Durable launch.Durable
}

// Entry returns the boot.ModuleEntry of the module, read from its manifest with the
// gate's lenient reader (ADR-048 decisions 15 and 18): what it provides, uses and
// listens on, and the volatile paths of its configSchema, so no list of them is
// written by hand (ADR-060 decision 4). Boot takes the module of each entry from the
// signed distribution manifest. Run checks the entry against the plugin.
func (m Module) Entry() (boot.ModuleEntry, error) {
	man, err := boot.ReadManifest("plugin.yaml of "+m.Plugin.ID, m.Manifest, boot.ManifestLenient)
	if err != nil {
		return boot.ModuleEntry{}, err
	}
	e := man.Entry()
	e.Plugin = m.Plugin
	if m.Durable.Entries != nil || m.Durable.Migrations != nil || m.Durable.Catalog != nil || m.Durable.Migrator != nil {
		e.Durable = m.Durable
	} else {
		d, err := plugin.DurableModule(m.Plugin)
		if err != nil {
			return boot.ModuleEntry{}, fmt.Errorf("plugin %s durable: %w", m.Plugin.ID, err)
		}
		e.Durable = d
	}
	return e, nil
}

// Manifest returns dir/plugin.yaml of fsys, or nil, which Entry refuses.
func Manifest(fsys fs.FS, dir string) []byte {
	b, _ := fs.ReadFile(fsys, dir+"/plugin.yaml")
	return b
}

// ModulePath is the path of the repository's root module.
const ModulePath = "github.com/mutex-solutions/aiops-platform"

// Table builds the module table and the registry around it from a list of modules,
// each entry under the id of its manifest, with remote, the factory of the table, as
// Registry.Remote (ADR-044 decision 39). The test distribution calls it with this list
// plus its own.
func Table(remote func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error), mods ...Module) (boot.Registry, error) {
	t := boot.ModuleTable{}
	var errs []error
	for _, m := range mods {
		e, err := m.Entry()
		errs = append(errs, err)
		t[e.ID] = e
	}
	if err := errors.Join(errs...); err != nil {
		return boot.Registry{}, err
	}
	return boot.Registry{
		Modules: t,
		Hooks: map[string]kernel.AnyHook{
			loaderdef.PatchContext.Name(): loaderdef.PatchContext, loaderdef.EntryInit.Name(): loaderdef.EntryInit,
			loaderdef.VolatileUpdate.Name(): loaderdef.VolatileUpdate,
		},
		LoaderConfig: func(rows []loaderdef.EntrySpec, batch boot.BatchFunc, plugins map[string]kernel.Plugin, remote func(id string, report func(string)) (kernel.Plugin, error)) any {
			return loader.Config{Rows: rows, Batch: batch, Plugins: plugins, Remote: remote}
		},
		Remote: remote,
	}, nil
}

// Shipped returns the bundles and profiles of the release, by their paths under the
// home: bundles/<name>/bundle.yaml and profiles/<name>/profile.yaml. Both binaries embed
// them, and a file of the home wins over a shipped one. Given the module table of
// aiops-contrib, it puts the rows of the plugins under contrib/ behind those of two
// bundles, aiops-selfhost and aiops-cli, so that every server profile of a self-host and
// the profile cli hold them, also one that the home has a copy of, and no profile names a
// bundle that aiops lacks (ADR-044, addition of 2026-12-24).
func Shipped(mods ...Module) fs.FS {
	var rows []byte
	for _, m := range mods {
		if len(m.Bundle) > 0 {
			rows = append(append(rows, '\n'), m.Bundle...)
		}
	}
	if rows == nil {
		return shipped()
	}
	return withRows{shipped(), rows}
}

// withRows is the shipped files with rows, the text of layer items, at the end of the two
// bundles that take those of contrib/.
type withRows struct {
	fs.FS
	rows []byte
}

func (w withRows) Open(name string) (fs.File, error) {
	if name != "bundles/aiops-selfhost/bundle.yaml" && name != "bundles/aiops-cli/bundle.yaml" {
		return w.FS.Open(name)
	}
	own, err := fs.ReadFile(w.FS, name)
	if err != nil {
		return nil, err
	}
	return fstest.MapFS{name: {Data: slices.Concat(own, w.rows)}}.Open(name)
}

// Load returns the registry, with the factory of the release's table, the signed
// distribution manifest and the limits of the release distribution.
func Load() (boot.Registry, []byte, boot.Limits, error) {
	lim, err := boot.ParseLimits("limits.yaml", limitsYAML)
	if err != nil {
		return boot.Registry{}, nil, boot.Limits{}, fmt.Errorf("dist: %w", err)
	}
	table := func() (boot.Registry, error) { return Table(Remote(), Modules()...) }
	reg, err := table()
	if err != nil {
		return boot.Registry{}, nil, boot.Limits{}, fmt.Errorf("dist: %w", err)
	}
	reg.NewModules = func() (boot.ModuleTable, error) {
		fresh, err := table()
		return fresh.Modules, err
	}
	return reg, signed, lim, nil
}
