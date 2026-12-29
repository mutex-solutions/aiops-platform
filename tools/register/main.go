// SPDX-License-Identifier: Apache-2.0

// Command register runs the checks of ADR-054 that read the names of the upstream
// register: the name lint U1 (decisions 14 and 22) and suite neutrality U3 (decision
// 15), in names.go and, for its clause on cassettes, in cassettes.go, and the register
// check U7 (decision 12; ADR-060 decisions 36 and 51). The import boundary U2 is
// tools/kernelcheck imports.
//
// U7 reads tools/upstream-components.yaml and fails when an
// entry breaks the schema of ADR-054 decisions 3 and 4, when a module in the package
// graph of a module of the repository, tests included, has no entry, when a build
// of a module selects a version other than an entry's pin, when it takes a module from a
// replacement, or a module of the repository from elsewhere than its own directory, and
// on the clauses of decision 12 that have a case at S2a. The build of a module is read as
// the package graph of its packages and their tests (go list -deps -test), which needs no
// go.mod of a module outside that graph. It reads with -mod=readonly from the module
// cache, outside any workspace, and looks up nothing on the network.
//
// Two readings of decision 3: an entry whose modes are only tool, none or user-installs
// fills no container role, since a program CI runs, an item refused by name and a
// program the user installs have none (decision 48); and a condition names the L or T
// row that enforces it in its row key.
//
// The clause on baked-in tools reads the definition of each image the repository
// builds, dist/<image>/image.yaml: at S2a the builder image, which bakes in the Go
// toolchain; the server image bakes in nothing. The clause on embedded data sets reads
// every file that a //go:embed directive in the package graph of aiops or aiopsctl
// embeds and requires each to be first-party by an explicit pattern (the project's own
// manifests, templates, bundles, profiles and the list StdNotices writes) or third-party
// data covered by an entry of form content that names its directory or file: the SPDX
// License List data, internal/authoring/spdx.txt and
// internal/builder/spdx-corpus.tar.gz, under spdx-license-list, and the fonts of the web
// interface, plugins/web/assets/fonts, under ibm-plex. The embedded
// internal/builder/stdnotices.txt is first-party: it is our list of the Go standard
// library file paths whose headers carry third-party notices, produced by StdNotices
// (ADR-044 decision 27), not the notice content of the toolchain; the go-toolchain
// evidence that names the list stays as the reading of that list. The clause on images
// requires images of an entry with mode pull and of
// an upstream image with mode ship; an image the project builds itself, the builder
// image with role builder and evidence that names dist/builder/image.yaml, is exempt
// (ADR-054 decision 3, its note of 2026-12-15, and decision 12). The clauses on the base
// provider allow-list, on what a shipped profile composes and on each image and chart that a
// file of a deployment names are in deployed.go. With -release the check is that of a
// release (decision 11): it fails on a blocker of the community release too, and prints what
// the register leaves to the owner.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	registerFile = "tools/upstream-components.yaml"
	modPath      = "github.com/mutex-solutions/aiops-platform"
)

// modules are the directories of the repository's Go modules, the six that a release
// serves (ADR-054 decision 28; ADR-063 decision 43).
var modules = []string{".", "sdk", "sdk/kernel", "sdk/testkit", "sdk/remote", "sdk/remotehost"}

// modulesOf returns modules and the module of each member of contrib/ under root, which
// aiops-contrib links (ADR-044, addition of 2026-12-23 for S6a).
func modulesOf(root string) []string {
	out := slices.Clone(modules)
	files, _ := filepath.Glob(filepath.Join(root, "contrib", "*", "go.mod")) // the pattern is well formed
	for _, f := range files {
		out = append(out, "contrib/"+filepath.Base(filepath.Dir(f)))
	}
	return out
}

func main() {
	args, release := os.Args[1:], false
	if len(args) > 0 && args[0] == "-release" {
		args, release = args[1:], true
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: register [-release] <repository root>")
		os.Exit(2)
	}
	if err := runCheck(args[0], release); err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		os.Exit(1)
	}
}

func runCheck(root string, release bool) error {
	data, err := os.ReadFile(filepath.Join(root, registerFile))
	if err != nil {
		return err
	}
	r, err := parse(data)
	if err != nil {
		return fmt.Errorf("%s: %w", registerFile, err)
	}
	in, err := gather(root)
	if err != nil {
		return err
	}
	ps, err := places(root)
	if err != nil {
		return err
	}
	var fails []string
	if bad := check(r, in); len(bad) > 0 {
		fails = append(fails, "U7 fails (ADR-054 decision 12):\n"+strings.Join(bad, "\n"))
	}
	cs, err := cassettes(root)
	if err != nil {
		return err
	}
	if bad := append(lint(r, ps), lintCassettes(r, cs)...); len(bad) > 0 {
		fails = append(fails, "U1 or U3 fails (ADR-054 decisions 14, 15 and 22):\n"+strings.Join(bad, "\n"))
	}
	if release {
		says, bad := review(r)
		if len(bad) > 0 {
			fails = append(fails, "U7 fails at a release (ADR-054 decision 11):\n"+strings.Join(bad, "\n"))
		}
		fmt.Println("register: for the owner at the release:\n" + strings.Join(says, "\n"))
	}
	if len(fails) > 0 {
		return errors.New(strings.Join(fails, "\n"))
	}
	fmt.Printf("register: %d entries; every module of the package graphs has an entry at its pin; %d places hold no name outside its places\n", len(r.Entries), len(ps))
	return nil
}

type register struct {
	Entries       []entry     `yaml:"entries"`
	Exceptions    []exception `yaml:"exceptions"`
	BaseProviders []string    `yaml:"baseProviders"`
}

// entry holds the keys of ADR-054 decision 3.
type entry struct {
	ID         string         `yaml:"id"`
	Role       string         `yaml:"role"`
	Names      []string       `yaml:"names"`
	Form       string         `yaml:"form"`
	Behind     string         `yaml:"behind"`
	Plugins    []string       `yaml:"plugins"`
	Bundle     string         `yaml:"bundle"`
	Modules    []string       `yaml:"modules"`
	Images     []image        `yaml:"images"`
	Pin        string         `yaml:"pin"`
	Licence    string         `yaml:"licence"`
	Elected    string         `yaml:"elected"`
	Verdict    string         `yaml:"verdict"`
	Modes      []string       `yaml:"modes"`
	Blockers   map[int]string `yaml:"blockers"`
	Conditions []condition    `yaml:"conditions"`
	Evidence   []evidence     `yaml:"evidence"`
	Mark       string         `yaml:"mark"`
	Contains   []contained    `yaml:"contains"`
	Default    *bool          `yaml:"default"`
	SBOM       string         `yaml:"sbom"`
	Source     string         `yaml:"source"`
	Importers  []importer     `yaml:"importers"`
	Packages   []string       `yaml:"packages"`
	Imports    imports        `yaml:"imports"`
}

