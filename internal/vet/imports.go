// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const modPath = "github.com/mutex-solutions/aiops-platform"

// Document references cited in every report line (file:line of docs/architecture
// and docs/adr at the time of writing; the text of the rule is what counts).
const (
	docKernel   = "07-c4-plugin-sdk.md:27"
	docDef      = "07-c4-plugin-sdk.md:28"
	docSDKPkg   = "07-c4-plugin-sdk.md:29"
	docPlugin   = "07-c4-plugin-sdk.md:34,46; 08-profiles-roadmap-adrs.md:1255"
	docContrib  = "07-c4-plugin-sdk.md:35,46; ADR-044, addition of 2026-12-23 (S6a)"
	docExample  = "07-c4-plugin-sdk.md:36,42"
	docBoot     = "07-c4-plugin-sdk.md:37-38; 08-profiles-roadmap-adrs.md:1254"
	docU2       = "ADR-054 decision 13"
	docFake     = "07-c4-plugin-sdk.md:33,47; 08-profiles-roadmap-adrs.md:1258"
	docLink     = "ADR-060 decision 28; ADR-059 decision 9"
	docMain     = "ADR-061 decision 28"
	docTools    = "ADR-061 decision 21; ADR-044, Consequences"
	docModZip   = "ADR-044, Consequences; the owner's decision of 2026-11-24"
	docRemote   = "07-c4-plugin-sdk.md:32; ADR-054 decision 57"
	docGuard    = "07-c4-plugin-sdk.md §1.1; ADR-065, addition of 2026-12-23 (T04)"
	docReadtool = "07-c4-plugin-sdk.md §1.1; ADR-053 decision 28"
	docGate     = "07-c4-plugin-sdk.md §1.1; ADR-066 decision 5"
	docInProc   = "ADR-054 decisions 56 and 57; ADR-041 decision 28"
	docTestdata = "ADR-054 decision 40; ADR-060 decision 22"
	docLab      = "08-profiles-roadmap-adrs.md section 4; ADR-027 decision 1"
)

// toolbox are the packages that aiopsctl alone links and hands to boot (ADR-061
// decision 21): plugingen, the import analyzer and plugin vet, the suites, the runner
// of the suite binaries it embeds (ADR-060 decision 46) and the templates, the
// builder, the launcher of aiopsctl, and the part that runs the container runtime
// (ADR-047 decision 38), with the runner of the binary that drives a remote process,
// which holds the Unix dial (ADR-044 decisions 32 and 45); builderLibs are the modules
// that only the builder links (ADR-044, Consequences). go-spew, which the classifier links too, is not
// among them: the client of the Kubernetes API brings it into a server binary (ADR-044, addition of
// 2026-12-24).
var (
	toolbox = []string{"internal/plugingen", "internal/vet", "internal/authoring", "internal/packsuite", "templates", "internal/builder", "internal/aiopsctl",
		"internal/container", "internal/remotesuite"}
	builderLibs = []string{"golang.org/x/tools", "github.com/google/licenseclassifier/v2", "github.com/sergi/go-diff"}
)

func isToolbox(p string) bool {
	for _, t := range toolbox {
		if hasPath(p, modPath+"/"+t) {
			return true
		}
	}
	for _, m := range builderLibs {
		if hasPath(p, m) {
			return true
		}
	}
	return false
}

// isModuleZip reports a package of golang.org/x/mod that the module zip of the toolbox
// links, which enters no server binary: every package of the module but semver and
// sumdb/note, which sigstore-go links into both binaries (ADR-047 decision 4).
func isModuleZip(p string) bool {
	return hasPath(p, "golang.org/x/mod") && p != "golang.org/x/mod/semver" && p != "golang.org/x/mod/sumdb/note"
}

// bootDefs are the only definitions boot/ and loader/ may import.
var bootDefs = []string{"launch", "loader", "composition"}

// Upstream is what the import boundary U2 reads of an entry of the upstream register
// tools/upstream-components.yaml (ADR-054 decisions 3 and 13): the modules the upstream
// publishes, and where they may be imported, the directories of its plugins and its
// importers. The other clause of U2, the require lists of the SDK modules, is the
// modfile check.
type Upstream struct {
	ID        string
	Modules   []string
	Plugins   []string
	Importers []ImportDir
}

// ImportDir is an importer of an entry: a directory, or with Tests the test files of
// one (ADR-060 decision 41).
type ImportDir struct {
	Dir   string
	Tests bool
}

