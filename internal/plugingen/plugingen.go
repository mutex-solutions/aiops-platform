// SPDX-License-Identifier: Apache-2.0

// Package plugingen writes the generated half of a Go plugin's plugin.yaml and the
// two tests beside it (07-c4-plugin-sdk.md:42, :1432; ADR-060 decisions 11 and 12).
// It is a package of the root module that aiopsctl compiles in and runs as
// aiopsctl plugin check --write, so an author runs it with no checkout; in this
// repository tools/plugingen runs it and the parity check of CI.
//
// It reads the Spec without a kernel change, without an init registry and without
// running Apply: a driver program, written into a go build overlay and never onto
// disk, imports the plugin package and prints what plugin.Generate reads from its
// value. The package declares the value as var Plugin, or, where a binary makes one
// value of a plugin that holds memory of its own, as func New() kernel.Plugin.
// requires.definitions comes from the definition.yaml of each definition in the
// plugin's package graph (ADR-060 decision 9).
//
// It reads plugin.yaml with boot's reader in the strict mode, the reading of plugin
// check, plugin check --write and the parity check: one reader, not a second copy
// (ADR-048 decision 15).
package plugingen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

const modPath = "github.com/mutex-solutions/aiops-platform"

// target is the plugin package plugingen reads.
type target struct {
	Dir, ImportPath, Name string
	Module                string // the path of the module that holds the package
	Accessor              string // "Plugin" or "New()"
	ID                    string
}

// Result is what plugingen writes for one plugin directory.
type Result struct {
	Generated plugin.Generated
	Manifest  []byte            // plugin.yaml with its generated half rewritten
	Files     map[string][]byte // the generated tests by file name
}

// Generate reads the plugin package in dir and returns its plugin.yaml with the
// generated half rewritten and the generated tests. dir holds the hand-written half
// in plugin.yaml, whose runtimes say which field of requires names what the plugin
// speaks: pluginApi exactly when they hold inproc, and remoteProtocol exactly when they
// hold remote, the majors that Majors of the root package of sdk/remote gives in the
// plugin's own build list (ADR-048 decisions 12 and 37).
func Generate(dir string) (Result, error) {
	src, srcErr := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	hand := struct{ Runtimes []string }{[]string{"inproc"}} // until the hand-written half is written
	if srcErr == nil {
		if err := yaml.Unmarshal(src, &hand); err != nil {
			return Result{}, fmt.Errorf("%s/plugin.yaml: %w", dir, err)
		}
	}
	remote := slices.Contains(hand.Runtimes, "remote")
	t, err := readTarget(dir)
	if err == nil && remote {
		if _, lerr := goCmd(t.Dir, "list", "-m", remoteModule); lerr != nil {
			err = fmt.Errorf("%s: runtimes lists remote, and the build list of the plugin lacks the module %s, whose Majors gives requires.remoteProtocol (ADR-048 decision 37): %w",
				t.ImportPath, remoteModule, lerr)
		}
	}
	if err != nil {
		return Result{}, err
	}
	g, err := runDriver(&t, remote)
	if err == nil {
		err = configExamples(dir, &g)
	}
	if err != nil {
		return Result{}, err
	}
	if !slices.Contains(hand.Runtimes, "inproc") {
		g.Requires.PluginAPI = ""
	}
	defs, err := definitions(t)
	if err != nil {
		return Result{}, err
	}
	if err := Requires(&g, defs); err != nil {
		return Result{}, fmt.Errorf("%s: %w", t.ID, err)
	}
	fakes := injected(defs, g.Uses)
	if err := fakesProvide(slices.DeleteFunc(slices.Clone(fakes), leavesOut), g.Provides); err != nil {
		return Result{}, fmt.Errorf("%s: %w", t.ID, err)
	}
	if srcErr != nil {
		return Result{}, fmt.Errorf("%s: write the hand-written half of plugin.yaml first: %w", t.ID, srcErr)
	}
	r := Result{Generated: g, Files: map[string][]byte{}}
	if r.Manifest, err = Rewrite(src, g); err != nil {
		return Result{}, err
	}
	// The strict reading of plugin check --write (ADR-048 decision 15): the
	// hand-written half as written, the generated half as rewritten.
	m, err := boot.ReadManifest(filepath.Join(dir, "plugin.yaml"), r.Manifest, boot.ManifestStrict)
	if err != nil {
		return Result{}, err
	}
	if m.ID != t.ID {
		return Result{}, fmt.Errorf("%s/plugin.yaml: id %q is not the ID %q of the plugin's value", dir, m.ID, t.ID)
	}
	if err := reservedOwner(m.ID, t.Module); err != nil {
		return Result{}, fmt.Errorf("%s/plugin.yaml: %w", dir, err)
	}
	config, err := cycleConfig(dir)
	if err != nil {
		return Result{}, err
	}
	var registers []string
	for _, k := range g.Registers {
		registers = append(registers, k.Key)
	}
	beside := mounted{Fakes: fakes, Config: config, Home: slices.ContainsFunc(g.Uses, func(u plugin.Use) bool { return u.Key == "cmdline" }),
		Beside: fakesProvide(fakes, g.Provides) != nil,
		Bound:  slices.ContainsFunc(g.Uses, func(u plugin.Use) bool { return strings.HasSuffix(u.Key, boundSuffix) })}
	if r.Files[CycleFile], err = cycleTest(t, beside, registers); err != nil {
		return Result{}, err
	}
	if slices.Contains(m.Scope, "process") {
		beside.Fakes = heard(defs, fakes, g)
		if r.Files[TenantsFile], err = tenantsTest(t, beside); err != nil {
			return Result{}, err
		}
	}
	return r, nil
}