// imports are the prefixes that U2 matches in the two languages whose imports are not Go
// module paths: the dotted modules that the packages of an upstream provide, and the path
// prefixes of its .proto files (ADR-054 decision 29).
type imports struct {
	Python []string `yaml:"python"`
	Proto  []string `yaml:"proto"`
}

type image struct{ Ref, Key string }
type condition struct{ Condition, Row string }
type evidence struct{ Source, Read, Version string }

// importer is a directory where an entry's modules may be imported and its names may
// appear, or with tests the test files of one (ADR-060 decision 41).
type importer struct {
	Dir, Decision string
	Tests         bool
}

// contained is a module, package, nested chart or image layer an upstream brings in.
type contained struct{ Module, Package, Chart, Layer, Version, Licence string }

type exception struct {
	Item   string   `yaml:"item"`
	Tokens []string `yaml:"tokens"`
	Places []string `yaml:"places"`
	Source string   `yaml:"source"`
}

// parse reads the register; an unknown key fails (ADR-054 decision 3).
func parse(data []byte) (register, error) {
	var r register
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(&r)
	return r, err
}

// The enumerations of ADR-054 decision 4 and the licence lists of L7
// (08-profiles-roadmap-adrs.md §5.1).
var (
	forms    = []string{"process", "library", "service", "content", "contract", "port"}
	verdicts = []string{"ok", "ok-with-conditions", "optional-plugin-only", "replace-or-rebuild", "unverified"}
	marks    = []string{"suffix-ok", "needs-approval", "never"}
	modes    = []string{"network", "pull", "ship", "link", "copy", "tool", "none", "ideas", "user-installs", "implement"}
	allowed  = []string{"Apache-2.0", "MIT", "BSD-2-Clause", "BSD-3-Clause", "ISC", "0BSD", "Zlib", "PostgreSQL",
		"Unicode-DFS-2016", "Unicode-3.0", "BlueOak-1.0.0"}
	conditional = []string{"MPL-2.0", "CC0-1.0", "LicenseRef-MCP-composite"}
	idPattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	rowPattern  = regexp.MustCompile(`^[LT][0-9]+$`)
	licenceID   = regexp.MustCompile(`[A-Za-z0-9.+-]+`)
	// An image reference by digest: a nonempty repository or file name, optionally
	// with a tag, then @ and a SHA-256 digest (ADR-054 decision 3).
	imageRefPattern = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
)

// byName is a licence that the owner's delegation recorded by name, with the entry it
// stands on and, for an item of its contains, the package that item names; an empty item
// is the entry's own licence (G4-D28 to G4-D31; ADR-054 decision 42, its note of
// 2026-12-11). Each stands for its named component alone and is listed for the owner's
// review at the release.
type byName struct{ licence, entry, item string }

// pythonByName are those records of the first Python dependency: the licence that the
// owner recorded for typing-extensions, which stands on that package and on the standard
// library of CPython 3.12 alone (ADR-054 decisions 30 and 55; ADR-063 decisions 52 and
// 54), and from the commit that brings the dependency set, the five records that
// ADR-054 decision 42's note of 2026-12-11 widens the clauses to.
var pythonByName = []byName{
	{licence: "Python-2.0.1", entry: "typing-extensions"},
	{licence: "Python-2.0.1", entry: "cpython-stdlib"},
	// The records of G4-D28, each for the component that the reading found it in (licence
	// record 10.4 and the notes of 2026-12-11 at 10.5 (a), (b), (c), (f) and (g)).
	{licence: "GPL-3.0-or-later WITH GCC-exception-3.1", entry: "grpcio", item: "libgcc"},
	{licence: "GPL-3.0-or-later WITH GCC-exception-3.1", entry: "protobuf-python", item: "libgcc"},
	{licence: "APSL-2.0", entry: "grpcio", item: "cares-dnsinfo.h"},
	{licence: "dtoa", entry: "grpcio", item: "re2-rune-utf"},
	{licence: "LicenseRef-public-domain", entry: "grpcio", item: "public-domain-statements"},
	{licence: "LicenseRef-cares-ares-build-h", entry: "grpcio", item: "cares-ares_build.h"},
}

// recorded reports whether the owner recorded the licence l by name for the entry id and,
// for an item of contains, the package p.
func recorded(l, id, p string) bool {
	return slices.ContainsFunc(pythonByName, func(r byName) bool { return r.licence == l && r.entry == id && r.item == p })
}

// pythonLicenceScope reports whether entry id carries the packages scope that the
// owner's by-name record for Python-2.0.1 permits: typing-extensions with that one
// package, and cpython-stdlib with no package at all, since the standard library is no
// Python package of a pin file (ADR-054 decisions 29, 42 and 54).
func pythonLicenceScope(id string, packages []string) bool {
	switch id {
	case "typing-extensions":
		return slices.Equal(packages, []string{"typing-extensions"})
	case "cpython-stdlib":
		return len(packages) == 0
	}
	return false
}

// pinFile is a pin file of python/, in the requirements form of ADR-054 decision 41: each
// package with the version that the file selects and the SHA-256 of each file it names.
type pinFile struct {
	Name     string
	Packages []pin
}

// pin is one package of a pin file.
type pin struct {
	Name    string
	Version string
	Hashes  []string
}

// readPins reads python/constraints.txt, the one pin file of the dependency set of
// aiops-sdk (ADR-054 decision 41; G4-D6). A tree that holds none has an empty set.
func readPins(root string) ([]pinFile, error) {
	file := filepath.Join(root, "python", "constraints.txt")
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pf, err := parsePins("python/constraints.txt", b)
	if err != nil {
		return nil, err
	}
	return []pinFile{pf}, nil
}

