// SPDX-License-Identifier: Apache-2.0

// Command plugingen runs internal/plugingen in this repository: the manifest parity
// check of CI (ADR-060 decisions 11 and 36), and with -write the generator. Each
// argument is a directory searched for plugin.yaml files, outside testdata and
// hidden directories; each directory that holds one is a Go plugin. An argument that
// holds dist/dist.yaml is the repository root: the release module table dist/modules.go,
// generated from the modules dist.yaml lists, with the factory of the table (table), that
// of aiops-contrib, dist/contrib/modules.go, from dist/contrib.yaml (contribTable), and
// the signed distribution manifest of each binary built in it (distributions), which the
// builder writes from its build (builder.Distribution), are checked, or written, too, and
// the release's serves names no definition outside sdk/def (servesOnlySDK).
//
//	go run ./tools/plugingen .                        # parity of every plugin and manifest
//	go run ./tools/plugingen --write plugins/clock     # write one plugin's files
//
// aiopsctl plugin check --write runs the same package for an author.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

const modPath = "github.com/mutex-solutions/aiops-platform"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "plugingen:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("plugingen", flag.ContinueOnError)
	write := flags.Bool("write", false, "write each plugin's generated half and generated tests")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return errors.New("usage: plugingen [--write] <dir>...")
	}
	dirs, err := pluginDirs(flags.Args())
	errs := []error{err}
	for _, d := range dirs {
		if *write {
			errs = append(errs, plugingen.Write(d))
		} else {
			errs = append(errs, plugingen.Check(d))
		}
	}
	n := 0
	for _, root := range flags.Args() {
		if input, err := os.ReadFile(filepath.Join(root, "dist", "dist.yaml")); err == nil {
			src, err := table(root, input)
			if err == nil {
				err = parity(filepath.Join(root, "dist", "modules.go"), src, *write)
			}
			errs = append(errs, err)
			contrib, err := os.ReadFile(filepath.Join(root, "dist", "contrib.yaml"))
			if err == nil {
				src, err = contribTable(root, contrib)
			}
			if err == nil {
				err = parity(filepath.Join(root, "dist", "contrib", "modules.go"), src, *write)
			}
			errs = append(errs, err)
			var aiops []byte // the manifest of aiops, which that of aiops-contrib extends
			g := builder.Go{Dir: root, Suites: builder.Ran{}}
			for _, d := range distributions() {
				n++
				want, err := distribution(g, d[0], d[1], aiops, *write)
				if errs = append(errs, err); d[1] == "dist" {
					aiops = want
				}
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "plugingen: %d plugins and %d distribution manifests, each as plugingen writes it\n", len(dirs), n)
	return nil
}

// distributions are the binaries built inside the repository, each main package with
// the directory of the builder's input dist.yaml and of the signed distribution
// manifest it embeds (ADR-060 decisions 20 and 28). aiops-contrib follows aiops, whose
// input and manifest its own extends.
func distributions() [][2]string {
	return [][2]string{{"./cmd/aiops", "dist"}, {"./cmd/aiops-contrib", "dist/contrib"}, {"./test/dist/cmd/aiops-test", "test/dist"}}
}

// distribution checks, or writes, dir/distribution.yaml, the manifest of main, and returns
// what the builder writes. That of aiops-contrib is written on aiops, the manifest of the
// release. g is the go of the repository at its Dir.
func distribution(g builder.Go, main, dir string, aiops []byte, write bool) ([]byte, error) {
	var want []byte
	var err error
	root := g.Dir
	if dir == "dist/contrib" {
		var input, contrib []byte
		input, err = os.ReadFile(filepath.Join(root, "dist", "dist.yaml"))
		if err == nil {
			contrib, err = os.ReadFile(filepath.Join(root, "dist", "contrib.yaml"))
		}
		if err == nil {
			want, err = builder.ContribDistribution(context.Background(), g, main, input, contrib, aiops)
		}
	} else {
		var input []byte
		input, err = os.ReadFile(filepath.Join(root, dir, "dist.yaml"))
		if err == nil {
			want, err = builder.Distribution(context.Background(), g, main, input)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", main, err)
	}
	if dir != "test/dist" { // a release
		if err := servesOnlySDK(root, want); err != nil {
			return want, err
		}
	}
	return want, parity(filepath.Join(root, dir, "distribution.yaml"), want, write)
}

// parity writes file with want, or fails when it differs from want.
func parity(file string, want []byte, write bool) error {
	if write {
		return os.WriteFile(file, want, 0o644)
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want) {
		return fmt.Errorf("%s differs from what plugingen writes; run go run ./tools/plugingen --write . (%v)", file, err)
	}
	return nil
}

// table returns dist/modules.go, the release module table generated from the modules
// that the release input lists (ADR-060 decision 20): one dist.Module per package, its
// value by what the package declares, var Plugin or func New(), and its manifest from the
// root package, which embeds the plugin.yaml of each; and the factory of the table,
// Proxy of the package that declares aiops/remote, or nil (ADR-044 decision 39). Every
// package that the input lists is of the root module, a release module.
func table(root string, input []byte) ([]byte, error) {
	d, err := boot.ParseDist("dist.yaml", input)
	if err != nil {
		return nil, err
	}
	factory := "nil"
	var imports, entries strings.Builder
	for i, pkg := range d.Modules {
		rel, ok := strings.CutPrefix(pkg, modPath+"/")
		accessor, proxy, man, err := declared(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		if man == nil || accessor == "" || !ok {
			return nil, fmt.Errorf("dist.yaml lists %[1]s, and %[1]s declares no plugin of the root module: a plugin.yaml beside var Plugin or func New()", pkg)
		}
		if m, _ := boot.ReadManifest(pkg+"/plugin.yaml", man, boot.ManifestLenient); m.ID == boot.RemoteID {
			if !proxy {
				return nil, fmt.Errorf("%s declares %s and no func Proxy, the factory of the module table (ADR-044 decision 39)", pkg, boot.RemoteID)
			}
			factory = fmt.Sprintf("p%d.Proxy", i)
		}
		fmt.Fprintf(&imports, "\tp%d %q\n", i, pkg)
		fmt.Fprintf(&entries, "\t\t{Plugin: p%d.%s, Manifest: Manifest(aiops.Manifests, %q)},\n", i, accessor, rel)
	}
	return format.Source(fmt.Appendf(nil, `// Code generated by go run ./tools/plugingen --write . from dist.yaml. DO NOT EDIT.

package dist

import (
	aiops %q
	launch "%s/sdk/def/launch/v0"
	"%s/sdk/kernel"
%s)

// Modules is the module table of the release, generated from the modules that dist.yaml
// lists (ADR-060 decision 20): one Module per plugin, with the manifest beside its package,
// which the root package embeds.
func Modules() []Module {
	return []Module{
%s	}
}

// Remote is the factory of the module table, which turns the kept plugin.yaml of a locked
// remote plugin into its plugin value: Proxy of the package that declares aiops/remote, or
// nil for a table that holds none (ADR-044 decision 39).
func Remote() func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {
	return %s
}
`, modPath, modPath, modPath, imports.String(), entries.String(), factory))
}

// declared reads the package in dir as an entry of a module table: how it declares its
// plugin, "" for a package that declares none, whether it declares func Proxy, and its
// plugin.yaml, nil for none.
func declared(dir string) (accessor string, proxy bool, manifest []byte, err error) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			return "", false, nil, err
		}
		accessor, proxy = plugingen.Accessor(accessor, file), proxy || plugingen.Factory(file)
	}
	manifest, _ = os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	return accessor, proxy, manifest, nil
}

