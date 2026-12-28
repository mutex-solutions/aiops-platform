// SPDX-License-Identifier: Apache-2.0

package builder_test

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

const (
	contribVersion = "v0.2.0-contrib.test"
	platform       = "github.com/mutex-solutions/aiops-platform"
	hello          = platform + "/contrib/hello"
	contribInput   = "extends: dist.yaml\ncontrib:\n  - " + hello + "\n"
)

// contribSource returns the repository, its release input, and a module source and a
// builder cache of the case: the source serves the release modules and what a build of
// them needs.
func contribSource(t testing.TB) (repo string, input []byte, src, cache string) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds from nothing with the pinned toolchain; make builder runs it")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	src, cache = t.TempDir(), t.TempDir()
	if err := builder.Serve(repo, contribVersion, src); err != nil {
		t.Fatal(err)
	}
	modsrc.Fill(t, repo, src)
	if input, err = os.ReadFile(filepath.Join(repo, "dist", "dist.yaml")); err != nil {
		t.Fatal(err)
	}
	return repo, input, src, cache
}

// contribModule writes the throwaway module contrib/hello at the release version into src.
func contribModule(t testing.TB, src string, edit func(map[string]string)) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hello")
	modsrc.Zip(t, src, modsrc.Contrib(t, src, dir, "hello", contribVersion, edit), contribVersion, dir)
	modsrc.List(t, src)
}