// parsePins reads the requirements form: one requirement to a line, a package name, ==
// and the version it selects, then the hash of each file that the line names, continued
// over the lines that end with a backslash.
func parsePins(name string, data []byte) (pinFile, error) {
	pf := pinFile{Name: name}
	text := strings.ReplaceAll(string(data), "\\\n", " ")
	for i, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		fields := strings.Fields(l)
		n, v, ok := strings.Cut(fields[0], "==")
		if !ok || v == "" {
			return pf, fmt.Errorf("%s:%d: %q is no pin of the form name==version", name, i+1, fields[0])
		}
		p := pin{Name: strings.ToLower(strings.TrimSpace(n)), Version: strings.TrimSpace(v)}
		for _, f := range fields[1:] {
			if h, ok := strings.CutPrefix(f, "--hash=sha256:"); ok {
				p.Hashes = append(p.Hashes, h)
			}
		}
		pf.Packages = append(pf.Packages, p)
	}
	return pf, nil
}

// inputs are what U7 reads besides the register.
type inputs struct {
	graph        map[string]string   // module path to version, over the package graphs of every module, tests included
	builds       map[string][]string // module path to every version a module's build selects for it
	dist         map[string]string   // each dist/*.yaml, by path, to its text
	sec32        []string            // the ids of the table of 00 §3.2
	agplBoundary []string            // the AGPL boundary list of 00:167
	record       map[string]string   // a component id of the licence record to its "Licence as verified"
	bakes        []baked             // what each image definition under dist/ bakes in
	embedded     []string            // the embedded data sets of the shipped binaries that hold third-party data
	elsewhere    []string            // each module that a build takes from elsewhere than its pin or its own directory, as a finding
	pins         []pinFile           // each pin file of python/, with the packages it holds
	composed     composition         // the profiles and the bundles of dist/
	images       []deployed          // each image that a file of a deployment names by digest
	charts       []deployed          // each chart that one of ours packages
}

// baked is one item that an image definition bakes in: the register entry and the
// version at which it does (ADR-054 decision 12).
type baked struct{ Definition, Entry, Version string }

// readBakes reads the bakes of the image definition file under root.
func readBakes(root, file string) ([]baked, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	var d struct{ Bakes []baked }
	if err == nil {
		err = yaml.Unmarshal(data, &d)
	}
	for i := range d.Bakes {
		d.Bakes[i].Definition = file
	}
	return d.Bakes, err
}