// Write writes what Generate returns for dir.
func Write(dir string) error {
	r, err := Generate(dir)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), r.Manifest, 0o644); err != nil {
		return err
	}
	for _, name := range []string{CycleFile, TenantsFile} {
		p := filepath.Join(dir, name)
		if b, ok := r.Files[name]; ok {
			err = os.WriteFile(p, b, 0o644)
		} else if err = os.Remove(p); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Check is the parity check (07-c4-plugin-sdk.md:1570; 08-profiles-roadmap-adrs.md:1257):
// it fails when the generated half of dir's plugin.yaml, read as data, differs from
// what plugingen writes, or when a generated test differs from its file.
func Check(dir string) error {
	r, err := Generate(dir)
	if err != nil {
		return err
	}
	src, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		return err
	}
	errs := []error{Parity(src, r.Generated)}
	for _, name := range []string{CycleFile, TenantsFile} {
		have, err := os.ReadFile(filepath.Join(dir, name))
		want, ok := r.Files[name]
		switch {
		case ok && err != nil:
			errs = append(errs, fmt.Errorf("%s: missing; run plugingen", name))
		case !ok && err == nil:
			errs = append(errs, fmt.Errorf("%s: plugingen writes no such file for this plugin; run plugingen", name))
		case ok && !bytes.Equal(have, want):
			errs = append(errs, fmt.Errorf("%s: differs from what plugingen writes; run plugingen", name))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	return nil
}

// configExamples sets the root examples of the configSchema of g to the config examples
// testdata/config/*.json of the plugin in dir, in the byte order of their names, each
// read as a layer reads a row config: the first is the config of the row that plugin
// new connector writes for an instantiable plugin (ADR-047 decision 12).
func configExamples(dir string, g *plugin.Generated) error {
	files, _ := fs.Glob(os.DirFS(dir), "testdata/config/*.json")
	if len(files) == 0 {
		return nil
	}
	var xs []any
	for _, name := range files {
		f := filepath.Join(dir, filepath.FromSlash(name))
		src, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		tree, err := boot.ParseConfigExample(f, src)
		if err != nil {
			return err
		}
		xs = append(xs, tree)
	}
	if g.ConfigSchema == nil {
		g.ConfigSchema = map[string]any{}
	}
	g.ConfigSchema["examples"] = xs
	return nil
}

// readTarget reads the package in dir with go list and finds how it declares its
// value.
func readTarget(dir string) (target, error) {
	out, err := goCmd(dir, "list", "-json", ".")
	if err != nil {
		return target{}, err
	}
	var p struct {
		Dir, ImportPath, Name string
		GoFiles               []string
		Module                struct{ Path string }
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return target{}, err
	}
	t := target{Dir: p.Dir, ImportPath: p.ImportPath, Name: p.Name, Module: p.Module.Path}
	fset := token.NewFileSet()
	for _, f := range p.GoFiles {
		file, err := parser.ParseFile(fset, filepath.Join(p.Dir, f), nil, parser.SkipObjectResolution)
		if err != nil {
			return target{}, err
		}
		t.Accessor = Accessor(t.Accessor, file)
	}
	if t.Accessor == "" {
		return target{}, fmt.Errorf("%s: the package declares neither var Plugin nor func New() kernel.Plugin", t.ImportPath)
	}
	return t, nil
}

// Accessor returns how a file of a plugin package gives its value, given have, what the
// files read before give: "Plugin" for a package-level var Plugin, which wins, else
// "New()" for a func New() with one result, else have.
func Accessor(have string, file *ast.File) string {
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if v, ok := s.(*ast.ValueSpec); ok && d.Tok == token.VAR && slices.ContainsFunc(v.Names, func(n *ast.Ident) bool { return n.Name == "Plugin" }) {
					return "Plugin"
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name == "New" && d.Type.Params.NumFields() == 0 && d.Type.Results.NumFields() == 1 && have == "" {
				have = "New()"
			}
		}
	}
	return have
}

// Factory reports whether a file of a plugin package declares the factory of the module
// table, a package-level func Proxy with three parameters and two results, func(manifest
// []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error); the
// generators of a table read it only from the package that declares aiops/remote in a
// release module (ADR-044 decision 39; its note of 2026-12-14, ADR-041 decision 16).
func Factory(file *ast.File) bool {
	return slices.ContainsFunc(file.Decls, func(d ast.Decl) bool {
		f, ok := d.(*ast.FuncDecl)
		return ok && f.Recv == nil && f.Name.Name == "Proxy" && f.Type.Params.NumFields() == 3 && f.Type.Results.NumFields() == 2
	})
}

// reservedOwner is the clause of step 1 of plugin check on the reserved owners,
// decided by where the code is (ADR-048 decisions 14 and 23): an aiops id passes only
// in a module whose path is the root module path of this repository, and a contrib id
// only in a module under its contrib/ path. A copy that claims those paths passes
// here and is stopped by the builder and gate check 5.
func reservedOwner(id, module string) error {
	switch owner, _, _ := strings.Cut(id, "/"); {
	case owner == "aiops" && module != modPath:
		return fmt.Errorf("id %s: the owner aiops is reserved to the release pipeline and passes only in the module %s, not in %s", id, modPath, module)
	case owner == "contrib" && !strings.HasPrefix(module, modPath+"/contrib/"):
		return fmt.Errorf("id %s: the owner contrib is reserved to the release pipeline and passes only in a module under %s/contrib/, not in %s", id, modPath, module)
	}
	return nil
}

// remoteModule is the module of the remote protocol, whose root package declares the
// majors that a build speaks (ADR-048 decision 37).
const remoteModule = modPath + "/sdk/remote"

// driver is the program that prints what plugin.Generate reads from the value of the
// package importPath, given by accessor, and with remote what Majors of the root
// package of sdk/remote returns in the build; without remote it imports no package of
// that module (ADR-048 decision 37).
func driver(importPath, accessor string, remote bool) string {
	imp, majors := "", "nil"
	if remote {
		imp, majors = fmt.Sprintf("\n\tremote %q", remoteModule), "remote.Majors()"
	}
	return fmt.Sprintf(`package main

import (
	"encoding/json"
	"os"

	target %q
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"%s
)

func main() {
	p := target.%s
	g, err := plugin.Generate(p)
	if err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	var majors []uint32 = %s
	_ = json.NewEncoder(os.Stdout).Encode(struct {
		ID        string
		Generated plugin.Generated
		Majors    []uint32
	}{p.ID, g, majors})
}
`, importPath, imp, accessor, majors)
}

// runDriver builds and runs the driver of t in an overlay and returns what
// plugin.Generate reads from the plugin's value, with requires.remoteProtocol, sorted,
// when remote. It sets t.ID.
func runDriver(t *target, remote bool) (plugin.Generated, error) {
	out, err := runMain(t.Dir, driver(t.ImportPath, t.Accessor, remote))
	if err != nil {
		return plugin.Generated{}, err
	}
	var res struct {
		ID        string
		Generated plugin.Generated
		Majors    []int
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&res); err != nil {
		return plugin.Generated{}, fmt.Errorf("%s: the driver printed %q: %w", t.ImportPath, out, err)
	}
	exact(res.Generated.ConfigSchema)
	// durable entries carry integer versions and flags as JSON numbers; turn them
	// back into int64/bool-like data so the manifest writer emits integers, not quoted
	// json.Number strings (ADR-064 decisions 3 and 26).
	exact(res.Generated.Durable)
	t.ID = res.ID
	if remote {
		res.Generated.Requires.RemoteProtocol = slices.Sorted(slices.Values(res.Majors))
	}
	return res.Generated, nil
}

// runMain builds and runs the program main as a package of the module of dir, in an
// overlay and never on disk, and returns what it prints.
func runMain(dir, main string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "plugingen-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	mainFile := filepath.Join(tmp, "main.go")
	virtual := filepath.Join(dir, "zz_plugingen", "main.go")
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {virtual: mainFile}})
	if err == nil {
		err = errors.Join(os.WriteFile(mainFile, []byte(main), 0o644), os.WriteFile(filepath.Join(tmp, "overlay.json"), overlay, 0o644))
	}
	if err != nil {
		return nil, err
	}
	return goCmd(dir, "run", "-overlay", filepath.Join(tmp, "overlay.json"), "./zz_plugingen")
}