// ReadRegister reads the entries of the upstream register at path.
func ReadRegister(path string) ([]Upstream, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r struct{ Entries []Upstream }
	if err := yaml.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return r.Entries, nil
}

// upstreamReason is U2 for the import imp, from outside the repository, of the file
// rel: the entry whose modules hold imp, by the longest module path, lists the
// directory of rel among its plugins or its importers. A module in no entry fails, so
// a module of another project that an entry brings in is imported only once it has an
// entry of its own (ADR-054 decision 18).
func upstreamReason(reg []Upstream, rel, imp string) string {
	var e *Upstream
	n := 0
	for i := range reg {
		for _, m := range reg[i].Modules {
			if hasPath(imp, m) && len(m) > n {
				e, n = &reg[i], len(m)
			}
		}
	}
	if e == nil {
		return "U2: its module is in no entry's modules of the upstream register (" + docU2 + ")"
	}
	for _, p := range e.Plugins {
		if hasPath(rel, "plugins/"+path.Base(p)) {
			return ""
		}
	}
	for _, i := range e.Importers {
		if hasPath(rel, i.Dir) && (!i.Tests || strings.HasSuffix(rel, "_test.go")) {
			return ""
		}
	}
	return "U2: imported outside the plugins and importers of its register entry " + e.ID + " (" + docU2 + ")"
}

// fakeHomes may import a fake or testkit package from non-test files: the fakes
// and suites themselves, the testkit, test trees, the mount of the sql suite, and the
// aiopsctl check runner, which carries the fakes by design (07-c4-plugin-sdk.md:33,
// 01-c1-system-context.md:279).
var fakeHomes = []string{"sdk/def/", "sdk/testkit/", "test/", "cmd/aiopsctl/", sqlSite + "/"}

// sqlSite mounts the provider pair of the sql keys for their suite, which the tests of
// those two plugins alone import (ADR-064 decision 8, its note of 2026-12-22).
const sqlSite = "internal/sqlsite"

// slackReplay plays the workspace behind chat-surface-slack, for the tests of that plugin and for the
// replay of its bundle over real rows (ADR-066, the addition on the Slack bundle).
const slackReplay = "internal/slackreplay"

// oncallReplay plays the engine behind on-call-provider-external, for the tests of that plugin and for the
// replay of its bundle over real rows (ADR-055, the external provider as built).
const oncallReplay = "internal/oncallreplay"

// harnessReplay plays the process behind harness-external, for the tests of that plugin and for the replay of
// its bundle over real rows (ADR-003, as built).
const harnessReplay = "internal/harnessreplay"

// farEnd reports whether imp is one of those packages in a test of a plugin directory that it is for.
func farEnd(name string, test bool, imp string) bool {
	return test && ((name == "sql-postgres" || name == "sql-platform") && imp == modPath+"/"+sqlSite || name == "chat-surface-slack" && imp == modPath+"/"+slackReplay ||
		name == "on-call-provider-external" && imp == modPath+"/"+oncallReplay || name == "harness-external" && imp == modPath+"/"+harnessReplay)
}

func isStd(p string) bool { return !strings.Contains(strings.SplitN(p, "/", 2)[0], ".") }

func hasPath(p, prefix string) bool { return p == prefix || strings.HasPrefix(p, prefix+"/") }

func isKernel(p string) bool    { return hasPath(p, modPath+"/sdk/kernel") }
func isTestkit(p string) bool   { return hasPath(p, modPath+"/sdk/testkit") }
func isSDKPlugin(p string) bool { return hasPath(p, modPath+"/sdk/plugin") }
func isGate(p string) bool      { return hasPath(p, modPath+"/sdk/gate") }
func isGuard(p string) bool     { return hasPath(p, modPath+"/sdk/guard") }
func isReadtool(p string) bool  { return hasPath(p, modPath+"/sdk/readtool") }
func isEntity(p string) bool    { return hasPath(p, modPath+"/sdk/entity") }
func isRemote(p string) bool    { return hasPath(p, modPath+"/sdk/remote") }
func isHost(p string) bool      { return hasPath(p, modPath+"/sdk/remotehost") }

// isAPI says whether p is the generated Go of an API of the server, which a plugin serves or calls:
// messages, and nothing of the remote protocol (ADR-068 decision 35).
func isAPI(p string) bool { return hasPath(p, modPath+"/sdk/remote/api") }