// check returns one line per finding.
func check(r register, in inputs) []string {
	var bad []string
	fail := func(id, format string, a ...any) { bad = append(bad, id+": "+fmt.Sprintf(format, a...)) }
	seen := map[string]bool{}
	type record struct{ id, version string }
	pins := map[string][]record{} // module path to each version that an entry records for it
	for _, e := range r.Entries {
		id := e.ID
		if !idPattern.MatchString(id) {
			fail(id, "id is not lowercase kebab-case")
		}
		if seen[id] {
			fail(id, "id is not unique")
		}
		seen[id] = true
		required := map[string]bool{"names": e.Names != nil, "form": e.Form != "", "behind": e.Behind != "",
			"licence": e.Licence != "", "verdict": e.Verdict != "", "modes": len(e.Modes) > 0, "mark": e.Mark != "",
			"default": e.Default != nil}
		for _, k := range []string{"names", "form", "behind", "licence", "verdict", "modes", "mark", "default"} {
			if !required[k] {
				fail(id, "%s is required", k)
			}
		}
		// names is empty only for a contract whose tokens an item of exceptions lists
		// (decision 3).
		if e.Names != nil && len(e.Names) == 0 && (e.Form != "contract" || !slices.ContainsFunc(r.Exceptions, func(x exception) bool { return slices.Contains(x.Tokens, id) })) {
			fail(id, "names is empty, which only a contract that an item of exceptions lists may be")
		}
		deployed := slices.ContainsFunc(e.Modes, func(m string) bool { return m != "tool" && m != "none" && m != "user-installs" })
		switch {
		case (e.Form == "process" || e.Form == "service") && deployed && e.Role == "":
			fail(id, "role is required for a process or a service")
		case len(e.Plugins) > 0 && e.Bundle == "":
			fail(id, "bundle is required with plugins")
		case len(e.Modules) > 0 && e.Pin == "":
			fail(id, "pin is required with modules")
		}
		for _, v := range []struct {
			key, value string
			set        []string
		}{{"form", e.Form, forms}, {"verdict", e.Verdict, verdicts}, {"mark", e.Mark, marks}} {
			if v.value != "" && !slices.Contains(v.set, v.value) {
				fail(id, "%s %q is not one of %v", v.key, v.value, v.set)
			}
		}
		for _, m := range e.Modes {
			if !slices.Contains(modes, m) {
				fail(id, "mode %q is not one of %v", m, modes)
			}
		}
		switch {
		case e.Verdict == "unverified":
			fail(id, "unverified entry (L3, L13)")
		case len(e.Evidence) == 0:
			fail(id, "evidence is required unless unverified")
		}
		for _, ev := range e.Evidence {
			if ev.Source == "" || ev.Read == "" || ev.Version == "" {
				fail(id, "evidence needs source, read and version")
			}
		}
		if e.Verdict == "ok-with-conditions" && len(e.Conditions) == 0 {
			fail(id, "verdict ok-with-conditions needs conditions")
		}
		for _, c := range e.Conditions {
			if c.Condition == "" || !rowPattern.MatchString(c.Row) {
				fail(id, "a condition needs its text and the L or T row that enforces it")
			}
		}
		if e.Default != nil && *e.Default && e.Verdict != "ok" && e.Verdict != "ok-with-conditions" {
			fail(id, "default is true and the verdict is %s", e.Verdict)
		}
		if needsImages(e) && len(e.Images) == 0 {
			fail(id, "images is required when an image is pulled or shipped (ADR-054 decision 3)")
		}
		for _, im := range e.Images {
			if !imageRefPattern.MatchString(im.Ref) {
				fail(id, "image %q is not a reference by digest (ADR-054 decision 3)", im.Ref)
			}
			if im.Key == "" {
				fail(id, "image %q has no key (ADR-054 decision 3)", im.Ref)
			}
		}
		ids, badElected, badExpr := licenceIDsForModes(e.Licence, e.Elected)
		if badExpr {
			fail(id, "licence is not an SPDX expression: %q", e.Licence)
			ids = nil
		} else if badElected {
			fail(id, "licence holds OR and elected names none of its sides")
			ids = nil
		}
		agpl := slices.ContainsFunc(ids, func(s string) bool { return strings.HasPrefix(s, "AGPL") })
		if agpl && len(e.Modules) > 0 {
			fail(id, "an AGPL entry has modules; an Apache-2.0 sub-tree is an entry of its own (L2)")
		}
		if slices.Contains(e.Modes, "ship") && (e.SBOM == "" || e.Source == "") {
			fail(id, "a ship entry needs sbom and source (L5)")
		}
		if slices.Contains(e.Modes, "link") {
			for _, l := range ids {
				switch {
				case slices.Contains(allowed, l):
				case slices.Contains(conditional, l):
					if !slices.ContainsFunc(e.Conditions, func(c condition) bool { return c.Row == "L7" || c.Row == "L8" }) {
						fail(id, "%s needs a condition that cites L7 or L8", l)
					}
				case recorded(l, id, ""):
					if !slices.ContainsFunc(e.Conditions, func(c condition) bool { return c.Row == "L7" }) {
						fail(id, "%s needs a condition that cites L7; the owner recorded it by name", l)
					}
				default:
					fail(id, "linked licence %s is outside L7", l)
				}
			}
			// The licence that the owner recorded for typing-extensions, Python-2.0.1,
			// stands on that entry with packages typing-extensions alone and on the
			// entry of the standard library with no packages (ADR-054 decisions 29, 42
			// and 54).
			if slices.Contains(ids, "Python-2.0.1") {
				switch {
				case !recorded("Python-2.0.1", id, ""):
					fail(id, "Python-2.0.1 is a licence that the owner recorded by name for typing-extensions and for the standard library of CPython 3.12 alone (ADR-054 decision 42)")
				case !pythonLicenceScope(id, e.Packages):
					fail(id, "Python-2.0.1 is recorded by name for typing-extensions with packages typing-extensions alone and for cpython-stdlib with no packages (ADR-054 decisions 42 and 54)")
				}
			}
		}
		// A Python package of an entry names what U2 matches for it (ADR-054 decision 29).
		if len(e.Packages) > 0 && len(e.Imports.Python) == 0 {
			fail(id, "packages need imports.python (ADR-054 decision 29)")
		}
		if e.Verdict == "replace-or-rebuild" {
			for path, text := range in.dist {
				for _, s := range append(append([]string{id}, e.Modules...), imageRefs(e.Images)...) {
					if strings.Contains(text, s) {
						fail(id, "a replace-or-rebuild entry appears in %s", path)
					}
				}
			}
		}
		for _, m := range e.Modules {
			pins[m] = append(pins[m], record{id, e.Pin})
		}
		for _, c := range e.Contains {
			if c.Module != "" {
				pins[c.Module] = append(pins[c.Module], record{id, c.Version})
			}
		}
	}
	bad = append(bad, in.elsewhere...)
	for _, b := range in.bakes {
		if !slices.ContainsFunc(r.Entries, func(e entry) bool { return e.ID == b.Entry && e.Pin == b.Version && slices.Contains(e.Modes, "ship") }) {
			bad = append(bad, fmt.Sprintf("%s bakes in %s %s: no entry of mode ship at that pin (ADR-054 decisions 5 and 12)", b.Definition, b.Entry, b.Version))
		}
	}
	for _, d := range in.embedded {
		if isFirstPartyEmbedded(d) {
			continue
		}
		if !slices.ContainsFunc(r.Entries, func(e entry) bool { return e.Form == "content" && entryNames(e, d) }) {
			bad = append(bad, fmt.Sprintf("%s: no entry names this embedded data set (ADR-054 decisions 5 and 12)", d))
		}
	}
	for _, m := range sortedKeys(in.graph) {
		if _, ok := pins[m]; !ok {
			bad = append(bad, fmt.Sprintf("%s %s: no entry has it in modules or contains (ADR-054 decisions 5 and 18)", m, in.graph[m]))
		}
	}
	// Each version that an entry records is held, so one pin stands over every entry
	// that records a module (ADR-054 decisions 6 and 28).
	for _, m := range sortedKeys(pins) {
		rs := pins[m]
		if slices.ContainsFunc(rs, func(r record) bool { return r.version != rs[0].version }) {
			var all []string
			for _, r := range rs {
				all = append(all, r.id+" records "+r.version)
			}
			bad = append(bad, fmt.Sprintf("%s: %s; the entries that record a module record one version (ADR-054 decision 28)", m, strings.Join(all, ", ")))
		}
		vs := in.builds[m]
		if v, ok := in.graph[m]; ok {
			vs = append(slices.Clone(vs), v)
		}
		for _, v := range vs {
			for _, r := range rs {
				if v != r.version {
					bad = append(bad, fmt.Sprintf("%s: the build selects %s, the pin is %s in the entry %s; read the licence again at the new version (ADR-054 decision 6)", m, v, r.version, r.id))
				}
			}
		}
	}
	for _, file := range sortedKeys(in.dist) {
		mods, err := distModules(in.dist[file])
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		for _, m := range mods {
			if m.path == modPath || strings.HasPrefix(m.path, modPath+"/") {
				continue // a module of the repository, first-party as in the go.mod graphs
			}
			rs, ok := pins[m.path]
			if !ok {
				bad = append(bad, fmt.Sprintf("%s %s: no entry has it in modules or contains (ADR-054 decisions 5 and 18); %s lists it in its modules", m.path, m.version, file))
				continue
			}
			for _, r := range rs {
				if m.version != r.version {
					bad = append(bad, fmt.Sprintf("%s: the build selects %s, the pin is %s in the entry %s; read the licence again at the new version (ADR-054 decision 6); %s lists it in its modules", m.path, m.version, r.version, r.id, file))
				}
			}
		}
	}
	for _, id := range in.sec32 {
		lic, ok := in.record[id]
		for _, e := range r.Entries {
			if e.Role == id {
				lic, ok = e.Licence, true
			}
		}
		if ok && strings.HasPrefix(strings.TrimSpace(lic), "AGPL") && !slices.Contains(in.agplBoundary, id) {
			fail(id, "AGPL component of 00 §3.2 missing from the AGPL boundary list of 00:167")
		}
	}
	bad = append(bad, checkPins(r, in)...)
	bad = append(bad, checkComposition(r, in.composed)...)
	bad = append(bad, checkDeployed(r, in.images, in.charts)...)
	slices.Sort(bad)
	return slices.Compact(bad)
}