// Migrations returns the SQL files of the schema that the plugin in dir declares, by the
// names that the durable leader reads them under, for the lint of plugin check (ADR-064
// decision 27). As the Spec of a plugin is read, a program of the plugin's module prints
// them. A schema that a migrator makes has files with no SQL.
func Migrations(dir string) (map[string]string, error) {
	t, err := readTarget(dir)
	if err != nil {
		return nil, err
	}
	out, err := runMain(t.Dir, fmt.Sprintf(`package main

import (
	"encoding/json"
	"io/fs"
	"os"

	target %q
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

func main() {
	files := map[string]string{}
	d, err := plugin.DurableModule(target.%s)
	if err == nil && d.Migrations != nil {
		var names []string
		names, err = fs.Glob(d.Migrations, "*.sql")
		for _, name := range names {
			b, rerr := fs.ReadFile(d.Migrations, name)
			if files[name] = string(b); rerr != nil {
				err = rerr
			}
		}
	}
	if err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(files)
}
`, t.ImportPath, t.Accessor))
	if err != nil {
		return nil, err
	}
	var files map[string]string
	return files, json.Unmarshal(out, &files)
}

// exact turns each json.Number in v into an int64 when it is one and a float64
// otherwise, in place, as plugin.Generate does, so that an integer of configSchema
// keeps every digit on its way through the driver's output.
func exact(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		for k, e := range x {
			x[k] = exact(e)
		}
	case []any:
		for i, e := range x {
			x[i] = exact(e)
		}
	}
	return v
}