// statements returns the statement of each plugin of the release that the repository
// holds, whose suites plugingen ran.
func statements(t testing.TB, repo string) map[string]string {
	t.Helper()
	own, err := os.ReadFile(filepath.Join(repo, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d := manifestOf(t, own)
	out := map[string]string{}
	for id, p := range d.Plugins {
		out[id] = string(p.Attestation)
	}
	return out
}

func manifestOf(t testing.TB, data []byte) boot.Distribution {
	t.Helper()
	d, err := boot.ReadDistribution("distribution.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A release build takes the Go modules of the contrib input beside the release input, as
// the release pipeline builds aiops-contrib (08-profiles-roadmap-adrs.md section 1.5): a
// throwaway module contrib/hello, which contributes the command example. The first phase
// holds it to the import boundary and to plugin vet, runs its suites with those of the
// first-party plugins and writes its statement; the second links the server and an
// aiopsctl whose module table holds it and whose built-in record names it. Its command is
// unknown while its row is disabled, as the two ship it, and runs once the home enables the row. The second phase has a
// key of the update check: the server signs with it and hides it, and the manifest is that of
// the first phase, which had none (ADR-069 decision 12). The root module
// is served without the tests of the plugins that need a test store, whose suites the builds
// of the release and of the test release run.
func TestReleaseBuildTakesContribModules(t *testing.T) {
	repo, input, src, cache := contribSource(t)
	withoutSuites(t, src)
	contribModule(t, src, nil)
	def, err := os.ReadFile(filepath.Join(repo, "dist", "builder", "image.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var progress bytes.Buffer
	q := builder.Request{Input: input, Contrib: []byte(contribInput), Root: contribVersion, ModCache: src, Cache: cache,
		Out: filepath.Join(t.TempDir(), "first"), Progress: &progress}
	first, err := builder.Build(t.Context(), q)
	if err != nil {
		t.Fatalf("the first phase: %v\n%s", err, progress.String())
	}
	for _, want := range []string{"boundary: the import boundary and plugin vet of " + hello + ": pass\n", " " + hello + " ",
		"gate: check 6 Licence: pass\n", "manifest: the module table and the ids of its plugins: pass\n"} {
		if !strings.Contains(progress.String(), want) {
			t.Errorf("the first phase printed no %q:\n%s", want, progress.String())
		}
	}
	if len(first.Unchecked) > 0 {
		t.Errorf("the contrib build checked against nothing: %q", first.Unchecked)
	}
	st := string(manifestOf(t, first.Manifest).Plugins["contrib/hello"].Attestation)
	if !strings.Contains(st, `"commands":{"version":`) || !strings.Contains(st, `"halves":["obligations"]`) {
		t.Errorf("the statement of the contrib plugin names no suite that ran on it: %s", st)
	}

	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	q.Out = filepath.Join(t.TempDir(), "release")
	q.Signed = &builder.Signed{Manifest: first.Manifest, Bundle: []byte(`{"mediaType": "application/vnd.dev.sigstore.bundle.v0.3+json"}`),
		Key: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), Definition: def}
	q.UpdateKey = bytes.Repeat([]byte("sixteen bytes ok"), 2)
	built, err := builder.Build(t.Context(), q)
	if err != nil {
		t.Fatalf("the second phase: %v\n%s", err, progress.String())
	}
	if !bytes.Equal(built.Manifest, first.Manifest) {
		t.Error("the manifest with a key of the update check is another one than without it")
	}
	signsAndHides(t, built.Aiops, strings.TrimPrefix(contribVersion, "v"), q.UpdateKey)
	home := t.TempDir()
	example := func() (int, string) {
		cmd := exec.Command(built.Aiopsctl, "example")
		cmd.Env = []string{"AIOPS_HOME=" + home, "HOME=" + home, "PATH=" + os.Getenv("PATH")}
		b, err := cmd.CombinedOutput()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), string(b)
	}
	if code, out := example(); code == 0 {
		t.Errorf("the command of a contrib plugin whose row is disabled runs:\n%s", out)
	}
	layer := filepath.Join(home, "profiles", "cli", "aiops.patch.yml")
	if err := errors.Join(os.MkdirAll(filepath.Dir(layer), 0o755), os.WriteFile(layer, []byte("- {id: hello, enabled: true}\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if code, out := example(); code != 0 {
		t.Errorf("the command of the enabled contrib row: exit %d\n%s", code, out)
	}
}

// The rows of a contrib plugin ship as its bundle.yaml has them, so the build refuses one that is
// enabled or required, one of another plugin, one with no roles, a patch of a row that is another
// bundle's, a bundle that is no block list, which could not stand behind another one, and a plugin
// that brings no row (08-profiles-roadmap-adrs.md section 4).
func TestAContribPluginShipsRowsOfItsOwnDisabled(t *testing.T) {
	const row = "- insert:\n    - {id: hello, plugin: contrib/hello, roles: [api], enabled: false}\n"
	for bundle, want := range map[string]string{
		row: "", "# a comment\n" + row + strings.ReplaceAll(row, "id: hello", "id: again"): "",
		strings.Replace(row, "false", "true", 1):                                           "the row hello of contrib/hello is enabled: true",
		strings.Replace(row, ", enabled: false", "", 1):                                    "enabled: true",
		strings.Replace(row, "enabled: false", "enabled: false, required: true", 1):        "required: true",
		strings.Replace(row, "contrib/hello", "aiops/clock", 1):                            "the row hello of aiops/clock",
		strings.Replace(row, ", roles: [api]", "", 1):                                      "roles",
		row + "- {id: blob-s3, enabled: false}\n":                                          "blob-s3",
		"[{insert: [{id: hello, plugin: contrib/hello, roles: [api], enabled: false}]}]\n": "bundle.yaml",
		"":     "it inserts no row",
		"[]\n": "bundle.yaml",
	} {
		if err := builder.ContribRows("contrib/hello", []byte(bundle)); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", bundle, err, want)
		}
	}
}

// The contrib input names only the release input that it extends and the Go modules under
// contrib/. A binding, a sealed hook, a required row or an accepted licence in it is
// refused, since a contrib module changes no release pin, takes no licence acceptance and
// is in no required set (08-profiles-roadmap-adrs.md L16 and section 4); so are a module
// list of its own, another input to extend, a module outside contrib/, one below it with
// another path, one listed twice, and an empty document.
func TestContribInputRefusesBindings(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ contrib, want string }{
		{contribInput + "providers: {kv: [contrib/hello]}\n", `contrib.yaml:4: unknown field "providers"`},
		{contribInput + "consumers: {sql: [contrib/hello]}\n", `unknown field "consumers"`},
		{contribInput + "sealedHooks: {internal/status: [contrib/hello]}\n", `unknown field "sealedHooks"`},
		{contribInput + "requiredKeys: [clock]\n", `unknown field "requiredKeys"`},
		{contribInput + "requiredRows: [hello]\n", `unknown field "requiredRows"`},
		{contribInput + "acceptLicenses: [GPL-3.0-only]\n", `unknown field "acceptLicenses"`},
		{contribInput + "modules: [" + platform + "/plugins/clock]\n", `unknown field "modules"`},
		{contribInput + "bindings: {}\n", "changes no binding, no required set and no release pin, and accepts no licence"},
		{"contrib: [" + hello + "]\n", `extends "" is not dist.yaml`},
		{"extends: other.yaml\n", `extends "other.yaml" is not dist.yaml`},
		{"extends: dist.yaml\ncontrib: [example.test/hello]\n", "example.test/hello is no module"},
		{"extends: dist.yaml\ncontrib: [" + platform + "/plugins/clock]\n", "/plugins/clock is no module"},
		{"extends: dist.yaml\ncontrib: [" + hello + "/deep]\n", "/contrib/hello/deep is no module"},
		{"extends: dist.yaml\ncontrib: [" + platform + "/contrib/Hello]\n", "/contrib/Hello is no module"},
		{"extends: dist.yaml\ncontrib: [" + hello + ", " + hello + "]\n", "contrib/hello is listed twice"},
		{" ", "contrib.yaml"},
		{contribInput + "---\nacceptLicenses: [GPL-3.0-only]\n", "a file holds one YAML document"},
		{contribInput + "---\n{", "a file holds one YAML document"},
	} {
		q := builder.Request{Input: []byte("modules: [" + platform + "/loader]\n"), Contrib: []byte(c.contrib), Root: contribVersion,
			ModCache: dir, Cache: dir, Out: filepath.Join(dir, "out")}
		if _, err := builder.Build(t.Context(), q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.contrib, err, c.want)
		}
	}
}

// The manifest of the contrib build is that of aiops plus the contrib plugin: every
// plugin of the release with the package, the manifest and the statement it has there,
// every module, package and pin of the release unchanged, the same bindings and required
// set, the same serves and no accepted licence. What it adds is of the contrib module:
// its plugin, its packages, and its pin with the hashes that the module source serves,
// checked as those of the modules that the release pipeline builds. The release is served
// from a tree that holds contrib/hello, which its root module requires, and aiops neither
// links nor pins it.
func TestContribManifestListsEveryReleasePluginUnchanged(t *testing.T) {
	repo, input, src, cache := contribSource(t)
	next := t.TempDir()
	if err := builder.Serve(modsrc.Tree(t, repo, src, "hello", contribVersion), contribVersion, next); err != nil {
		t.Fatal(err)
	}
	src = next
	modsrc.Fill(t, repo, src)
	for _, m := range []string{platform, hello} {
		gomod, err := os.ReadFile(filepath.Join(src, m, "@v", contribVersion+".mod")) // the paths need no escape
		var f *modfile.File
		if err == nil {
			f, err = modfile.Parse("go.mod", gomod, nil)
		}
		if err != nil || len(f.Replace) > 0 || slices.ContainsFunc(f.Require, func(r *modfile.Require) bool {
			return strings.HasPrefix(r.Mod.Path, platform+"/") && r.Mod.Version != contribVersion
		}) {
			t.Fatalf("the served go.mod of %s: %v\n%s", m, err, gomod)
		}
	}
	q := builder.Request{Input: input, Root: contribVersion, ModCache: src, Cache: cache, Out: filepath.Join(cache, "out")}
	attested := statements(t, repo)
	write := func(contrib string) boot.Distribution {
		q.Contrib = []byte(contrib)
		if contrib == "" {
			q.Contrib = nil
		}
		out, err := builder.ReleaseManifest(t.Context(), q, attested)
		if err != nil {
			t.Fatal(err)
		}
		return manifestOf(t, out)
	}
	aiops, contrib := write(""), write(contribInput)
	p, ok := contrib.Plugins["contrib/hello"]
	if !ok || p.Package != hello || !strings.Contains(string(p.Manifest), "id: contrib/hello") {
		t.Fatalf("the contrib plugin is %+v among %v", p, slices.Sorted(maps.Keys(contrib.Plugins)))
	}
	if st, err := boot.ReadAttestation("contrib/hello", p.Attestation); err != nil || st.Digest != fmt.Sprintf("sha256:%x", sha256.Sum256(p.Manifest)) {
		t.Errorf("the statement of the contrib plugin: %+v, %v", st, err)
	}
	delete(contrib.Plugins, "contrib/hello")
	if !reflect.DeepEqual(contrib.Plugins, aiops.Plugins) {
		t.Errorf("the plugins of the release differ in the contrib manifest: %v and %v", slices.Sorted(maps.Keys(contrib.Plugins)), slices.Sorted(maps.Keys(aiops.Plugins)))
	}
	if !reflect.DeepEqual(contrib.Release, aiops.Release) || !reflect.DeepEqual(contrib.Site, aiops.Site) || !reflect.DeepEqual(contrib.Serves, aiops.Serves) ||
		len(contrib.AcceptLicenses) > 0 {
		t.Errorf("the contrib manifest has other bindings, another required set, another serves or an accepted licence: %+v", contrib.Release)
	}
	if slices.ContainsFunc(aiops.Pins, func(p boot.DistPin) bool { return p.Path == hello }) || slices.ContainsFunc(aiops.Modules, func(m boot.DistModule) bool { return m.Path == hello }) {
		t.Error("aiops, whose root module requires the contrib module, pins or links it")
	}
	var added []string
	for _, m := range contrib.Modules {
		if !slices.Contains(aiops.Modules, m) {
			added = append(added, m.Path)
		}
	}
	for _, p := range contrib.Packages {
		if !slices.Contains(aiops.Packages, p) {
			added = append(added, p)
		}
	}
	for _, p := range contrib.Pins {
		if !slices.Contains(aiops.Pins, p) {
			added = append(added, "pin "+p.Path)
			if p.Version != contribVersion || p.Sum == "" || p.GoMod == "" || p.Unchecked {
				t.Errorf("the pin of the contrib module is %+v", p)
			}
		}
	}
	if want := []string{hello, hello, hello + "/internal/command", "pin " + hello}; !slices.Equal(added, want) {
		t.Errorf("the contrib manifest adds %v, want %v", added, want)
	}
	if len(contrib.Modules) != len(aiops.Modules)+1 || len(contrib.Packages) != len(aiops.Packages)+2 || len(contrib.Pins) != len(aiops.Pins)+1 {
		t.Errorf("the contrib manifest loses a module, a package or a pin of the release")
	}
}

// A contrib module that requires a module above the version that the release pins fails
// the build, naming the module, both versions and who requires it: a contrib module
// changes no release pin, and --allow-bump never applies to a release
// (08-profiles-roadmap-adrs.md L16; ADR-044 decision 10).
func TestContribModuleMayNotRaiseAPin(t *testing.T) {
	repo, input, src, cache := contribSource(t)
	gomod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	var f *modfile.File
	if err == nil {
		f, err = modfile.Parse("go.mod", gomod, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	const dep, raised = "golang.org/x/mod", "v0.999.0"
	i := slices.IndexFunc(f.Require, func(r *modfile.Require) bool { return r.Mod.Path == dep })
	if i < 0 {
		t.Fatalf("the root module requires no %s", dep)
	}
	pinned := f.Require[i].Mod.Version
	modsrc.Raise(t, src, dep, pinned, raised)
	contribModule(t, src, func(files map[string]string) {
		files["go.mod"] += "\nrequire " + dep + " " + raised + "\n"
		files["internal/command/semver.go"] = "package command\n\nimport _ \"" + dep + "/semver\"\n"
	})
	q := builder.Request{Input: input, Contrib: []byte(contribInput), Root: contribVersion, ModCache: src, Cache: cache, Out: filepath.Join(cache, "out"),
		AllowBump: []string{dep}}
	_, err = builder.ReleaseManifest(t.Context(), q, statements(t, repo))
	for _, want := range []string{dep + ", pinned by the release at " + pinned + ", is " + raised + " in this build, required by ", hello + "@" + contribVersion,
		"a contrib module changes no release pin"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a contrib module that raises %s: %v, want %q", dep, err, want)
		}
	}
}

// The site path refuses the owner contrib as before: a plugin module of dist.yaml whose
// path is under contrib/ of this repository, a copy that claims the path, and one of
// another path, each with an id under contrib/. A site that builds on aiops-contrib keeps
// the contrib plugins that its release records, at the version and the hashes of the pins
// (08-profiles-roadmap-adrs.md:404; ADR-060 decision 22).
func TestSiteBuildStillRefusesTheContribOwner(t *testing.T) {
	repo, input, src, cache := contribSource(t)
	contribModule(t, src, nil)
	q := builder.Request{Input: input, Root: contribVersion, ModCache: src, Cache: cache, Out: filepath.Join(cache, "out")}
	attested := statements(t, repo)
	aiops, err := builder.ReleaseManifest(t.Context(), q, attested)
	if err != nil {
		t.Fatal(err)
	}
	q.Contrib = []byte(contribInput)
	contrib, err := builder.ReleaseManifest(t.Context(), q, attested)
	if err != nil {
		t.Fatal(err)
	}
	site := func(release []byte, plugins string) (boot.Distribution, error) {
		yaml := filepath.Join(t.TempDir(), "dist.yaml")
		if err := os.WriteFile(yaml, []byte("release: "+releaseRef(t, release)+"\n"+plugins), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := builder.ReleaseManifest(t.Context(), builder.Request{DistYAML: yaml, Release: release, ModCache: src, Cache: cache,
			Out: filepath.Join(cache, "out")}, attested)
		if err != nil {
			return boot.Distribution{}, err
		}
		return manifestOf(t, out), nil
	}
	for _, path := range []string{hello, "example.test/hello"} {
		dir := filepath.Join(t.TempDir(), "hello")
		modsrc.Contrib(t, src, dir, "hello", contribVersion, nil)
		err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			return errors.Join(err, os.WriteFile(p, bytes.ReplaceAll(b, []byte(hello), []byte(path)), 0o644))
		})
		if err != nil {
			t.Fatal(err)
		}
		sum := modsrc.Zip(t, src, path, "v0.1.0", dir)
		_, err = site(aiops, fmt.Sprintf("plugins:\n  - {module: %s, version: v0.1.0, sum: %s}\n", path, sum))
		if want := path + " declares the id contrib/hello: the owner contrib is reserved"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a site's module %s with the id contrib/hello: %v, want %q", path, err, want)
		}
	}
	d, err := site(contrib, "plugins: []\n")
	if err != nil {
		t.Fatalf("a site on aiops-contrib: %v", err)
	}
	if p := d.Plugins["contrib/hello"]; p.Package != hello || !bytes.Equal(p.Attestation, manifestOf(t, contrib).Plugins["contrib/hello"].Attestation) {
		t.Errorf("a site on aiops-contrib holds the contrib plugin as %+v", p)
	}
}

// releaseRef stores the release artifact of the signed manifest in a registry of the case
// and returns its reference by digest.
func releaseRef(t testing.TB, manifest []byte) string {
	t.Helper()
	reg := ocitest.New(t, ocitest.Options{})
	const name = "aiops/release"
	m, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ocitest.ManifestType, "artifactType": "application/vnd.aiops.distribution.v1",
		"config": reg.Blob(name, ocitest.EmptyType, []byte("{}")), "layers": []ocitest.Descriptor{reg.Blob(name, operations.DistributionLayer, manifest)}})
	return reg.Host + "/" + name + "@" + reg.Manifest(name, "", ocitest.ManifestType, m).Digest
}

// withoutSuites writes the zip of the served root module in src again without the test files
// of the plugins whose suites need a test store, none of which the profile cli has a row of.
func withoutSuites(t testing.TB, src string) {
	t.Helper()
	file := filepath.Join(src, platform, "@v", contribVersion+".zip")
	z, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	stores := []string{"audit-chain", "blob-s3", "durable", "events-outbox", "http-server", "jobs-queue", "kek-local-file", "kv-postgres", "limiter", "secrets",
		"sql-platform", "sql-postgres", "tenant-directory", "tenant-handle"}
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, f := range z.File {
		rel := strings.Split(strings.TrimPrefix(f.Name, platform+"@"+contribVersion+"/"), "/")
		if strings.HasSuffix(f.Name, "_test.go") && rel[0] == "plugins" && slices.Contains(stores, rel[1]) {
			continue
		}
		if err := zw.Copy(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(zw.Close(), os.Remove(file), os.WriteFile(file, b.Bytes(), 0o644)); err != nil {
		t.Fatal(err)
	}
}