// contribTable returns dist/contrib/modules.go, the module table of aiops-contrib
// generated from the contrib input: the release's table, then the plugin of each Go module
// of contrib/ that the input lists, in its order. The manifest of each and its rows are text
// of the table, since go:embed reads no file of another module.
func contribTable(root string, contrib []byte) ([]byte, error) {
	mods, err := builder.ReadContrib(contrib)
	if err != nil {
		return nil, err
	}
	var imports, entries strings.Builder
	for i, mod := range mods {
		rel := strings.TrimPrefix(mod, modPath+"/")
		dir := filepath.Join(root, filepath.FromSlash(rel))
		accessor, _, man, err := declared(dir)
		if err != nil {
			return nil, err
		}
		if man == nil || accessor == "" {
			return nil, fmt.Errorf("contrib.yaml lists %[1]s, and %[1]s declares no plugin: a plugin.yaml beside var Plugin or func New()", mod)
		}
		if gomod, _ := os.ReadFile(filepath.Join(dir, "go.mod")); !strings.Contains("\n"+string(gomod), "\nmodule "+mod+"\n") {
			return nil, fmt.Errorf("contrib.yaml lists %s, and %s/go.mod names no such module", mod, rel)
		}
		if m, _ := boot.ReadManifest(mod+"/plugin.yaml", man, boot.ManifestLenient); m.ID != rel {
			return nil, fmt.Errorf("%s declares the id %s: the id of a contrib module is %s", mod, m.ID, rel)
		}
		rows, _ := os.ReadFile(filepath.Join(dir, "bundle.yaml"))
		if err := builder.ContribRows(rel, rows); err != nil {
			return nil, err
		}
		fmt.Fprintf(&imports, "\tp%d %q\n", i, mod)
		fmt.Fprintf(&entries, "\t\tdist.Module{Plugin: p%d.%s, Manifest: []byte(%q), Bundle: []byte(%q)},\n", i, accessor, man, rows)
	}
	table := "dist.Modules()"
	if len(mods) > 0 {
		table = "append(dist.Modules(),\n" + entries.String() + "\t)"
	}
	return format.Source(fmt.Appendf(nil, `// Code generated by go run ./tools/plugingen --write . from contrib.yaml. DO NOT EDIT.

package contrib

import (
	"%s/dist"
%s)

// Modules is the module table of aiops-contrib, generated from contrib.yaml: the table of
// the release that it extends, then the plugin of each Go module of contrib/ that it lists,
// with its plugin.yaml and its bundle.yaml.
func Modules() []dist.Module {
	return %s
}
`, modPath, imports.String(), table))
}