// remoteLib says whether p is the root package of sdk/remote, v0, handshake or kernelside.
func remoteLib(p string) bool {
	return slices.Contains([]string{"", "/v0", "/handshake", "/kernelside"}, strings.TrimPrefix(p, modPath+"/sdk/remote"))
}

func isFakePath(p string) bool {
	if isTestkit(p) {
		return true
	}
	for _, s := range strings.Split(p, "/") {
		if s == "fake" {
			return true
		}
	}
	return false
}

// pgxDef reports whether imp is pgx v5 and rel is a file of the SQL driver, its fake or
// its conformance suite, the only places of sdk/def that may import pgx (ADR-064
// decisions 8 and 22). The root sdk/def/sql/v0 package declares Tx and imports no
// driver.
func pgxDef(rel, imp string) bool {
	if !hasPath(imp, "github.com/jackc/pgx/v5") {
		return false
	}
	return hasPath(rel, "sdk/def/sql/v0/driver") || hasPath(rel, "sdk/def/sql/v0/fake") || hasPath(rel, "sdk/def/sql/v0/conformance")
}

// isDef reports whether p is under sdk/def, or under one of the named definitions.
func isDef(p string, names ...string) bool {
	if len(names) == 0 {
		return hasPath(p, modPath+"/sdk/def")
	}
	for _, n := range names {
		if hasPath(p, modPath+"/sdk/def/"+n) {
			return true
		}
	}
	return false
}