// entryNames reports whether the decision 3 fields of a content entry name path: its
// evidence, its conditions, its contains and its importers. A comment is no place of the
// schema, so a data set is named in a field that U7 reads. A field names the file itself
// or a directory that holds it, by whole path components and not as a substring of
// another path.
func entryNames(e entry, path string) bool {
	has := func(s string) bool { return namesPath(s, path) }
	for _, ev := range e.Evidence {
		if has(ev.Source) || has(ev.Read) || has(ev.Version) {
			return true
		}
	}
	for _, c := range e.Conditions {
		if has(c.Condition) {
			return true
		}
	}
	for _, c := range e.Contains {
		if has(c.Package) || has(c.Module) || has(c.Chart) || has(c.Layer) {
			return true
		}
	}
	for _, im := range e.Importers {
		if has(im.Dir) {
			return true
		}
	}
	return false
}

// namesPath reports whether field names path or a directory that holds it. Every path
// component boundary must fall on a character outside a path, so a substring of another
// path or file name is no match; a directory may carry a trailing slash.
func namesPath(field, path string) bool {
	if containsWholePath(field, path, false) {
		return true
	}
	for dir := pathpkg.Dir(path); dir != "." && dir != "/"; dir = pathpkg.Dir(dir) {
		if containsWholePath(field, dir, true) {
			return true
		}
	}
	return false
}

