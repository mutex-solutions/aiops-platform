// SPDX-License-Identifier: Apache-2.0

// Package authoring is the part of the launcher's toolbox that only aiopsctl links and
// hands to boot (ADR-061 decision 21): plugingen, the import analyzer and plugin vet of
// internal/vet, the suites, the templates of plugin new and the scenarios, the module zip
// of plugin pack, and the data of the lints of step 1 of plugin check. aiops links none
// of it.
//
// The suites of a Go plugin run in the author's module through the Go toolchain, so the
// attestation names the suites that plugin check ran and not those an author's test
// happens to call (07-c4-plugin-sdk.md:1512). The suites and the scenario of a pack run
// from the test binaries that the release build compiles with the first-party plugins
// they run on, which the release aiopsctl embeds under suites/ and hands in as
// Tools.Suites, each a child process with the pack as input (ADR-060 decision 46;
// internal/packsuite); a binary built without them, as every aiopsctl built in the
// repository, answers launch.ErrNotCarried.
package authoring

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	_ "embed" // spdx.txt
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/internal/vet"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/templates"
)

const modPath = "github.com/mutex-solutions/aiops-platform"

// SPDXVersion is the version of the SPDX License List of spdx.txt.
const SPDXVersion = "3.29.0"

//go:embed spdx.txt
var spdxList string

// Tools are the parts of the toolbox that aiopsctl links.
type Tools struct {
	launch.NoTools
	SDK      string    // the version of the SDK modules that a template requires
	Suites   fs.FS     // the embedded binaries, suites/<definition>.test and suites/scenario-<name>.test; nil for none
	Signed   []byte    // the signed manifest this binary embeds, the release dist build builds on
	Progress io.Writer // where dist build prints, stderr in aiopsctl; nil drops it
	// Server is the server of the distribution of this binary, whose module table aiopsctl has too: the
	// connector scenario boots it (ADR-047 decision 97). With no Registry the scenario is not carried.
	Server serve.Distribution
	// Runtime is the container runtime of Unit, Image, Boot and the runner container of
	// Suite: the one at hand, the zero value, or the seam of a test.
	Runtime container.Runtime
}

// Build is dist build, the builder of internal/builder (ADR-044; ADR-060 decision 22),
// which writes into build/ beside dist.yaml. On the local path it builds on the
// release's signed manifest this binary embeds (ADR-044 decision 1), extracts the
// pinned toolchain under the user's cache directory, and refuses a proxy URL in GOPROXY
// until L14 clears. On the image path it runs the builder image that the release
// artifact names, whose aiopsctl takes the local path. The suites of a build that needs
// test stores run on those of q or the environment, or on throwaway ones that it starts
// and removes (testStores). With q.Plugin it is the build of plugin smoke, and with
// q.Module that of plugin verify of in-process code.
func (t Tools) Build(ctx context.Context, q launch.BuildRequest) (launch.Built, error) {
	switch {
	case q.Module != "":
		return t.verify(ctx, q)
	case q.Plugin != "":
		return t.smoke(ctx, q)
	}
	if q.Builder != "image" && q.Builder != "local" {
		return launch.Built{}, fmt.Errorf("the builder is image or local, not %q", q.Builder)
	}
	need := builder.SiteNeeds(q.DistYAML, q.ModCache)
	if len(q.AllowBump) > 0 { // the suites of the first-party plugins run on a raised build list
		who := "the suites of the first-party plugins on the build list that --allow-bump raises"
		need = builder.Needs{DSN: who, S3: who}
	}
	in, stop, err := t.testStores(ctx, need, stores{q.DSN, q.S3, q.Network}, q.Builder == "image")
	if err != nil {
		return launch.Built{}, err
	}
	defer stop()
	var r builder.Result
	if q.Builder == "image" {
		r, err = builder.RunImage(ctx, builder.ImageRequest{DistYAML: q.DistYAML, ModCache: q.ModCache, Mirrors: q.Mirrors, AllowBump: q.AllowBump,
			DSN: in.dsn, S3: in.s3, Network: in.network, Progress: t.Progress})
	} else {
		var cache string
		if cache, err = os.UserCacheDir(); err != nil {
			return launch.Built{}, err
		}
		r, err = builder.Build(ctx, builder.Request{DistYAML: q.DistYAML, Release: t.Signed, ModCache: q.ModCache, Mirrors: q.Mirrors, DSN: in.dsn, S3: in.s3,
			AllowBump: q.AllowBump, Proxy: os.Getenv("GOPROXY"), Out: filepath.Join(filepath.Dir(q.DistYAML), "build"),
			Cache: filepath.Join(cache, "aiopsctl"), Progress: t.Progress})
	}
	return launch.Built{Image: r.Image, Manifest: r.Manifest, Aiopsctl: r.Aiopsctl}, err
}

// Unit runs one action on the unit of a remote plugin on the container runtime at hand,
// through internal/container (ADR-061 decisions 47 and 48).
func (t Tools) Unit(ctx context.Context, q launch.UnitRequest) (launch.UnitReport, error) {
	return t.Runtime.Unit(ctx, q)
}

// Image builds the plugin image of a plugin directory on the container runtime at hand,
// through internal/container (ADR-047 decision 24).
func (t Tools) Image(ctx context.Context, q launch.ImageRequest) (launch.ImageLayout, error) {
	return t.Runtime.Image(ctx, q)
}