// importReasons returns one reason per rule that the import breaks. rel is the
// slash path of the file below the repository root, and main says that the file is of a
// main package. An import from outside the repository is U2's to judge in boot/, in a
// plugin and in the two remote modules; the other rules refuse it whatever the register
// lists.
func importReasons(rel string, test, main bool, imp string, reg []Upstream) []string {
	var out []string
	std := isStd(imp)
	third := !std && !hasPath(imp, modPath)
	add := func(rule, doc string) { out = append(out, rule+" ("+doc+")") }
	seg := strings.Split(rel, "/")
	tk := test && isTestkit(imp)
	if test && imp == modPath+"/"+path.Dir(rel) {
		return nil // an external test of the package in its own directory, as plugingen writes
	}
	// The go command builds a package under testdata once a file imports it, and no walk
	// of make check reads one, so its code would pass every rule unread.
	if slices.Contains(strings.Split(imp, "/"), "testdata") {
		add("no import of a package under testdata, which go builds once imported and no check reads, tests included", docTestdata)
	}
	switch {
	case hasPath(rel, "sdk/kernel"):
		if !std {
			add("sdk/kernel imports the standard library only, tests included", docKernel)
		}
	case hasPath(rel, "sdk/def"):
		if !(std || isKernel(imp) || isDef(imp) || isGate(imp) || isEntity(imp) || tk || pgxDef(rel, imp)) {
			add("sdk/def imports the standard library, sdk/kernel, sdk/entity and, to declare a gate, sdk/gate only (sdk/testkit too in tests, and pgx v5 in the SQL driver, its fake and its conformance suite)", docDef)
		}
	case hasPath(rel, "sdk/plugin"):
		if !(std || isKernel(imp) || isDef(imp) || isSDKPlugin(imp) || tk) {
			add("sdk/plugin imports the standard library, sdk/kernel and sdk/def only (sdk/testkit too in tests)", docSDKPkg)
		}
	case hasPath(rel, "sdk/gate"):
		if !(std || isKernel(imp) || isDef(imp) || tk) {
			add("sdk/gate imports the standard library, sdk/kernel and sdk/def only (sdk/testkit too in tests)", docGate)
		}
	case hasPath(rel, "sdk/guard"):
		if !(std || tk) {
			add("sdk/guard imports the standard library only (sdk/testkit too in tests)", docGuard)
		}
	case hasPath(rel, "sdk/readtool"):
		if !(std || isKernel(imp) || isDef(imp) || tk) {
			add("sdk/readtool imports the standard library, sdk/kernel and sdk/def only (sdk/testkit too in tests)", docReadtool)
		}
	case hasPath(rel, "sdk/remote"):
		// The cross tests of the kernel side run it against sdk/remotehost.
		host := test && hasPath(rel, "sdk/remote/kernelside") && isHost(imp)
		if !(std || isKernel(imp) || isDef(imp) || isEntity(imp) || isRemote(imp) || host || third || tk) {
			add("sdk/remote imports the standard library, sdk/kernel, sdk/def, sdk/entity, its own module and the upstream modules the register lists it for only (sdk/testkit too in tests, sdk/remotehost in the tests of the kernel side); nothing from sdk/plugin, boot, loader, plugins, cmd, internal or another root-module package", docRemote)
		}
	case hasPath(rel, "sdk/remotehost"):
		if !(std || isKernel(imp) || isDef(imp) || isEntity(imp) || isGate(imp) || isRemote(imp) || isHost(imp) || third || tk) {
			add("sdk/remotehost imports the standard library, sdk/kernel, sdk/def, sdk/entity, sdk/gate, sdk/remote, its own module and the upstream modules the register lists it for only (sdk/testkit too in tests); nothing from sdk/plugin, boot, loader, plugins, cmd, internal or another root-module package", docRemote)
		}
	case hasPath(rel, "boot"):
		if !(std || isKernel(imp) || isDef(imp, bootDefs...) || third || tk) {
			add("boot imports the standard library, sdk/kernel, sdk/def/{launch,loader,composition} and the upstream modules the register lists it for only; nothing from plugins, loader, cmd, test, dist", docBoot)
		}
	case hasPath(rel, "loader"):
		if !(std || isKernel(imp) || isDef(imp, bootDefs...) || tk) {
			add("loader imports the standard library, sdk/kernel and sdk/def/{launch,loader,composition} only; nothing from plugins, boot, cmd, test, dist", docBoot)
		}
	case hasPath(rel, "plugins") && len(seg) > 2:
		// The proxy plugin imports the module sdk/remote, the generated adapters among it,
		// tests included, and never sdk/remotehost (ADR-054 decision 57; ADR-063 decisions 9
		// and 11).
		proxy := seg[1] == "remote" && (remoteLib(imp) || hasPath(imp, modPath+"/sdk/remote/def"))
		if !(std || isKernel(imp) || isDef(imp) || isSDKPlugin(imp) || isGate(imp) || isGuard(imp) || isReadtool(imp) || isEntity(imp) || hasPath(imp, modPath+"/plugins/"+seg[1]) || isAPI(imp) || proxy || farEnd(seg[1], test, imp) || third || tk) {
			add("a plugin imports the SDK, the messages of an API under sdk/remote/api, its own packages and the upstream modules the register lists it for only, the proxy plugin plugins/remote also the module sdk/remote but not sdk/remotehost, and the tests of sql-postgres and sql-platform also internal/sqlsite those of chat-surface-slack internal/slackreplay and those of on-call-provider-external internal/oncallreplay; never another plugin, boot, loader, cmd, test, dist", docPlugin)
		}
	case hasPath(rel, "contrib") && len(seg) > 2:
		if !(std || isKernel(imp) || isDef(imp) || isSDKPlugin(imp) || hasPath(imp, modPath+"/contrib/"+seg[1]) || third || tk) {
			add("a contrib module imports the SDK, its own packages and the upstream modules the register lists it for only; never plugins/, another contrib module or the root module", docContrib)
		}
	case hasPath(rel, "examples"):
		// The tests, and the list examples/examples.go that the definition lint reads,
		// may also import the other examples. The main package of a remote example,
		// examples/<name>/cmd/<name>/, also imports sdk/remotehost and the generated
		// adapters, its tests included (07 §1.1 and its note of 2026-12-01; G3-D15).
		own := len(seg) > 2 && hasPath(imp, modPath+"/examples/"+seg[1])
		all := (test || rel == "examples/examples.go") && hasPath(imp, modPath+"/examples")
		remote := main && len(seg) == 5 && seg[2] == "cmd" && (isHost(imp) || hasPath(imp, modPath+"/sdk/remote/def"))
		if !(std || isKernel(imp) || isDef(imp) || isSDKPlugin(imp) || isGate(imp) || isGuard(imp) || isReadtool(imp) || isEntity(imp) || own || all || remote || tk) {
			add("an example imports the SDK and its own packages only (the other examples too in tests and in examples/examples.go, and the main package of a remote example at cmd/<name>/ also sdk/remotehost and sdk/remote/def/<name>/v<N>); never internal, a plugin, boot, loader, cmd, test, dist", docExample)
		}
	default:
		// Every package outside the two remote modules is in-process code: cmd/,
		// internal/, test/, tools/, dist/, templates/, the root package and the SDK
		// packages that have no row of their own (ADR-054 decision 57). The wire directory
		// of the tests imports the root package of sdk/remote, v0, handshake and kernelside,
		// and a main package there, a remote test plugin, also sdk/remotehost and the
		// generated adapters (decisions 56 and 57, their notes of 2026-12-01 and 2026-12-05).
		// The runner of the binary that drives a remote process imports those four and the
		// generated adapters, and never sdk/remotehost (ADR-044 decisions 32 and 45).
		plugin := main && (isHost(imp) || hasPath(imp, modPath+"/sdk/remote/def"))
		suite := hasPath(rel, "internal/remotesuite") && (remoteLib(imp) || hasPath(imp, modPath+"/sdk/remote/def"))
		if (isRemote(imp) || isHost(imp)) && !(hasPath(rel, "test/remotewire") && (remoteLib(imp) || plugin)) && !suite {
			add("in-process code imports neither sdk/remote nor sdk/remotehost, tests included; test/remotewire imports the root package of sdk/remote, v0, handshake and kernelside, and a main package there also sdk/remotehost and sdk/remote/def/<name>/v<N>; internal/remotesuite those four and sdk/remote/def/<name>/v<N>", docInProc)
		}
	}
	if hasPath(imp, modPath+"/lab") && !hasPath(rel, "lab") {
		add("nothing outside lab/ imports it, tests included, since nothing of the lab ships", docLab)
	}
	if !test && imp == modPath+"/"+sqlSite {
		add("only a test imports internal/sqlsite", docFake)
	}
	if !test && imp == modPath+"/"+slackReplay {
		add("only a test imports internal/slackreplay", docFake)
	}
	if !test && imp == modPath+"/"+oncallReplay {
		add("only a test imports internal/oncallreplay", docFake)
	}
	if !test && imp == modPath+"/"+harnessReplay {
		add("only a test imports internal/harnessreplay", docFake)
	}
	if hasPath(rel, "cmd") && isDef(imp, "commands", "operations") {
		add("no command code in a main: a package under cmd/ imports neither sdk/def/commands nor sdk/def/operations, tests included; every command is a row", docMain)
	}
	if third {
		if r := upstreamReason(reg, rel, imp); r != "" {
			out = append(out, r)
		}
	}
	if !test && isFakePath(imp) {
		ok := false
		for _, h := range fakeHomes {
			ok = ok || strings.HasPrefix(rel, h)
		}
		if !ok {
			add("no fake or sdk/testkit package in a non-test file outside sdk/def, sdk/testkit, test/, cmd/aiopsctl and internal/sqlsite", docFake)
		}
	}
	return out
}

