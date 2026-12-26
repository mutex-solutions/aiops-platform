// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// rootModule is the path of the root module, whose modules a release builds.
const rootModule = "github.com/mutex-solutions/aiops-platform"

// Manifest is what a signed distribution manifest records of one build (ADR-060
// decision 20): the package graph of the server's main package, the detected licence
// of each of its modules, the pins of the build, the release's bindings, what a site
// added to them, and the licences the site accepts.
type Manifest struct {
	Graph    []Package
	Licences map[string]string
	Pins     []boot.DistPin
	Release  boot.DistManifest
	Site     boot.DistManifest
	Accept   []string
	Attested map[string]string // a site's build: the release's statement of each first-party plugin, by id
	Ran      Ran               // the suites that ran on each first-party plugin, or on each site plugin of smoke and verify
	Contrib  []string          // the contrib modules of the release, whose plugins it attests as the first-party ones
}

// Write returns the manifest as boot reads it (boot.ReadDistribution): the module table
// is each package of the graph that holds a plugin.yaml, with that manifest byte for
// byte and the statement of a first-party plugin, Attested or from Ran, or of a site
// plugin of Ran; it refuses an id that two packages declare, and an id under aiops/ or
// contrib/, the owners reserved to the release pipeline, of a package outside the
// modules it builds (08:402): contrib/<name> is of the module contrib/<name> of the
// repository alone, where Contrib names it, and that module declares no other id; a consumer
// binding of contrib/<name> is that of a binary that links the module; the
// modules are those of the graph with their detected
// licences, a module of the repository replaced by a directory with no version and no
// sum (ADR-020 decision 28); serves is plugingen's for the definitions in the graph, with
// the protocol majors of sdk/remote where the graph holds its kernel side (remoteMajors);
// the pins are sorted, with the toolchain module's.
func (m Manifest) Write() ([]byte, error) {
	doc := distDoc{DistVersion: 1, Plugins: map[string]distPlugin{}, Bindings: bindingsDoc(m.Release), Packages: []string{},
		AcceptLicenses: slices.Sorted(slices.Values(m.Accept))}
	if s := bindingsDoc(m.Site); len(s.Providers)+len(s.Consumers)+len(s.SealedHooks)+len(s.Required.Keys)+len(s.Required.Rows) > 0 {
		doc.Site = &s
	}
	var defs []plugingen.Definition
	for _, p := range m.Graph {
		if p.Standard {
			continue
		}
		doc.Packages = append(doc.Packages, p.ImportPath)
		if src, err := os.ReadFile(filepath.Join(p.Dir, "definition.yaml")); err == nil {
			d, err := plugingen.ParseDefinition(p.ImportPath, src)
			if err != nil {
				return nil, err
			}
			defs = append(defs, d)
		}
		if src, err := os.ReadFile(filepath.Join(p.Dir, "plugin.yaml")); err == nil {
			man, err := boot.ReadManifest(p.ImportPath+"/plugin.yaml", src, boot.ManifestStrict)
			if err != nil {
				return nil, err
			}
			owner, _, _ := strings.Cut(man.ID, "/")
			name, contrib := strings.CutPrefix(p.Module.Path, contribModules)
			reserved := owner == "aiops" && !slices.Contains(sdkModules, p.Module.Path) ||
				owner == "contrib" && !(slices.Contains(m.Contrib, p.Module.Path) && man.ID == "contrib/"+name)
			switch have, dup := doc.Plugins[man.ID]; {
			case dup:
				return nil, fmt.Errorf("the id %s is declared by %s and by %s", man.ID, have.Package, p.ImportPath)
			case reserved:
				return nil, fmt.Errorf("%s declares the id %s: the owner %s is reserved to the artifacts the release pipeline builds, contrib/<name> to the module %s<name>, and its module %s is outside the release or is another (08:402)", p.ImportPath, man.ID, owner, contribModules, p.Module.Path)
			case contrib && owner != "contrib":
				return nil, fmt.Errorf("%s declares the id %s, and the id of the contrib module %s is contrib/%s", p.ImportPath, man.ID, p.Module.Path, name)
			}
			doc.Plugins[man.ID] = distPlugin{Package: p.ImportPath, Manifest: string(src), man: man, firstParty: p.Module.Path == rootModule || contrib, Attestation: m.Attested[man.ID]}
		}
	}
	// The release input binds a contrib consumer for aiops-contrib, and aiops links none: boot
	// stops on a binding of a plugin that its table lacks (03 section 8.1).
	for key, ids := range doc.Bindings.Consumers {
		doc.Bindings.Consumers[key] = slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			return strings.HasPrefix(id, "contrib/") && doc.Plugins[id].Package == ""
		})
	}
	slices.Sort(doc.Packages)
	mods := modulesOf(m.Graph)
	for _, path := range sortedKeys(mods) {
		mod := mods[path]
		e := distModule{Path: path, Licence: m.Licences[path]}
		switch {
		case mod.Replace != nil && (path == rootModule || strings.HasPrefix(path, rootModule+"/")) && mod.Replace.Version == "":
			e.Replace = &goModule{Path: mod.Replace.Path}
		case mod.Replace != nil:
			return nil, fmt.Errorf("module %s is replaced outside this repository", path)
		default:
			e.Version, e.Sum = mod.Version, mod.Sum
		}
		if e.Licence == "" {
			return nil, fmt.Errorf("module %s has no detected licence", path)
		}
		doc.Modules = append(doc.Modules, e)
	}
	for _, p := range m.Pins {
		doc.Pins = append(doc.Pins, distPin{Path: p.Path, Version: p.Version, Sum: p.Sum, GoMod: p.GoMod, Release: p.Release, Unchecked: p.Unchecked})
	}
	slices.SortFunc(doc.Pins, func(a, b distPin) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Version, b.Version)) })
	majors, err := remoteMajors(m.Graph)
	if err != nil {
		return nil, err
	}
	doc.Serves = plugingen.Serves(defs, majors...)
	for id, p := range doc.Plugins {
		if (p.firstParty || m.Ran[p.Package] != nil) && p.Attestation == "" {
			// plugin check runs the suites of every plugin of the root module, and no job but
			// this one those of a contrib module. A provider owes the guard half, also of a suite
			// that is not split and records both, and a contribution the obligations.
			if strings.HasPrefix(p.Package, contribModules) && m.Ran != nil {
				for half, keys := range map[string][]boot.ManifestKey{"guard": p.man.Provides, "obligations": p.man.Registers} {
					for name, sd := range feeds(keys, doc.Serves) {
						if sd.Suite > 0 && !slices.Contains(m.Ran[p.Package][name], half) {
							return nil, fmt.Errorf("%s: the %s half of the suite of %s did not run on it: a contrib plugin is attested by the guard half of each definition that it provides and by the obligations half of each that it registers with, and its tests hold none that ran whole and passed", id, half, name)
						}
					}
				}
			}
			p.Attestation = statement(p.man, []byte(p.Manifest), doc.Serves, m.Ran[p.Package])
			doc.Plugins[id] = p
		}
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// remoteMajors returns the protocol majors that a binary of graph speaks (ADR-044
// decision 35): none unless the graph holds the kernel side of the protocol, and then
// what Majors of the root package of sdk/remote in the graph declares, read from the
// files of that package. The builder holds no list of its own.
func remoteMajors(graph []Package) ([]int, error) {
	const remote = rootModule + "/sdk/remote"
	if !slices.ContainsFunc(graph, func(p Package) bool { return p.ImportPath == remote+"/kernelside" }) {
		return nil, nil
	}
	i := slices.IndexFunc(graph, func(p Package) bool { return p.ImportPath == remote })
	if i < 0 {
		return nil, fmt.Errorf("the graph holds %s/kernelside and not %s, which declares the majors it speaks", remote, remote)
	}
	return plugingen.Majors(graph[i].Dir)
}

// Distribution returns the signed distribution manifest of the binary whose main
// package is main, built by g in the repository, with the bindings and the required set
// of the release input dist.yaml (ADR-060 decisions 20 and 28): the manifest that
// cmd/aiops and the test binary embed, which the parity check of make check holds to
// this function. Its licences are those the scan detects, its pins the go.sum lines of
// the modules of the graph and the toolchain module's, and the statement of each
// first-party plugin names the suites that its tests ran here (suitesRan).
func Distribution(ctx context.Context, g Go, main string, input []byte) ([]byte, error) {
	return distribution(ctx, g, main, input, nil, nil)
}

// ContribDistribution returns the signed distribution manifest of aiops-contrib, the
// binary whose main package is main, built by g in the repository from the release input
// dist.yaml and the contrib input that extends it, on release, the manifest that
// Distribution writes of aiops from that input: each first-party plugin keeps the statement
// it has there, and the suites of each contrib module run in that module.
func ContribDistribution(ctx context.Context, g Go, main string, input, contrib, release []byte) ([]byte, error) {
	mods, err := ReadContrib(contrib)
	if err != nil {
		return nil, err
	}
	d, err := boot.ReadDistribution("the manifest of aiops", release)
	if err != nil {
		return nil, err
	}
	attested := map[string]string{}
	for id, p := range d.Plugins {
		attested[id] = string(p.Attestation)
	}
	return distribution(ctx, g, main, input, mods, attested)
}

// distribution is Distribution, and with attested, the statements of aiops by plugin id,
// ContribDistribution on the contrib modules.
func distribution(ctx context.Context, g Go, main string, input []byte, contrib []string, attested map[string]string) ([]byte, error) {
	release, err := boot.ParseDist("dist.yaml", input)
	if err != nil {
		return nil, err
	}
	pkgs, err := Graph(ctx, g, main)
	if err != nil {
		return nil, err
	}
	var linked []Package
	for _, p := range pkgs {
		if !p.Standard {
			linked = append(linked, p)
		}
	}
	l, err := ScanLicences(linked)
	if err != nil {
		return nil, err
	}
	m := Manifest{Graph: pkgs, Licences: l.Modules, Release: release, Contrib: contrib, Attested: attested, Ran: Ran{},
		Pins: []boot.DistPin{{Path: Toolchain, Version: ToolchainVersion, Sum: ToolchainSum}}}
	for _, path := range sortedKeys(modulesOf(pkgs)) {
		if mod := modulesOf(pkgs)[path]; mod.Version != "" && mod.Replace == nil {
			m.Pins = append(m.Pins, boot.DistPin{Path: path, Version: mod.Version, Sum: mod.Sum, GoMod: mod.GoModSum})
		}
	}
	if attested == nil {
		contrib = append(contrib, rootModule)
	}
	for _, path := range contrib {
		mod, ok := modulesOf(pkgs)[path]
		if !ok {
			return nil, fmt.Errorf("%s links no package of %s, which its input lists", main, path)
		}
		if path != rootModule {
			g.Dir = mod.Dir // its own go.mod and go.sum hold what its tests need
		}
		maps.Copy(m.Ran, g.Suites) // the manifest names those of its plugins alone
		ran, err := suitesRan(ctx, g, io.Discard, "", slices.DeleteFunc(slices.Clone(pkgs), func(p Package) bool { return p.Module.Path != path || g.Suites[p.ImportPath] != nil }))
		if err != nil {
			return nil, err
		}
		maps.Copy(m.Ran, ran)
		if g.Suites != nil {
			maps.Copy(g.Suites, ran)
		}
	}
	return m.Write()
}

var contribName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// ReadContrib reads dist/contrib.yaml, the release input of aiops-contrib beside the
// release input dist.yaml, whose modules, bindings and required set it extends unchanged,
// and returns the Go modules under contrib/ that it adds, in its order:
//
//	extends: dist.yaml
//	contrib: [github.com/mutex-solutions/aiops-platform/contrib/<name>, ...]
//
// It refuses every other field: a contrib module changes no binding, no required set and
// no release pin, and takes no licence acceptance (08-profiles-roadmap-adrs.md L16 and
// section 4). A data pack under contrib/ has no module and no line here.
func ReadContrib(data []byte) ([]string, error) {
	var raw struct {
		Extends string   `yaml:"extends"`
		Contrib []string `yaml:"contrib"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		var te *yaml.TypeError
		if errors.As(err, &te) {
			for i, e := range te.Errors {
				te.Errors[i] = unknownField.ReplaceAllString(e, `contrib.yaml:$1: unknown field "$2": the contrib input names extends and contrib alone, changes no binding, no required set and no release pin, and accepts no licence (08 L16)`)
			}
			return nil, errors.New(strings.Join(te.Errors, "; "))
		}
		return nil, fmt.Errorf("contrib.yaml: %w", err)
	}
	if err := ended(dec); err != nil {
		return nil, fmt.Errorf("contrib.yaml: %w", err)
	}
	if raw.Extends != "dist.yaml" {
		return nil, fmt.Errorf("contrib.yaml: extends %q is not dist.yaml, the release input beside it", raw.Extends)
	}
	for i, m := range raw.Contrib {
		if name, ok := strings.CutPrefix(m, contribModules); !ok || !contribName.MatchString(name) {
			return nil, fmt.Errorf("contrib.yaml: %s is no module %s<name>", m, contribModules)
		}
		if slices.Contains(raw.Contrib[:i], m) {
			return nil, fmt.Errorf("contrib.yaml: the module %s is listed twice", m)
		}
	}
	return raw.Contrib, nil
}

// ContribRows holds bundle, the bundle.yaml of the contrib plugin id, to what a distribution
// ships of it: at least one row, each of that plugin, with roles, disabled and not required
// (08-profiles-roadmap-adrs.md section 4). It is written as a block list, since dist.Shipped
// puts it behind the items of another bundle.
func ContribRows(id string, bundle []byte) error {
	home := fstest.MapFS{"profiles/rows/profile.yaml": {Data: []byte("bundles: [rows]\n")},
		"bundles/rows/bundle.yaml": {Data: append([]byte("- insert: []\n"), bundle...)}}
	c, warns, err := boot.Compose(boot.Sources{Profile: "rows", Home: home, Bundles: home}, boot.Options{Server: true})
	if err == nil && len(c.Rows) == 0 {
		err = errors.New("it inserts no row")
	}
	for _, w := range warns { // a patch of another bundle's row, which would change the release
		err = errors.Join(err, errors.New(w.String()))
	}
	for _, r := range c.Rows {
		if r.Plugin != id || r.Enabled || r.Required {
			err = errors.Join(err, fmt.Errorf("the row %s of %s is enabled: %t, required: %t", r.ID, r.Plugin, r.Enabled, r.Required))
		}
	}
	if err != nil {
		return fmt.Errorf("bundle.yaml of %s: a contrib plugin ships rows of its own, each disabled and none required (08 section 4): %w", id, err)
	}
	return nil
}

// statement writes the conformance attestation of the plugin m of the module table,
// whose manifest is manifest as the table holds it: its subject is the digest of the
// manifest (ADR-020 decision 9); it names every definition of its requires, and of each
// it provides or contributes to the served suite revision with the halves that ran, the
// suites that ran on its package (ran), or revision 0 with no half for a definition with
// no suite (ADR-060 decisions 50, 55 and 56), the generated tests that did not run, and
// the runtime inproc, in which those suites ran, for every entry, aiops/remote among them
// (ADR-020 decisions 32 and 42).
func statement(m boot.Manifest, manifest []byte, serves plugingen.ServesData, ran map[string][]string) string {
	defs := map[string]operations.Attested{}
	for name, vs := range m.Requires.Definitions {
		defs[name] = operations.Attested{Version: vs[len(vs)-1]}
	}
	for name, sd := range feeds(slices.Concat(m.Provides, m.Registers), serves) {
		if sd.Suite == 0 || ran[name] != nil {
			defs[name] = operations.Attested{Version: defs[name].Version, Suite: &sd.Suite, Halves: ran[name]}
		}
	}
	sum := sha256.Sum256(manifest)
	return string(operations.Statement(m.ID, m.Version, hex.EncodeToString(sum[:]), defs, nil, ran[""], "inproc"))
}

// ended refuses what follows the document that dec decoded, since nothing would read it.
func ended(dec *yaml.Decoder) error {
	if err := dec.Decode(new(yaml.Node)); err != io.EOF {
		return errors.New("a file holds one YAML document")
	}
	return nil
}

// feeds returns, by name, the served definitions that own one of keys, those that a plugin
// provides or registers with.
func feeds(keys []boot.ManifestKey, serves plugingen.ServesData) map[string]plugingen.Served {
	out := map[string]plugingen.Served{}
	for name, served := range serves.Definitions {
		for _, sd := range served {
			if slices.ContainsFunc(keys, func(k boot.ManifestKey) bool {
				_, ok := sd.Classes[k.Key]
				return ok && fmt.Sprint(k.Major) == strings.SplitN(sd.Version, ".", 2)[0]
			}) {
				out[name] = sd
			}
		}
	}
	return out
}

// The document of Manifest.Write, in the field order of boot.Distribution.
type (
	distDoc struct {
		DistVersion    int                   `yaml:"distVersion"`
		Plugins        map[string]distPlugin `yaml:"plugins"`
		Modules        []distModule          `yaml:"modules"`
		Packages       []string              `yaml:"packages"`
		Pins           []distPin             `yaml:"pins"`
		Bindings       distBindings          `yaml:"bindings"`
		Site           *distBindings         `yaml:"site,omitempty"`
		AcceptLicenses []string              `yaml:"acceptLicenses,flow"`
		Serves         plugingen.ServesData  `yaml:"serves"`
	}
	distPlugin struct {
		Package     string `yaml:"package"`
		Manifest    string `yaml:"manifest"`
		Attestation string `yaml:"attestation,omitempty"`
		man         boot.Manifest
		firstParty  bool
	}
	goModule struct {
		Path    string `yaml:"path"`
		Version string `yaml:"version,omitempty"`
		Sum     string `yaml:"sum,omitempty"`
	}
	distModule struct {
		Path    string    `yaml:"path"`
		Version string    `yaml:"version,omitempty"`
		Sum     string    `yaml:"sum,omitempty"`
		Replace *goModule `yaml:"replace,omitempty"`
		Licence string    `yaml:"licence"`
	}
	distPin struct {
		Path      string `yaml:"path"`
		Version   string `yaml:"version"`
		Sum       string `yaml:"sum,omitempty"`
		GoMod     string `yaml:"gomod,omitempty"`
		Release   string `yaml:"release,omitempty"`
		Unchecked bool   `yaml:"unchecked,omitempty"`
	}
	distBindings struct {
		Providers   map[string][]string `yaml:"providers,omitempty"`
		Consumers   map[string][]string `yaml:"consumers,omitempty"`
		SealedHooks map[string][]string `yaml:"sealedHooks,omitempty"`
		Required    struct {
			Keys []string `yaml:"keys,flow"`
			Rows []string `yaml:"rows,flow"`
		} `yaml:"required"`
	}
)

func bindingsDoc(d boot.DistManifest) distBindings {
	m := func(bs []boot.Binding) map[string][]string {
		out := map[string][]string{}
		for _, b := range bs {
			out[b.Key] = b.Plugins
		}
		return out
	}
	var hooks []boot.Binding
	for _, h := range d.SealedHooks {
		hooks = append(hooks, boot.Binding{Key: h.Hook, Plugins: h.Plugins})
	}
	b := distBindings{Providers: m(d.Providers), Consumers: m(d.Consumers), SealedHooks: m(hooks)}
	b.Required.Keys, b.Required.Rows = d.RequiredKeys, d.RequiredRows
	return b
}

// pinOf returns the pin of path at version, the zero pin for none.
func pinOf(pins []boot.DistPin, path, version string) boot.DistPin {
	for _, p := range pins {
		if p.Path == path && p.Version == version {
			return p
		}
	}
	return boot.DistPin{}
}