// Store runs one action on the test store of q.Engine on the container runtime at hand,
// through internal/container (ADR-064 decision 36): start, stop or clean.
func (t Tools) Store(ctx context.Context, q launch.StoreRequest) (launch.StoreState, error) {
	switch q.Action {
	case "start":
		st, err := t.Runtime.StartStore(ctx, container.StoreRequest{Engine: q.Engine, Owner: q.Owner, Image: q.Image, Network: q.Network, Name: q.Name,
			Bound: q.Bound, RelayBinary: relayBinary})
		if err != nil {
			return launch.StoreState{}, err
		}
		return launch.StoreState{Owner: st.Owner, Container: st.Container, Network: st.Network, NetworkCreated: st.NetworkCreated,
			Host: st.Host, Port: st.Port, DSN: st.DSN, NetworkDSN: st.NetworkDSN}, nil
	case "stop":
		return launch.StoreState{}, t.Runtime.StopStore(ctx, container.Store{Owner: q.Owner, Container: q.Container, Network: q.Network, NetworkCreated: q.NetworkCreated})
	case "clean":
		return launch.StoreState{}, t.Runtime.CleanStores(ctx, q.Owner)
	default:
		return launch.StoreState{}, fmt.Errorf("Store has no action %q: start, stop or clean", q.Action)
	}
}

// New returns the Tools of this binary: the SDK version it was built with, and no
// suite binary, which the launcher of a release's aiopsctl hands in.
func New() Tools {
	t := Tools{SDK: "v0.0.0"}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == modPath+"/sdk" {
				t.SDK = d.Version
			}
		}
	}
	return t
}

// marks are the marks of 00-decisions.md §8.1, which no id, title, content path or
// command path holds; tiers are the words that the name and title of a third-party
// plugin never hold (08-profiles-roadmap-adrs.md:1368, T7).
var (
	marks = []string{"grafana", "loki", "tempo", "mimir", "pyroscope", "logql", "traceql", "alloy", "beyla"}
	tiers = []string{"official", "certified", "enterprise", "premium", "pro"}
)

// Lint returns the data of the lints of step 1 that boot's ReadManifest runs: the ids of
// the SPDX License List of spdx.txt, licenses and exceptions, the marks and the tiers.
func Lint() boot.ManifestLint {
	l := boot.ManifestLint{Licenses: map[string]bool{}, Marks: marks, Tiers: tiers}
	for _, line := range strings.Split(spdxList, "\n") {
		if kind, id, ok := strings.Cut(line, " "); ok && (kind == "license" || kind == "exception") {
			l.Licenses[id] = true
		}
	}
	return l
}

// DenyList returns the marks and the tiers, for the lint of an index (ADR-067 decision 16).
func (Tools) DenyList(ctx context.Context) (launch.DenyList, error) {
	return launch.DenyList{Marks: slices.Clone(marks), Tiers: slices.Clone(tiers)}, ctx.Err()
}

// Template returns the files of the template of a registry, or of the connector pack,
// for the plugin q.ID (ADR-060 decision 24): for the runtime remote, the remote Go form,
// which a registry marked contrib has, and for the language python the Python form of such
// a registry, whose one runtime is remote; the connector template reads neither the
// language nor the runtime (ADR-061 decisions 50 and 51; G4-D24).
func (t Tools) Template(ctx context.Context, q launch.TemplateRequest) (map[string][]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, err := templates.NewData(q.ID, t.SDK, q.Contrib)
	if err != nil {
		return nil, err
	}
	if q.Registry == templates.Connector {
		return templates.Render(q.Registry, d)
	}
	switch q.Lang {
	case "python":
		if !slices.Contains(templates.PythonRegistries, q.Registry) {
			return nil, fmt.Errorf("no Python template for the registry %q, which is not marked contrib: the Python forms are those of %s",
				q.Registry, strings.Join(templates.PythonRegistries, " and "))
		}
		if q.Runtime != "" && q.Runtime != "remote" {
			return nil, fmt.Errorf("%q is not a runtime of the Python form: python runs as remote code alone", q.Runtime)
		}
		version, err := PyVersion(t.SDK)
		if err != nil {
			return nil, err
		}
		d.Lang, d.PyVersion = "python", version
	case "", "go":
		switch q.Runtime {
		case "", "inproc":
		case "remote":
			d.Remote = true
		default:
			return nil, fmt.Errorf("%q is not a runtime of plugin new: inproc or remote", q.Runtime)
		}
	default:
		return nil, fmt.Errorf("no template in %q: plugin new writes go and python", q.Lang)
	}
	return templates.Render(q.Registry, d)
}