// TableReasons returns the rules of the import boundary table of 07 §1.1 that a non-test
// file at the repository path rel breaks by importing the package of the repository at
// the import path imp. The clause of U2 over .proto files, which is code of tools/ alone,
// applies the table to the directories of the importing and the imported file (ADR-054
// decision 39).
func TableReasons(rel, imp string) []string { return importReasons(rel, false, false, imp, nil) }

// pluginLayout reports a non-test Go file of a plugin that is neither plugin.go
// nor under internal/ (07-c4-plugin-sdk.md:46).
func pluginLayout(rel string) string {
	seg := strings.Split(rel, "/")
	if len(seg) < 3 || seg[0] != "plugins" || seg[2] == "internal" || (len(seg) == 3 && seg[2] == "plugin.go") {
		return ""
	}
	return "everything of a plugin but plugin.go is under internal/ (" + docPlugin + ")"
}

// walkGo calls fn with each Go file under root, by its path and its slash path relative
// to root, outside the directories of skipDirs; top, unless it is empty, is the root of
// the repository, whose directory .claude it skips too.
func walkGo(root, top string, fn func(p, rel string, test bool) error) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || top != "" && p == filepath.Join(top, ".claude")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		return fn(p, filepath.ToSlash(rel), strings.HasSuffix(p, "_test.go"))
	})
}

// Boundary applies the import boundary table, U2 with the upstream register of the tree
// of the root module at root, tools/upstream-components.yaml, and the layout rule to
// every Go file under each directory dirs of that tree, each file by its path in it: what
// Imports checks of the files, which a release build runs on the source of each package
// of its module table (ADR-060 decision 22). It fails with every violation.
func Boundary(root string, dirs []string) error {
	reg, err := ReadRegister(filepath.Join(root, "tools", "upstream-components.yaml"))
	var bad []string
	if err == nil {
		bad, err = boundary(root, dirs, reg)
	}
	if err == nil && len(bad) > 0 {
		err = fmt.Errorf("import boundary violations:\n%s", strings.Join(bad, "\n"))
	}
	return err
}