// containsWholePath reports whether s holds candidate bounded by non-path characters on
// both sides. When dir is true, the candidate may end in a trailing slash that is itself
// bounded.
func containsWholePath(s, candidate string, dir bool) bool {
	isPathChar := func(c byte) bool {
		return c == '/' || c == '.' || c == '_' || c == '-' ||
			(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	for from := 0; ; {
		i := strings.Index(s[from:], candidate)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(candidate)
		before := i == 0 || !isPathChar(s[i-1])
		after := end == len(s) || !isPathChar(s[end])
		if dir && !after && s[end] == '/' {
			after = end+1 == len(s) || !isPathChar(s[end+1])
		}
		if before && after {
			return true
		}
		from = i + 1
	}
}

// excluded are the packages that a pin file may not hold: the exit supports CPython 3.12
// alone, so pytest's requirement below Python 3.11 and its requirement on Windows are
// never resolved (G4-D28 (e); ADR-054 decision 42, its note of 2026-12-11).
var excluded = []string{"exceptiongroup", "tomli", "colorama"}

// checkPins applies the clauses of ADR-054 decisions 29, 30, 41 and 42 to the dependency
// set of aiops-sdk: every package of a pin file has one entry, that entry has a row of the
// licence record and the mode link, the file selects the entry's pin and names only the
// files that its evidence names, and every item of its contains carries a licence of L7 or
// a record of its own by name (G4-D6).
func checkPins(r register, in inputs) []string {
	var bad []string
	for _, pf := range in.pins {
		for _, p := range pf.Packages {
			if slices.Contains(excluded, p.Name) {
				bad = append(bad, fmt.Sprintf("%s: the exit supports CPython 3.12 alone, so this package is in no pin file (G4-D28 (e); ADR-054 decision 42)", p.Name))
				continue
			}
			var owners []entry
			for _, e := range r.Entries {
				for _, name := range e.Packages {
					if strings.ToLower(name) == p.Name {
						owners = append(owners, e)
						break
					}
				}
			}
			switch {
			case len(owners) == 0:
				bad = append(bad, fmt.Sprintf("%s: no entry names the package, which a pin file holds (ADR-054 decision 29)", p.Name))
				continue
			case len(owners) > 1:
				bad = append(bad, fmt.Sprintf("%s: two entries name the package, and a package has one (ADR-054 decision 29)", p.Name))
				continue
			}
			e := owners[0]
			if _, ok := in.record[p.Name]; !ok {
				bad = append(bad, fmt.Sprintf("%s: no row of the licence record names the package (ADR-054 decision 42)", p.Name))
			}
			if p.Version != e.Pin {
				bad = append(bad, fmt.Sprintf("%s: the pin file selects %s, the entry pins %s (ADR-054 decision 42)", p.Name, p.Version, e.Pin))
			}
			if !slices.Contains(e.Modes, "link") {
				bad = append(bad, fmt.Sprintf("%s: the entry of a package of the dependency set does not carry the mode link (ADR-054 decision 42)", p.Name))
			}
			if len(p.Hashes) == 0 {
				bad = append(bad, fmt.Sprintf("%s: the pin file names no SHA-256 of the file it selects (ADR-054 decision 42)", p.Name))
			}
			for _, h := range p.Hashes {
				if !slices.ContainsFunc(e.Evidence, func(ev evidence) bool { return strings.Contains(ev.Source, h) }) {
					bad = append(bad, fmt.Sprintf("%s: the pin file carries a SHA-256 that the evidence of the entry does not name (ADR-054 decision 42)", p.Name))
				}
			}
			for _, c := range e.Contains {
				item := c.Package
				if item == "" {
					item = c.Module
				}
				if item == "" {
					item = c.Chart
				}
				if c.Licence == "" {
					bad = append(bad, fmt.Sprintf("%s: the item %s of its contains carries no licence (ADR-054 decision 42)", p.Name, item))
					continue
				}
				if recorded(c.Licence, e.ID, c.Package) {
					continue
				}
				for _, l := range licenceIDs(c.Licence) {
					if l == "AND" || l == "OR" || l == "WITH" || slices.Contains(allowed, l) || slices.Contains(conditional, l) || recorded(l, e.ID, c.Package) {
						continue
					}
					bad = append(bad, fmt.Sprintf("%s: the item %s of its contains carries %s, which is outside L7 and recorded by name for no component (ADR-054 decision 42)", p.Name, item, l))
				}
			}
		}
	}
	return bad
}

// licenceIDs splits an SPDX expression into its ids and operators.
func licenceIDs(expr string) []string { return licenceID.FindAllString(expr, -1) }

// licenceExpr is a node of an SPDX licence expression: a licence id, possibly with its
// WITH exception, or an AND or OR of two expressions.
type licenceExpr struct {
	op          string // "", "AND" or "OR"
	id          string
	left, right *licenceExpr
}

// licenceTokens splits an SPDX licence expression into ids, operators and parentheses.
// ok is false when the expression holds a character outside an id, an operator, a
// parenthesis or whitespace; no character is skipped.
func licenceTokens(expr string) (toks []string, ok bool) {
	for i := 0; i < len(expr); {
		c := expr[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(' || c == ')':
			toks = append(toks, string(c))
			i++
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '+' || c == '-':
			j := i
			for j < len(expr) {
				d := expr[j]
				if (d >= 'a' && d <= 'z') || (d >= 'A' && d <= 'Z') || (d >= '0' && d <= '9') || d == '.' || d == '+' || d == '-' {
					j++
				} else {
					break
				}
			}
			toks = append(toks, expr[i:j])
			i = j
		default:
			return nil, false
		}
	}
	return toks, true
}

type licenceParser struct {
	toks []string
	pos  int
}

// licenceHasAlnum reports whether s holds an ASCII letter or digit.
func licenceHasAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

// validLicenceID reports whether tok is a lexical SPDX licence id: it holds at least
// one alphanumeric character, and a single trailing plus is allowed only on a normal
// licence id, not embedded, not on a LicenseRef id and not on NONE. A LicenseRef- id
// names a non-empty suffix.
func validLicenceID(tok string) bool {
	if !licenceHasAlnum(tok) {
		return false
	}
	if strings.Contains(tok, "+") {
		if strings.Count(tok, "+") != 1 || !strings.HasSuffix(tok, "+") {
			return false
		}
		base := strings.TrimSuffix(tok, "+")
		return base != "NONE" && !strings.HasPrefix(base, "LicenseRef-")
	}
	if strings.HasPrefix(tok, "LicenseRef-") {
		return len(tok) > len("LicenseRef-")
	}
	return true
}

// validLicenceException reports whether tok is a lexical SPDX exception id: it holds
// at least one alphanumeric character and no plus suffix.
func validLicenceException(tok string) bool {
	return licenceHasAlnum(tok) && !strings.Contains(tok, "+")
}

func (p *licenceParser) peek() string {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return ""
}

func (p *licenceParser) next() string {
	if p.pos < len(p.toks) {
		p.pos++
		return p.toks[p.pos-1]
	}
	return ""
}

// parseLicenceExpr parses an SPDX licence expression, with AND binding tighter than OR
// and parentheses grouping. ok is false when the expression is malformed.
func parseLicenceExpr(expr string) (n *licenceExpr, ok bool) {
	toks, ok := licenceTokens(expr)
	if !ok {
		return nil, false
	}
	p := &licenceParser{toks: toks}
	n, ok = p.parseOr()
	if !ok || p.pos != len(p.toks) || n == nil {
		return nil, false
	}
	return n, true
}

func (p *licenceParser) parseOr() (*licenceExpr, bool) {
	left, ok := p.parseAnd()
	if !ok {
		return nil, false
	}
	for p.peek() == "OR" {
		p.next()
		right, ok := p.parseAnd()
		if !ok {
			return nil, false
		}
		left = &licenceExpr{op: "OR", left: left, right: right}
	}
	return left, true
}

func (p *licenceParser) parseAnd() (*licenceExpr, bool) {
	left, ok := p.parsePrimary()
	if !ok {
		return nil, false
	}
	for p.peek() == "AND" {
		p.next()
		right, ok := p.parsePrimary()
		if !ok {
			return nil, false
		}
		left = &licenceExpr{op: "AND", left: left, right: right}
	}
	return left, true
}

func (p *licenceParser) parsePrimary() (*licenceExpr, bool) {
	switch tok := p.peek(); tok {
	case "", "AND", "OR", "WITH", ")":
		return nil, false
	case "(":
		p.next()
		n, ok := p.parseOr()
		if !ok || p.peek() != ")" {
			return nil, false
		}
		p.next()
		return n, true
	default:
		id := p.next()
		if !validLicenceID(id) {
			return nil, false
		}
		if p.peek() == "WITH" {
			p.next()
			exc := p.next()
			if exc == "" || exc == "(" || exc == ")" || exc == "AND" || exc == "OR" || exc == "WITH" || !validLicenceException(exc) {
				return nil, false
			}
			id += " WITH " + exc
		}
		return &licenceExpr{id: id}, true
	}
}

func licenceContainsOr(n *licenceExpr) bool {
	if n == nil {
		return false
	}
	return n.op == "OR" || licenceContainsOr(n.left) || licenceContainsOr(n.right)
}

func licenceContainsLeaf(n *licenceExpr, id string) bool {
	if n == nil {
		return false
	}
	if n.op == "" {
		return n.id == id
	}
	return licenceContainsLeaf(n.left, id) || licenceContainsLeaf(n.right, id)
}

// orSides flattens a chain of ORs into its sides.
func orSides(n *licenceExpr, out *[]*licenceExpr) {
	if n == nil {
		return
	}
	if n.op == "OR" {
		orSides(n.left, out)
		orSides(n.right, out)
		return
	}
	*out = append(*out, n)
}

// electedIsORSide reports whether elected is one side of every OR group of the
// expression (ADR-054 decision 3).
func electedIsORSide(n *licenceExpr, elected string) bool {
	if n == nil {
		return true
	}
	switch n.op {
	case "AND":
		return electedIsORSide(n.left, elected) && electedIsORSide(n.right, elected)
	case "OR":
		var sides []*licenceExpr
		orSides(n, &sides)
		found := slices.ContainsFunc(sides, func(s *licenceExpr) bool { return s.op == "" && s.id == elected })
		if !found {
			return false
		}
		for _, s := range sides {
			if s.op != "" && !electedIsORSide(s, elected) {
				return false
			}
		}
	}
	return true
}

// evalLicenceIDs replaces each OR group by the side elected takes, then returns the
// ids of the AND terms beside them (ADR-054 decisions 3 and 4).
func evalLicenceIDs(n *licenceExpr, elected string) []string {
	if n == nil {
		return nil
	}
	switch n.op {
	case "":
		return []string{n.id}
	case "AND":
		return append(evalLicenceIDs(n.left, elected), evalLicenceIDs(n.right, elected)...)
	case "OR":
		var sides []*licenceExpr
		orSides(n, &sides)
		for _, s := range sides {
			if s.op == "" && s.id == elected {
				return []string{s.id}
			}
		}
		for _, s := range sides {
			if s.op != "" && licenceContainsLeaf(s, elected) {
				return evalLicenceIDs(s, elected)
			}
		}
	}
	return nil
}

// licenceIDsForModes returns the ids that U7 checks against the modes: all ids when the
// expression holds no OR, and otherwise the AND terms with each OR group replaced by
// its elected side. badElected is true when the expression holds OR and elected is no
// side of an OR group; badExpr is true when the expression is not an SPDX expression.
func licenceIDsForModes(expr, elected string) (ids []string, badElected, badExpr bool) {
	root, ok := parseLicenceExpr(expr)
	if !ok {
		return nil, false, true
	}
	if !licenceContainsOr(root) {
		return evalLicenceIDs(root, ""), false, false
	}
	if elected == "" || !electedIsORSide(root, elected) {
		return nil, true, false
	}
	return evalLicenceIDs(root, elected), false, false
}

// needsImages reports whether an entry must carry images (ADR-054 decision 3, table row
// images): an entry with mode pull, and a shipped upstream image with mode ship. A tool
// baked into an image carries mode tool beside ship and is no image of its own; an image
// the project builds itself is exempt by its note of 2026-12-15.
func needsImages(e entry) bool {
	if slices.Contains(e.Modes, "pull") {
		return true
	}
	if !slices.Contains(e.Modes, "ship") || slices.Contains(e.Modes, "tool") || e.Form == "content" {
		return false
	}
	return !imageBuiltByProject(e)
}

// imageBuiltByProject reports whether the project builds the entry's image itself: the
// builder image has role builder and evidence that names dist/builder/image.yaml; its
// digest is each release's, so the register pins none (ADR-044 decision 1).
func imageBuiltByProject(e entry) bool {
	if e.Role != "builder" {
		return false
	}
	return slices.ContainsFunc(e.Evidence, func(ev evidence) bool {
		return strings.Contains(ev.Source, "dist/builder/image.yaml") ||
			strings.Contains(ev.Read, "dist/builder/image.yaml") ||
			strings.Contains(ev.Version, "dist/builder/image.yaml")
	})
}

// modulePin is one module path and version of the modules build list of a dist/*.yaml.
type modulePin struct{ path, version string }

// distModules reads the modules build list of a dist/*.yaml manifest, a list of
// mappings with path and version; a list of strings, as the plugin package list of
// dist/dist.yaml, is no module build list.
func distModules(text string) ([]modulePin, error) {
	var doc struct {
		Modules []any `yaml:"modules"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	var out []modulePin
	for _, item := range doc.Modules {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		path, _ := m["path"].(string)
		version, _ := m["version"].(string)
		if path == "" {
			continue
		}
		out = append(out, modulePin{path: path, version: version})
	}
	return out, nil
}

func imageRefs(images []image) []string {
	var out []string
	for _, i := range images {
		out = append(out, i.Ref)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// gather reads the module graphs and the documents U7 reads. A module of the repository
// is one whose path is the path of the root module or below it; every other module is
// of another project, a look-alike path such as the root's with a suffix among them.
func gather(root string) (inputs, error) {
	in := inputs{graph: map[string]string{}, builds: map[string][]string{}, dist: map[string]string{}}
	abs, err := filepath.Abs(root)
	if err != nil {
		return in, err
	}
	for _, m := range modulesOf(root) {
		dir := filepath.Join(root, m)
		out, err := goCmd(dir, "list", "-deps", "-test", "-f", "{{with .Module}}{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{with .Replace}}{{.Path}} {{.Version}}{{end}}{{end}}", "./...")
		if err != nil {
			return in, err
		}
		for _, l := range strings.Split(out, "\n") {
			f := strings.Split(l, "\t")
			if len(f) != 4 {
				continue
			}
			p, v, d, rep := f[0], f[1], f[2], strings.TrimSpace(f[3])
			if p == modPath || strings.HasPrefix(p, modPath+"/") {
				if own := filepath.Join(abs, filepath.FromSlash(strings.TrimPrefix(p, modPath))); !sameDir(d, own) {
					in.elsewhere = append(in.elsewhere, fmt.Sprintf("%s: the build of %s takes it from %s, not from its own directory (ADR-060 decision 54)", p, m, d))
				}
				continue
			}
			if rep != "" {
				in.elsewhere = append(in.elsewhere, fmt.Sprintf("%s %s: the build of %s takes it from %s, a replacement, and not the module of its pin (ADR-054 decisions 6 and 28)", p, v, m, rep))
			}
			in.graph[p] = v
			if !slices.Contains(in.builds[p], v) {
				in.builds[p] = append(in.builds[p], v)
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(root, "dist", "*.yaml"))
	images, _ := filepath.Glob(filepath.Join(root, "dist", "*", "image.yaml"))
	for _, f := range append(files, images...) {
		b, err := os.ReadFile(f)
		if err != nil {
			return in, err
		}
		in.dist[filepath.ToSlash(strings.TrimPrefix(f, filepath.Clean(root)+string(filepath.Separator)))] = string(b)
	}
	for _, f := range images {
		bs, err := readBakes(root, filepath.ToSlash(strings.TrimPrefix(f, filepath.Clean(root)+string(filepath.Separator))))
		if err != nil {
			return in, err
		}
		in.bakes = append(in.bakes, bs...)
	}
	dec, err := os.ReadFile(filepath.Join(root, decisionsFile))
	if err != nil {
		return in, err
	}
	rec, err := os.ReadFile(filepath.Join(root, "docs/design/licence-audit-2026-11.md"))
	if err != nil {
		return in, err
	}
	in.sec32, in.agplBoundary, in.record = sec32(string(dec)), boundaryList(string(dec)), recordLicences(string(rec))
	in.pins, err = readPins(root)
	if err != nil {
		return in, err
	}
	in.embedded, err = readEmbedded(abs)
	if err != nil {
		return in, err
	}
	if in.composed, err = readComposition(root); err != nil {
		return in, err
	}
	if in.images, in.charts, err = readDeployed(root); err != nil {
		return in, err
	}
	if len(in.sec32) == 0 || len(in.agplBoundary) == 0 {
		return in, errors.New("00-decisions.md: no §3.2 table or no AGPL boundary list found")
	}
	return in, nil
}

// firstPartyEmbedded are the explicit patterns of embedded files that are first-party,
// with the reason each is: the project's own manifests, templates, bundles and profiles
// (ADR-054 decisions 5 and 12). Every other embedded file must be named by an entry.
var firstPartyEmbedded = []struct{ pattern, reason string }{
	{"loader/plugin.yaml", "the loader's own manifest"},
	{"plugins/*/plugin.yaml", "the manifest of each plugin of the repository"},
	{"plugins/web/assets/ui.*", "the stylesheet and the script of the web interface, written here (ADR-072); its fonts are of the entry ibm-plex"},
	{"plugins/web/templates/*", "the pages of the web interface, written here (ADR-072)"},
	{"contrib/*/plugin.yaml", "the manifest of each plugin of contrib/"},
	{"plugins/fleet-template-*/internal/*.tmpl", "the text of a fleet template, written here (04-c3-agent-fleet-gateway.md section 2.4)"},
	{"dist/distribution.yaml", "the distribution manifest that dist build signs"},
	{"dist/contrib/distribution.yaml", "the distribution manifest of aiops-contrib"},
	{"dist/limits.yaml", "the limits of the release distribution"},
	{"dist/bundles/**", "a bundle shipped with the release"},
	{"dist/profiles/**", "a profile shipped with the release"},
	{"templates/**", "a template of aiopsctl plugin new"},
	{"sdk/def/audit/v0/sql/*.sql", "the SQL of the chains that the audit definition owns (ADR-066 decision 18)"},
	{"sdk/def/events/v0/sql/*.sql", "the SQL of the outbox that the events definition owns (ADR-064 decision 12)"},
	{"sdk/def/sql/v0/driver/bootstrap.sql", "the bootstrap of the site database's roles, which the release ships (ADR-064 decision 23)"},
	{"internal/builder/stdnotices.txt", "the first-party list of the Go standard library file paths whose headers carry third-party notices, written by StdNotices (ADR-044 decision 27); not the upstream notice content"},
}

// isFirstPartyEmbedded reports whether a path relative to the repository is one of the
// first-party embedded files, by the patterns of firstPartyEmbedded.
func isFirstPartyEmbedded(p string) bool {
	for _, f := range firstPartyEmbedded {
		if prefix, ok := strings.CutSuffix(f.pattern, "/**"); ok {
			if strings.HasPrefix(p, prefix+"/") {
				return true
			}
			continue
		}
		if ok, _ := pathpkg.Match(f.pattern, p); ok {
			return true
		}
	}
	return false
}

// readEmbedded returns every file that a //go:embed directive in a package of the aiops,
// aiops-contrib or aiopsctl package graph embeds, relative to root in slash form. A package of any
// module of the repository is read, the root module and its nested modules alike, since a
// shipped binary may link them all (ADR-054 decisions 5 and 12). Let the build resolve
// patterns, quoting, hidden files and build constraints.
func readEmbedded(root string) ([]string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	args := []string{"list", "-deps", "-json=Dir,Module,EmbedFiles"}
	for _, cmd := range []string{"cmd/aiops", "cmd/aiops-contrib", "cmd/aiopsctl"} {
		if _, err := os.Stat(filepath.Join(abs, cmd)); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		args = append(args, "./"+cmd)
	}
	if len(args) == 3 {
		return nil, nil
	}
	out, err := goCmd(abs, args...)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(out))
	found := map[string]bool{}
	for {
		var pkg struct {
			Dir        string
			Module     *struct{ Path string }
			EmbedFiles []string
		}
		if err := dec.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("read go list for embedded data: %w", err)
		}
		if pkg.Module == nil || !isRepositoryModule(pkg.Module.Path) {
			continue
		}
		for _, file := range pkg.EmbedFiles {
			rel, err := filepath.Rel(abs, filepath.Join(pkg.Dir, file))
			if err != nil {
				return nil, err
			}
			if !filepath.IsLocal(rel) {
				return nil, fmt.Errorf("embedded file %s is outside the repository", rel)
			}
			found[filepath.ToSlash(rel)] = true
		}
	}
	return sortedKeys(found), nil
}

// isRepositoryModule reports whether path is the path of the root module or of one of the
// modules of the repository, a member of contrib/ among them.
func isRepositoryModule(path string) bool {
	if name, ok := strings.CutPrefix(path, modPath+"/contrib/"); ok && !strings.Contains(name, "/") {
		return true
	}
	for _, m := range modules {
		if m == "." {
			if path == modPath {
				return true
			}
			continue
		}
		if path == modPath+"/"+m {
			return true
		}
	}
	return false
}

// sameDir reports whether a and b name one directory.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err == nil && err2 == nil && ra == rb
}

// goCmd runs go in dir as every step of the repository builds: from the module cache,
// read only, outside any workspace.
func goCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go %s in %s: %v: %s", strings.Join(args, " "), dir, err, stderr.String())
	}
	return string(out), nil
}

var backticked = regexp.MustCompile("`([a-z0-9-]+)`")

// sec32 returns the ids of the table of 00 §3.2.
func sec32(doc string) []string {
	_, rest, _ := strings.Cut(doc, "\n### 3.2 ")
	section, _, _ := strings.Cut(rest, "\n### ")
	var ids []string
	for _, l := range strings.Split(section, "\n") {
		cells := strings.Split(l, "|")
		if len(cells) > 2 {
			if m := backticked.FindStringSubmatch(cells[1]); m != nil {
				ids = append(ids, m[1])
			}
		}
	}
	return ids
}

// boundaryList returns the AGPL boundary list of 00:167: the ids named between "The
// AGPL components we deploy are" and "and the check fails".
func boundaryList(doc string) []string {
	_, rest, _ := strings.Cut(doc, "The AGPL components we deploy are")
	list, _, _ := strings.Cut(rest, "and the check fails")
	var ids []string
	for _, m := range backticked.FindAllStringSubmatch(list, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// recordLicences maps each component id that a row of the licence record names in
// its first cell to that row's "Licence as verified" cell.
func recordLicences(doc string) map[string]string {
	out := map[string]string{}
	col := -1
	for _, l := range strings.Split(doc, "\n") {
		cells := strings.Split(l, "|")
		switch {
		case !strings.HasPrefix(l, "|"):
			col = -1
		case col < 0:
			col = slices.IndexFunc(cells, func(c string) bool { return strings.TrimSpace(c) == "Licence as verified" })
		case col < len(cells):
			for _, m := range backticked.FindAllStringSubmatch(cells[1], -1) {
				out[m[1]] = strings.TrimSpace(cells[col])
			}
		}
	}
	return out
}