// definitions reads the definition.yaml of each package in t's package graph that
// holds one.
func definitions(t target) ([]Definition, error) {
	out, err := goCmd(t.Dir, "list", "-deps", "-f", "{{.ImportPath}}\t{{.Dir}}", ".")
	if err != nil {
		return nil, err
	}
	var defs []Definition
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		path, dir, _ := strings.Cut(l, "\t")
		src, err := os.ReadFile(filepath.Join(dir, "definition.yaml"))
		if errors.Is(err, os.ErrNotExist) || dir == "" {
			continue
		}
		if err != nil {
			return nil, err
		}
		d, err := ParseDefinition(path, src)
		if err != nil {
			return nil, err
		}
		defs = append(defs, d)
	}
	return defs, nil
}

// injected returns the definitions of defs that declare a key of uses at its major:
// the definitions whose fakes the cycle test mounts (ADR-060 decision 12).
func injected(defs []Definition, uses []plugin.Use) []Definition {
	var out []Definition
	for _, d := range defs {
		if slices.ContainsFunc(uses, func(u plugin.Use) bool { _, ok := d.Classes[u.Key]; return ok && u.Major == d.Major }) {
			out = append(out, d)
		}
	}
	return out
}

// heard returns the definitions of defs that are in fakes or that own a hook on which the
// plugin listens and no key that it provides: the fake of the owner dispatches the hook, so
// the two-tenant case drives the listener (ADR-065 decision 16, the addition of 2026-12-23).
func heard(defs, fakes []Definition, g plugin.Generated) []Definition {
	var out []Definition
	for _, d := range defs {
		owns := slices.ContainsFunc(g.Hooks, func(h plugin.HookRef) bool { _, ok := d.Hooks[h.Hook]; return ok })
		if owns && fakesProvide([]Definition{d}, g.Provides) == nil || slices.ContainsFunc(fakes, func(f Definition) bool { return f.Path == d.Path }) {
			out = append(out, d)
		}
	}
	return out
}