// boundary returns the violations of the files under dirs of root, sorted (Boundary).
func boundary(root string, dirs []string, reg []Upstream) ([]string, error) {
	var bad []string
	for _, dir := range dirs {
		err := walkGo(filepath.Join(root, dir), root, func(p, rel string, test bool) error {
			rel = path.Join(filepath.ToSlash(dir), rel)
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly|parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			if m := pluginLayout(rel); m != "" && !test {
				bad = append(bad, fmt.Sprintf("%s:1: %s", rel, m))
			}
			// Under examples/ a main is that of a remote example only at the directory that
			// the entrypoint of its plugin.yaml names (remoteMain).
			main := f.Name.Name == "main"
			if seg := strings.Split(rel, "/"); main && seg[0] == "examples" && len(seg) > 2 {
				main = remoteMain(filepath.Join(root, "examples", seg[1])) == path.Dir(strings.Join(seg[2:], "/"))
			}
			for _, im := range f.Imports {
				imp, _ := strconv.Unquote(im.Path.Value)
				for _, r := range importReasons(rel, test, main, imp, reg) {
					bad = append(bad, fmt.Sprintf("%s:%d: imports %s: %s", rel, fset.Position(im.Pos()).Line, imp, r))
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(bad)
	return bad, nil
}

// ListDeps returns the import paths in the dependency closure of pkg.
type ListDeps func(root, pkg string) ([]string, error)

func GoListDeps(root, pkg string) ([]string, error) {
	cmd := exec.Command("go", "list", "-deps", pkg)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -deps %s: %w", pkg, err)
	}
	return strings.Fields(string(out)), nil
}

// Imports applies the import boundary table and U2, with the entries reg of the
// upstream register, to every Go file under root; the fake rule, the toolbox rule and
// the rule of the module zip to the dependency closure of each server binary, cmd/aiops
// and from S6a cmd/aiops-contrib;
// and the link guard of ADR-060 decision 28,
// no package under test/ or examples/, and the guard of ADR-044 decision 37, no package of
// sdk/remotehost, to the closures of those and of cmd/aiopsctl, each where the command
// exists.
func Imports(root string, reg []Upstream, list ListDeps) error {
	bad, err := boundary(root, []string{"."}, reg)
	if err != nil {
		return err
	}
	for _, bin := range []string{"aiops", "aiops-contrib", "aiopsctl"} {
		server := bin != "aiopsctl"
		if st, e := os.Stat(filepath.Join(root, "cmd", bin)); e != nil || !st.IsDir() {
			fmt.Printf("imports: cmd/%s does not exist; its closure check skipped\n", bin)
			continue
		}
		deps, err := list(root, "./cmd/"+bin)
		if err != nil {
			return err
		}
		sort.Strings(deps)
		for _, d := range deps {
			if server && isFakePath(d) {
				bad = append(bad, fmt.Sprintf("cmd/%s: dependency closure contains %s: no fake or sdk/testkit package in a server binary (%s)", bin, d, docFake))
			}
			if server && isToolbox(d) {
				bad = append(bad, fmt.Sprintf("cmd/%s: dependency closure contains %s: no part of the toolbox in a server binary (%s)", bin, d, docTools))
			}
			if server && isModuleZip(d) {
				bad = append(bad, fmt.Sprintf("cmd/%s: dependency closure contains %s: no package of golang.org/x/mod in a server binary but semver and sumdb/note, which sigstore-go links; the module zip is the toolbox's (%s)", bin, d, docModZip))
			}
			if isHost(d) {
				bad = append(bad, fmt.Sprintf("cmd/%s: dependency closure contains %s: no package of sdk/remotehost in a server binary or cmd/aiopsctl (%s; ADR-044 decision 37)", bin, d, docInProc))
			}
			if hasPath(d, modPath+"/test") || hasPath(d, modPath+"/examples") {
				bad = append(bad, fmt.Sprintf("cmd/%s: dependency closure contains %s: no package under test/ or examples/ in a server binary or cmd/aiopsctl (%s)", bin, d, docLink))
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("import boundary violations:\n%s", strings.Join(bad, "\n"))
	}
	return nil
}