// pyRelease is the form of the release that a Python dependency file pins, the one regexp
// that the build backend of python/_build/backend.py holds (ADR-041 decision 34).
var pyRelease = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-(alpha|beta|rc)\.([0-9]+))?$`)

// pySuffix is what each pre-release of pyRelease becomes in a Python version.
var pySuffix = map[string]string{"alpha": "a", "beta": "b", "rc": "rc"}

// PyVersion maps the version of the SDK modules that a template requires to the version
// that a Python plugin pins (ADR-041 decision 34; G4-D5): the leading v is dropped, and
// -alpha.N, -beta.N and -rc.N become aN, bN and rcN, so v0.0.0 gives 0.0.0 and
// v1.2.3-rc.1 gives 1.2.3rc1. Any other form is refused, and the build fails. The cases
// are python/tests/data/versions.json, which the backend's test reads too.
func PyVersion(sdk string) (string, error) {
	m := pyRelease.FindStringSubmatch(sdk)
	if m == nil {
		return "", fmt.Errorf("%q is no release of the SDK: the form is vX.Y.Z, vX.Y.Z-alpha.N, vX.Y.Z-beta.N or vX.Y.Z-rc.N (ADR-041 decision 34)", sdk)
	}
	version := m[1] + "." + m[2] + "." + m[3]
	if m[4] != "" {
		version += pySuffix[m[4]] + m[5]
	}
	return version, nil
}

// lines returns each line of err as a diagnostic of check, none for nil.
func lines(check string, err error) []launch.Diagnostic {
	var out []launch.Diagnostic
	if err != nil {
		for _, l := range strings.Split(err.Error(), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				out = append(out, launch.Diagnostic{Check: check, Text: l})
			}
		}
	}
	return out
}

// Generate is plugingen on the plugin in q.Dir: with q.Write it writes the generated
// half of plugin.yaml and the generated tests; otherwise it is step 2, the parity check.
// A directory that holds plugin.toml is the directory of a Python plugin, and Generate is
// the command of the Python SDK, aiops-sdk manifest, there: it writes the whole
// plugin.yaml from plugin.toml in both forms, and step 2 compares the document it writes
// with the committed one on every field (pythonManifest; ADR-061 decision 51; G4-D13).
// A fresh plugin has a go.mod and no go.sum, and plugingen builds the plugin's package,
// so with q.Write the modules of the plugin's packages are first resolved into go.mod
// and go.sum through the author's GOPROXY, as -mod=mod resolves them; go mod tidy then
// adds those of the tests (ADR-060 decision 30, step A1 as edited on 2026-11-25). The
// packages are those of ./..., so that the main of a remote Go plugin brings
// sdk/remote, whose majors the driver of plugingen prints (ADR-048 decision 37).
func (t Tools) Generate(ctx context.Context, q launch.GenerateRequest) ([]launch.Diagnostic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if isPython(q.Dir) {
		return pythonManifest(ctx, q), nil
	}
	if q.Write {
		// A pack with no code resolves no module: plugin new writes its bundle.yaml,
		// and its generated half, requires, comes from its rows at step 2 (packParity;
		// ADR-048 decision 13; ADR-047 decision 12). A lost or malformed manifest is
		// step 1's finding; a manifest that reads and claims a runtime is a plugin of
		// code, whose failed resolution below still says so.
		if !hasGo(q.Dir) && isPack(q.Dir) {
			return t.record(ctx, q.Dir)
		}
		cmd := exec.CommandContext(ctx, "go", "list", "-mod=mod", "-deps", "./...")
		cmd.Dir = q.Dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return lines("2", fmt.Errorf("go list -mod=mod -deps ./... in %s, which resolves the modules of the plugin's packages: %v: %s", q.Dir, err, bytes.TrimSpace(out))), nil
		}
		return lines("2", plugingen.Write(q.Dir)), nil
	}
	return lines("2", plugingen.Check(q.Dir)), nil
}

// The environment by which plugin check --write records the fixtures of a pack before it writes requires:
// AIOPS_SNAPSHOT=record, the endpoint of the MCP server that the author runs, and the token that it asks
// for, if any. With any other value of the first nothing is recorded, and the scenario replays always
// (00-decisions.md section 4.5, T4).
const (
	snapshotVar      = "AIOPS_SNAPSHOT"
	recordVar        = "AIOPS_RECORD_ENDPOINT"
	recordSecretsVar = "AIOPS_RECORD_TOKEN"
)

// record records the fixtures of the pack in dir where the environment asks for it.
func (t Tools) record(ctx context.Context, dir string) ([]launch.Diagnostic, error) {
	switch mode := os.Getenv(snapshotVar); mode {
	case "", "replay":
		return nil, nil
	case "record":
	default:
		return nil, fmt.Errorf("%s is replay or record, not %q", snapshotVar, mode)
	}
	endpoint := os.Getenv(recordVar)
	if endpoint == "" {
		return nil, fmt.Errorf("%s=record needs %s, the URL of the MCP server to record", snapshotVar, recordVar)
	}
	digest, err := connector.Record(ctx, dir, endpoint, os.Getenv(recordSecretsVar), time.Now())
	if err != nil {
		return lines("2", err), nil
	}
	t.say("recorded: the digest of the tool list, toolListDigest of the row, is %s", digest)
	return nil, nil
}

// hasGo reports whether dir holds a Go file outside testdata.
func hasGo(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		switch {
		case err != nil || found:
			return filepath.SkipAll
		case e.IsDir() && p != dir && (e.Name() == "testdata" || strings.HasPrefix(e.Name(), ".")):
			return filepath.SkipDir
		}
		found = strings.HasSuffix(p, ".go")
		return nil
	})
	return found
}

// isPython reports whether dir is the directory of a Python plugin: one that holds
// plugin.toml, whose keys aiopsctl reads not and whose Python it parses not (ADR-048
// decision 26; ADR-063 decision 17).
func isPython(dir string) bool { return fileExists(filepath.Join(dir, "plugin.toml")) }

// isPack reports whether dir is a connector pack with no code: a manifest that the
// strict reader accepts lists no runtime (ADR-048 decision 13), and one that it denies
// is a pack when plugin new wrote its bundle.yaml beside it (ADR-047 decision 12). A
// manifest that reads and claims a runtime is a plugin of code, whatever bundle stands
// beside it; a directory with no manifest and no bundle is no pack either.
func isPack(dir string) bool {
	path := filepath.Join(dir, "plugin.yaml")
	src, err := os.ReadFile(path)
	if err == nil {
		if m, rerr := boot.ReadManifest(path, src, boot.ManifestStrict); rerr == nil {
			return len(m.Runtimes) == 0
		}
	}
	return fileExists(filepath.Join(dir, "bundle.yaml"))
}

// pythonManifest is Generate on a Python plugin, step 2 of plugin check and what
// plugin check --write writes (ADR-061 decision 51; G4-D13): the command aiops-sdk
// manifest, which the variable AIOPS_SDK names or else the program aiops-sdk on the
// search path, in its two forms. Without --write the command writes the document to a path
// of a temporary directory and the step compares it with the committed plugin.yaml, both
// read by boot's strict reader, on every field of the manifest as read; with --write the
// command writes the directory's plugin.yaml, which is all that plugin check --write
// writes on a Python plugin, since the two generated tests belong to a Go plugin. A
// program that is not found or does not exit 0 fails the step, with one diagnostic in the
// words of decision 51, and it is no not-run.
func pythonManifest(ctx context.Context, q launch.GenerateRequest) []launch.Diagnostic {
	fail := func(err error) []launch.Diagnostic {
		// One diagnostic of check 2, whatever the programme wrote: the lines of its
		// standard error stream are joined, so every line keeps the programme and
		// the remedy (ADR-061 decision 51).
		text := "aiops-sdk manifest: " + oneLine(err.Error()) + ": install aiops-sdk, or set AIOPS_SDK to its command"
		return []launch.Diagnostic{{Check: "2", Text: text}}
	}
	if q.Write {
		return writePythonManifest(ctx, q.Dir, fail)
	}
	tmp, err := os.MkdirTemp("", "aiopsctl-manifest-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "plugin.yaml")
	if err := sdkManifest(ctx, q.Dir, "--out", out, q.Dir); err != nil {
		return fail(err)
	}
	want, err := os.ReadFile(out)
	if err != nil {
		return fail(fmt.Errorf("it wrote no document at %s: %v", out, err))
	}
	have, err := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	if err != nil {
		return lines("2", fmt.Errorf("plugin.yaml: %v", err))
	}
	return lines("2", manifestParity(have, want))
}

// writePythonManifest keeps the original file on the same filesystem until the
// new document passes the strict reader. A concurrent or interrupted write must
// never overwrite the saved copy. Leave it in place if restoration itself fails.
func writePythonManifest(ctx context.Context, dir string, fail func(error) []launch.Diagnostic) (ds []launch.Diagnostic) {
	path := filepath.Join(dir, "plugin.yaml")
	hold := filepath.Join(dir, ".aiopsctl-manifest")
	saved := filepath.Join(hold, "plugin.yaml")
	if err := os.Mkdir(hold, 0o700); err != nil {
		return fail(fmt.Errorf("cannot reserve %s for this write; check for an unfinished write: %w", hold, err))
	}
	defer func() {
		if err := os.Remove(hold); err != nil {
			ds = append(ds, lines("2", err)...)
		}
	}()
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return fail(fmt.Errorf("%s is not a regular file", path))
		}
		if err := os.Rename(path, saved); err != nil {
			return fail(err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	accepted := false
	defer func() {
		var err error
		switch {
		case info == nil && !accepted:
			err = os.Remove(path)
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		case info != nil && !accepted:
			err = os.Rename(saved, path)
		case info != nil:
			err = os.Remove(saved)
		}
		if err != nil {
			ds = append(ds, lines("2", err)...)
		}
	}()
	if err := sdkManifest(ctx, dir, dir); err != nil {
		return fail(err)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		return fail(fmt.Errorf("it wrote no document at %s: %v", path, err))
	}
	if _, err := boot.ReadManifest("plugin.yaml", want, boot.ManifestStrict); err != nil {
		return lines("2", err)
	}
	accepted = true
	return nil
}

// oneLine joins the non-empty lines of s with single spaces, for a diagnostic that is
// one line whatever a programme wrote on its error stream.
func oneLine(s string) string {
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " ")
}

// manifestCommand starts the manifest command; a test replaces it to read the
// environment that the command is given.
var manifestCommand = exec.CommandContext

// sdkManifest runs aiops-sdk manifest in dir with args, and names the program in the
// error of a program that is not found or does not exit 0, with what it wrote on its
// standard error stream (ADR-061 decision 51).
func sdkManifest(ctx context.Context, dir string, args ...string) error {
	prog := cmp.Or(os.Getenv("AIOPS_SDK"), "aiops-sdk")
	cmd := manifestCommand(ctx, prog, append([]string{"manifest"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(withoutEnv(cmd.Environ(), "PYTHONDONTWRITEBYTECODE"), "PYTHONDONTWRITEBYTECODE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if said := bytes.TrimSpace(out); len(said) > 0 {
			return fmt.Errorf("%s: %v: %s", prog, err, said)
		}
		return fmt.Errorf("%s: %w", prog, err)
	}
	return nil
}

// manifestParity reads have and want, two plugin.yaml documents, with boot's strict
// reader, the reading of plugin check (ADR-048 decision 15), and compares them on every
// field of the manifest as read, naming each field that differs by the key that
// plugin.yaml is written with (decision 26; G4-D43): the command writes both halves of a
// Python plugin, so no hand edits the file.
func manifestParity(have, want []byte) error {
	a, err := boot.ReadManifest("plugin.yaml", have, boot.ManifestStrict)
	if err != nil {
		return err
	}
	b, err := boot.ReadManifest("the document that aiops-sdk manifest writes", want, boot.ManifestStrict)
	if err != nil {
		return err
	}
	return fieldsParity(a.Summary().Manifest, b.Summary().Manifest)
}

// fieldsParity returns one error for each key of the JSON form of the manifest as read
// whose value differs between the two documents, an absent key naming itself absent.
func fieldsParity(have, want json.RawMessage) error {
	var ha, wa map[string]json.RawMessage
	_ = json.Unmarshal(have, &ha)
	_ = json.Unmarshal(want, &wa)
	keys := map[string]bool{}
	for k := range ha {
		keys[k] = true
	}
	for k := range wa {
		keys[k] = true
	}
	shown := func(raw json.RawMessage) string {
		if len(raw) == 0 {
			return "absent"
		}
		return string(raw)
	}
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if string(ha[k]) != string(wa[k]) {
			errs = append(errs, fmt.Errorf("plugin.yaml: %s is %s, and aiops-sdk manifest writes %s", k, shown(ha[k]), shown(wa[k])))
		}
	}
	return errors.Join(errs...)
}

// Vet is step 3, T0 static: the import analyzer and plugin vet of internal/vet on Go
// code, with the lint of its migrations (lintMigrations), and for every artifact the
// refusal of a plugin.json of the dashboard server, which no artifact carries
// (08-profiles-roadmap-adrs.md:391; licence record §7.6).
func (Tools) Vet(ctx context.Context, dir string) ([]launch.Diagnostic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []launch.Diagnostic
	// A directory that holds plugin.toml is the directory of a Python plugin: the import
	// rule, the layout rule and plugin vet are the Go plugin's, and none of them reads it.
	// Its step 3 holds each config example to configSchema and compiles the schema
	// (ADR-061 decision 51; ADR-048 decision 26; G4-D15).
	python := isPython(dir)
	if hasGo(dir) && !python {
		fs, err := vet.Module(dir, vet.Std{})
		if err != nil {
			return nil, err
		}
		for _, f := range fs {
			out = append(out, launch.Diagnostic{Check: "3", File: f.File, Line: f.Line, Text: f.Text})
		}
		ds, err := lintMigrations(dir)
		if err != nil {
			return nil, err
		}
		out = append(out, ds...)
	}
	if hasGo(dir) || python {
		out = append(out, examples(dir)...)
	} else {
		out = append(out, connector.Lint(dir)...)
	}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && e.Name() == "plugin.json" {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, launch.Diagnostic{Check: "3", File: filepath.ToSlash(rel),
				Text: "a plugin.json of the dashboard server, which no artifact carries (08-profiles-roadmap-adrs.md:391)"})
		}
		return err
	})
	return out, err
}

// matchingFiles treats only the relative pattern as a glob. The directory
// supplied by an author or the temporary directory is a literal path.
func matchingFiles(dir, pattern string) []string {
	files, _ := fs.Glob(os.DirFS(dir), pattern)
	for i, name := range files {
		files[i] = filepath.Join(dir, filepath.FromSlash(name))
	}
	return files
}

// examples holds each config example testdata/config/*.json of the plugin in dir to the
// configSchema of its manifest, read as the launcher reads a row config: the validator
// of sdk/plugin on the tree of boot.ParseConfig (07-c4-plugin-sdk.md:1569). An
// instantiable plugin has at least one, and none holds a reference, so that the row
// that plugin new connector writes from the first passes check 8 (ADR-047 decision 12).
// A manifest that does not read is step 1's to report. Step 3 compiles the schema in
// any language, even where the plugin has no example (ADR-048 decision 35; G4-D15).
func examples(dir string) []launch.Diagnostic {
	files := matchingFiles(dir, "testdata/config/*.json")
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		return nil
	}
	m, err := boot.ReadManifest("plugin.yaml", raw, boot.ManifestLenient)
	if err != nil {
		return nil
	}
	schema, _ := json.Marshal(m.ConfigSchema)
	v, err := plugin.NewValidator(schema)
	if err != nil {
		return []launch.Diagnostic{{Check: "3", File: "plugin.yaml", Text: err.Error()}}
	}
	if m.Instantiable && len(files) == 0 {
		return []launch.Diagnostic{{Check: "3", File: "plugin.yaml", Text: "an instantiable plugin has a config example in testdata/config/*.json, the first of which plugin new connector writes as a row's config (ADR-047 decision 12)"}}
	}
	if len(files) == 0 {
		return nil
	}
	var out []launch.Diagnostic
	for _, f := range files {
		rel := "testdata/config/" + filepath.Base(f)
		src, err := os.ReadFile(f)
		var tree any
		if err == nil {
			tree, err = boot.ParseConfigExample(rel, src)
		}
		if err == nil {
			err = v.Validate(tree)
		}
		if err != nil {
			out = append(out, launch.Diagnostic{Check: "3", File: rel, Text: "a config example that does not validate against the derived schema: " + err.Error()})
		} else if m.Instantiable && exampleRef(tree) {
			out = append(out, launch.Diagnostic{Check: "3", File: rel, Text: "a config example of an instantiable plugin holds a reference, which the bundle of an installed artifact may not (check 8; ADR-047 decision 12)"})
		}
	}
	return out
}

// exampleRef reports whether v, the parsed config tree of a config example, holds a
// reference that the bundle of an installed artifact may not: ${env:} or ${file:}
// (ADR-047 decision 12; ADR-060 decision 57). The tree is read rather than the bytes,
// so a reference written with a JSON escape is found as well as a nested one.
func exampleRef(v any) bool {
	switch x := v.(type) {
	case launch.Ref:
		return x.Scheme == "env" || x.Scheme == "file"
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(x)), exampleRef)
	case []any:
		return slices.ContainsFunc(x, exampleRef)
	}
	return false
}

// event is one line of go test -json: Package names the package of a test event,
// ImportPath the package of a build-output event, and FailedBuild on a package fail
// the ImportPath that did not build (cmd/test2json).
type event struct {
	Action, Package, Test, Output, ImportPath, FailedBuild string
}

// buildPackage returns the package of an ImportPath of a build-output event or a
// FailedBuild, which carries the test variant in brackets ("pkg [pkg.test]").
func buildPackage(path string) string {
	p, _, _ := strings.Cut(path, " ")
	return p
}

// goTest runs go test with args in dir, with env added to the environment, and returns
// its events.
func goTest(ctx context.Context, dir string, env []string, args ...string) ([]event, error) {
	cmd := exec.CommandContext(ctx, "go", append([]string{"test", "-count=1", "-json"}, args...)...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var evs []event
	s := bufio.NewScanner(bytes.NewReader(out))
	s.Buffer(nil, 1<<24)
	for s.Scan() {
		var e event
		if json.Unmarshal(s.Bytes(), &e) == nil {
			evs = append(evs, e)
		}
	}
	if len(evs) == 0 && err != nil {
		return nil, fmt.Errorf("go test in %s: %v: %s", dir, err, strings.TrimSpace(stderr.String()))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return evs, nil
}

// logged matches a line that a test logged, with its file and line.
var logged = regexp.MustCompile(`^\S+_test\.go:\d+: `)

// own is step 4, T1 alone: the plugin's own tests under -race, the generated ones among
// them, but the suite that step 5 runs itself (07-c4-plugin-sdk.md:1570). A test that
// fails is named with the first subtest of it that failed and the first line that a
// failure of it logged, so that a failure under load can be read from the report.
func own(ctx context.Context, dir string, env ...string) (launch.SuiteReport, error) {
	evs, err := goTest(ctx, dir, env, "-race", "-skip", "^TestConformance$", "./...")
	if err != nil {
		return launch.SuiteReport{}, err
	}
	var r launch.SuiteResult
	diag := map[string]string{}     // the first compile diagnostic of a package's build output
	pkgOut := map[string][]string{} // the package-level output of a failed package
	named := map[string]bool{}      // packages with a failed test named in OwnFailed
	reported := map[string]bool{}   // failed packages already named as a package
	type testKey struct{ pkg, name string }
	said, sub := map[testKey]string{}, map[testKey]string{} // the first line a test logged; the first failed subtest of a top-level test
	for _, e := range evs {
		key := testKey{e.Package, e.Test}
		if line := strings.TrimSpace(e.Output); e.Test != "" && said[key] == "" && logged.MatchString(line) {
			said[key] = line
		}
		top, _, nested := strings.Cut(e.Test, "/")
		subKey := testKey{e.Package, top}
		if nested && e.Action == "fail" && sub[subKey] == "" {
			sub[subKey] = e.Test
		}
		if top != "" && e.Action == "fail" {
			named[e.Package] = true
		}
	}
	for _, e := range evs {
		top := e.Test != "" && !strings.Contains(e.Test, "/")
		switch {
		case top && e.Action == "fail":
			key := testKey{e.Package, e.Test}
			name := cmp.Or(sub[key], e.Test)
			line := said[testKey{e.Package, name}]
			if line == "" && name != e.Test {
				line = said[key]
			}
			if line != "" {
				name += " (" + line + ")"
			}
			r.OwnFailed = append(r.OwnFailed, name)
		case top && e.Action == "skip":
			r.Skipped = append(r.Skipped, e.Test)
		case e.Test == "" && e.Action == "build-output":
			if pkg := buildPackage(e.ImportPath); pkg != "" && diag[pkg] == "" {
				if line := strings.TrimSpace(e.Output); line != "" && !strings.HasPrefix(line, "# ") {
					diag[pkg] = line
				}
			}
		case e.Test == "" && e.Action == "output":
			pkgOut[e.Package] = append(pkgOut[e.Package], strings.TrimSpace(e.Output))
		case e.Test == "" && e.Action == "fail" && !named[e.Package] && !reported[e.Package]:
			reported[e.Package] = true
			pkg := cmp.Or(buildPackage(e.FailedBuild), e.Package)
			line := cmp.Or(diag[pkg], diag[e.Package], strings.Join(pkgOut[e.Package], "; "), e.Package)
			r.OwnFailed = append(r.OwnFailed, "the package: "+line)
		}
	}
	return launch.SuiteReport{Definitions: []launch.SuiteResult{r}}, nil
}

// conformance runs the suite of the definition name at version on the plugin in dir,
// through the toolchain in the author's module: a test written into a go build overlay,
// never onto disk, mounts the plugin's value as a contribution, or with the mount that
// the plugin's tests declare (mountOf). The halves are those that the suite records it
// ran (builder.RecordVar), each failed obligation is its id, and so is each case that
// skipped, which leaves the suite unrecorded.
func conformance(ctx context.Context, dir, name, version string, env ...string) (launch.SuiteResult, error) {
	major, _, _ := strings.Cut(version, ".")
	def := modPath + "/sdk/def/" + name + "/v" + major
	var pkg struct{ ImportPath, Name string }
	var defDir struct{ Dir string }
	for _, l := range []struct {
		path string
		into any
	}{{".", &pkg}, {def, &defDir}} {
		cmd := exec.CommandContext(ctx, "go", "list", "-json", l.path)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err == nil {
			err = json.Unmarshal(out, l.into)
		}
		if err != nil {
			return launch.SuiteResult{}, fmt.Errorf("go list %s in %s: %w", l.path, dir, err)
		}
	}
	src, err := os.ReadFile(filepath.Join(defDir.Dir, "definition.yaml"))
	if err != nil {
		return launch.SuiteResult{}, err
	}
	d, err := plugingen.ParseDefinition(def, src)
	if err != nil {
		return launch.SuiteResult{}, err
	}
	tmp, err := os.MkdirTemp("", "aiopsctl-suite-")
	if err != nil {
		return launch.SuiteResult{}, err
	}
	defer os.RemoveAll(tmp)
	file, overlay, rec := filepath.Join(tmp, "suite_test.go"), filepath.Join(tmp, "overlay.json"), filepath.Join(tmp, "ran")
	ovl, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(dir, "zz_aiopsctl_"+name+"_test.go"): file}})
	test := builder.ConformanceTest(pkg.Name, pkg.ImportPath, name, version, "fixtures")
	if mount := mountOf(dir, pkg.Name, name); mount != "" {
		test = fmt.Appendf(nil, "package %s_test\n\nimport (\n\t\"testing\"\n\n\t%q\n)\n\nfunc TestAiopsctl(t *testing.T) { conformance.Run(t, %s) }\n",
			pkg.Name, def+"/conformance", mount)
	}
	if err := errors.Join(os.WriteFile(file, test, 0o600), os.WriteFile(overlay, ovl, 0o600), os.Mkdir(rec, 0o700)); err != nil {
		return launch.SuiteResult{}, err
	}
	evs, err := goTest(ctx, dir, append(env, builder.RecordVar+"="+rec), "-overlay", overlay, "-run", "^TestAiopsctl$", ".")
	if err != nil {
		return launch.SuiteResult{}, err
	}
	r := launch.SuiteResult{Name: name, Revision: d.Suite, Halves: recorded(rec, name)}
	ran := false
	var out []string
	for _, e := range evs {
		sub, isSub := strings.CutPrefix(e.Test, "TestAiopsctl/")
		switch {
		case isSub && e.Action == "fail":
			r.Failed = append(r.Failed, name+"/"+sub)
		case isSub && e.Action == "skip": // a case that did not run, and the suite records no half (deftest.Ran)
			r.Skipped = append(r.Skipped, name+"/"+sub)
		case e.Test == "TestAiopsctl" && e.Action == "run":
			ran = true
		case e.Action == "output":
			out = append(out, strings.TrimSpace(e.Output))
		}
	}
	if !ran || len(r.Failed)+len(r.Halves)+len(r.Skipped) == 0 {
		return launch.SuiteResult{}, fmt.Errorf("the suite of %s did not run on %s: %s", name, pkg.ImportPath, strings.Join(out, "; "))
	}
	return r, nil
}

// mountOf returns Mount and the definition's name with its first letter in upper case,
// MountEchoers for echoers, where the external test package pkg_test of the plugin in
// dir declares that function: the mount of the suite's Mount type that step 5 runs the
// suite on, for a plugin that the generic mount of a contribution cannot set up, a
// provider or a contribution that needs more keys than the registry; "" otherwise.
// ponytail: a definition's name of one word, as every definition of S2a has.
func mountOf(dir, pkg, name string) string {
	want := "Mount" + strings.ToUpper(name[:1]) + name[1:]
	for _, f := range matchingFiles(dir, "*_test.go") {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		for i := 0; err == nil && file.Name.Name == pkg+"_test" && i < len(file.Decls); i++ {
			if fd, ok := file.Decls[i].(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == want {
				return want
			}
		}
	}
	return ""
}

// recorded returns the halves of the suite of name that the records in dir say ran.
func recorded(dir, name string) []string {
	var have []string
	for _, f := range matchingFiles(dir, "*.json") {
		var r []string // the package's directory, the definition and the halves
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &r) == nil && len(r) > 1 && r[1] == name {
			have = append(have, r[2:]...)
		}
	}
	return slices.DeleteFunc([]string{"obligations", "guard"}, func(h string) bool { return !slices.Contains(have, h) })
}

// Suite runs step 4, with no definition, or step 5 on the definitions of q: in the
// author's module for Go code, and from the embedded binaries for a pack; in the runtime
// remote through the binary that drives a remote process (remote). Go code that needs a
// test store has the one of the environment, or one that runs for the request (testStores).
func (t Tools) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if q.Runtime == "remote" {
		return t.remote(ctx, q)
	}
	if !hasGo(q.Dir) {
		var rep launch.SuiteReport
		for _, name := range slices.Sorted(maps.Keys(q.Definitions)) {
			var r launch.SuiteResult
			if err := t.embedded(ctx, name+".test", q.Dir, q.Fixtures, &r); err != nil {
				return launch.SuiteReport{}, err
			}
			rep.Definitions = append(rep.Definitions, r)
		}
		return rep, nil
	}
	// ponytail: steps 4 and 5 each start their stores; one start for a whole plugin check
	// needs a request of launch that spans its steps.
	in, stop, err := t.testStores(ctx, builder.DirNeeds(q.Dir), stores{}, false)
	if err != nil {
		return launch.SuiteReport{}, err
	}
	defer stop()
	if len(q.Definitions) == 0 {
		return own(ctx, q.Dir, in.env()...)
	}
	var rep launch.SuiteReport
	for _, name := range slices.Sorted(maps.Keys(q.Definitions)) {
		r, err := conformance(ctx, q.Dir, name, q.Definitions[name], in.env()...)
		if err != nil {
			return launch.SuiteReport{}, err
		}
		rep.Definitions = append(rep.Definitions, r)
	}
	return rep, nil
}

// Scenario runs the scenario q.Name on the pack in q.Dir, replayed from its fixtures,
// from the binary that the release build embeds (ADR-060 decision 49).
//
// The connector scenario is no such binary: it boots the server that this aiopsctl is, on the PostgreSQL of
// AIOPS_TEST_DSN, of the container runtime or of sqlfake (cmd/aiopsctl/connector). It replays, whatever
// AIOPS_SNAPSHOT says: record is for plugin check --write.
func (t Tools) Scenario(ctx context.Context, q launch.ScenarioRequest) (launch.ScenarioReport, error) {
	if q.Name == connector.Name {
		if t.Server.Registry.Modules == nil {
			return launch.ScenarioReport{}, fmt.Errorf("%w: the connector scenario: this binary has no server to boot", launch.ErrNotCarried)
		}
		in, stop, err := t.testStores(ctx, builder.Needs{DSN: "the connector scenario"}, stores{}, false)
		if err != nil {
			return launch.ScenarioReport{}, err
		}
		defer stop()
		return connector.Run(ctx, connector.Request{Dir: q.Dir, DSN: in.dsn, Site: t.Server, Progress: t.Progress})
	}
	var r launch.ScenarioReport
	err := t.embedded(ctx, "scenario-"+q.Name+".test", q.Dir, filepath.Join(q.Dir, "fixtures"), &r)
	return r, err
}

// failed matches a line that a test of a binary logged, with its file and line.
var failed = regexp.MustCompile(`(?m)^\s+\S+\.go:\d+: .*$`)

// embedded runs the binary suites/name with the pack dir and its fixtures as input, as a
// child process, and decodes the JSON report it writes into out (ADR-060 decision 46).
func (t Tools) embedded(ctx context.Context, name, dir, fixtures string, out any) error {
	var bin []byte
	err := fs.ErrNotExist
	if t.Suites != nil {
		bin, err = fs.ReadFile(t.Suites, "suites/"+name)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: this aiopsctl embeds no binary %s; the release build compiles each suite and scenario with the first-party plugins it runs on into aiopsctl (ADR-060 decision 46)",
			launch.ErrNotCarried, strings.TrimSuffix(name, ".test"), name)
	}
	tmp, err := os.MkdirTemp("", "aiopsctl-suite-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	exe, report := filepath.Join(tmp, name), filepath.Join(tmp, "report.json")
	if err := os.WriteFile(exe, bin, 0o700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, "-test.count=1")
	cmd.Env = append(os.Environ(), "AIOPS_PACK="+dir, "AIOPS_FIXTURES="+fixtures, "AIOPS_REPORT="+report)
	if o, err := cmd.CombinedOutput(); err != nil && len(o) > 0 && !fileExists(report) {
		return fmt.Errorf("%s: %v: %s", name, err, strings.TrimSpace(string(o)))
	} else if err != nil { // the report names what failed, and these lines say why
		for _, line := range failed.FindAllString(string(o), -1) {
			t.say("%s: %s", strings.TrimSuffix(name, ".test"), strings.TrimSpace(line))
		}
	}
	b, err := os.ReadFile(report)
	if err != nil {
		return fmt.Errorf("%s wrote no report: %w", name, err)
	}
	return json.Unmarshal(b, out)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