// fakesProvide fails when a key of provides belongs to a definition of fakes. The
// fake of a definition provides every key the definition declares, so the cycle
// test would mount two providers of the key and could never pass. One that leavesOut keys is
// not asked, and a bound view is of no fake: tenant-trees alone provides it.
func fakesProvide(fakes []Definition, provides []plugin.KeyRef) error {
	var errs []error
	for _, d := range fakes {
		for _, k := range provides {
			if _, ok := d.Classes[k.Key]; ok && k.Major == d.Major && !strings.HasSuffix(k.Key, boundSuffix) {
				errs = append(errs, fmt.Errorf("it provides %s@%d, a key of %s, whose fake the cycle test mounts for the key it injects and which provides every key of the definition; "+
					"declare the keys a plugin provides apart from those it injects", k.Key, k.Major, d.Path))
			}
		}
	}
	return errors.Join(errs...)
}

// cycleConfig returns the Go literal of testdata/cycle.yaml in dir, or "nil". The
// file is read as a layer reads a row config (boot.ParseConfig), so the cycle test
// mounts only a config that the launcher would hand the row. A reference is refused, but
// for rolePrefixRef: nothing resolves it in the cycle test.
func cycleConfig(dir string) (string, error) {
	file := filepath.Join(dir, "testdata", "cycle.yaml")
	src, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return "nil", nil
	}
	if err != nil {
		return "", err
	}
	tree, err := boot.ParseConfig(file, src)
	if err != nil {
		return "", err
	}
	lit, err := goLiteral(tree)
	if err != nil {
		return "", fmt.Errorf("%s: %w", file, err)
	}
	return lit, nil
}

func goCmd(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s in %s: %v: %s", strings.Join(args, " "), dir, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