// servesOnlySDK fails when the signed manifest of a release links a package of the
// repository at root that holds a definition.yaml outside sdk/def, which its serves
// names: the test definitions are fixtures of the launcher's tests, at suite revision
// 0 (ADR-060 decisions 28 and 55).
func servesOnlySDK(root string, manifest []byte) error {
	d, err := boot.ReadDistribution("distribution.yaml", manifest)
	if err != nil {
		return err
	}
	var out []string
	for _, p := range d.Packages {
		rel, ok := strings.CutPrefix(p, modPath+"/")
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel), "definition.yaml")); ok && !strings.HasPrefix(rel, "sdk/def/") && err == nil {
			out = append(out, p)
		}
	}
	if len(out) > 0 {
		return fmt.Errorf("the release serves definitions outside sdk/def: %s (ADR-060 decision 28)", strings.Join(out, ", "))
	}
	return nil
}

// pluginDirs returns each directory under roots that holds a plugin.yaml. A directory
// that holds a plugin.toml is a plugin of another language: its plugin.yaml is written by
// aiops-sdk manifest from plugin.toml and the decorators, not from a Go value, so the
// directory and what it holds are skipped (ADR-048 decision 26; G4-D46). A connector pack has
// no code, which its manifest says with runtimes: [], and is left too: plugin check writes
// its generated half from its rows (07-c4-plugin-sdk.md section 8.4).
func pluginDirs(roots []string) ([]string, error) {
	var dirs []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && p != root && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")):
				return filepath.SkipDir
			case !d.IsDir() && d.Name() == "plugin.toml":
				return filepath.SkipDir
			case !d.IsDir() && d.Name() == "plugin.yaml":
				src, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				m := struct{ Runtimes []string }{}
				if yaml.Unmarshal(src, &m) != nil || m.Runtimes == nil || len(m.Runtimes) > 0 { // what does not parse is reported with its directory
					dirs = append(dirs, filepath.Dir(p))
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return dirs, nil
}
