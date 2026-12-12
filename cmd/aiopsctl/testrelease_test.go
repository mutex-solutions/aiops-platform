// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/sumdb/dirhash"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

// The test release (ADR-060 decisions 28 and 38): the builder takes test/release/dist.yaml,
// a release input in the form of dist/dist.yaml, and builds it from the repository's
// modules served at testVersion in two phases with a throwaway release key, as it builds
// the release (ADR-060 decisions 20 and 22; ADR-020 decision 13). The first phase runs
// the gate of dist build on a row of each plugin of the module table, printing each
// clause it does not evaluate, and the source pass, the import boundary and the suites
// and generated tests of each plugin, as on every release; its manifest's module table
// is the input's, the release table plus the dispatcher, the instantiable echoer, the
// caller, teststate and the provider of probe; and its pins hold the hashes of each of the six modules that it
// serves, sdk/remotehost among them, which no binary links. The second writes the server
// and the aiopsctl of that distribution, which embeds the binary that drives a remote
// process (G3-D33), and that aiopsctl boots on its built-in record with no trust.yaml and
// runs the case of the connector template of the template job on its pack, and that of
// the remote Go form of each registry that has one. It builds from nothing with the pinned toolchain module, so -short skips it and the CI job
// builder runs it.
func TestTestRelease(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the test release in two phases with the pinned toolchain; the CI job builder runs it")
	}
	host := goEnv(t, "GOMODCACHE")
	if _, err := os.Stat(filepath.Join(host, "cache", "download", builder.Toolchain, "@v", builder.ToolchainVersion+".zip")); err != nil {
		t.Skipf("the module cache holds no %s@%s: go mod download it to run this case (the CI job builder does)", builder.Toolchain, builder.ToolchainVersion)
	}
	ctx, repo := context.Background(), abs(t, filepath.Join("..", ".."))
	src, cache := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("GOPROXY", "")
	if err := builder.Serve(repo, testVersion, src); err != nil {
		t.Fatal(err)
	}
	modsrc.Fill(t, repo, src)
	input, err := os.ReadFile(filepath.Join(repo, "test", "release", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	in, err := boot.ParseDist("test/release/dist.yaml", input)
	if err != nil {
		t.Fatal(err)
	}
	def, err := os.ReadFile(filepath.Join(repo, "dist", "builder", "image.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	var progress bytes.Buffer
	q := builder.Request{Input: input, Root: testVersion, ModCache: src, Cache: filepath.Join(cache, "aiopsctl"), Out: filepath.Join(t.TempDir(), "first"), Progress: &progress}
	first, err := builder.Build(ctx, q)
	if err != nil {
		t.Fatalf("the first phase: %v\n%s", err, progress.String())
	}
	for _, want := range []string{"gate: check 4 Stability: not evaluated at dist build: no profile is composed\n",
		"gate: check 10 Attestation: not evaluated at dist build: ", "gate: check 7 Key and hook classes: not evaluated at dist build: signed: ",
		"boundary: the import boundary of github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate",
		"suites: go test github.com/mutex-solutions/aiops-platform/examples/caller "} {
		if !strings.Contains(progress.String(), want) {
			t.Errorf("the first phase printed no %q:\n%s", want, progress.String())
		}
	}
	d, err := boot.ReadDistribution("the test release manifest", first.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	var pkgs []string
	for _, p := range d.Plugins {
		pkgs = append(pkgs, p.Package)
	}
	if slices.Sort(pkgs); !slices.Equal(pkgs, in.Modules) {
		t.Errorf("the module table holds %v, the input lists %v", pkgs, in.Modules)
	}
	for _, id := range []string{"aiops/example-dispatch", "aiops/example-echoer", "aiops/example-caller", "aiops-test/test-state", "aiops/clock", "aiops/cli"} {
		if _, ok := d.Plugins[id]; !ok {
			t.Errorf("the module table lacks %s: %v", id, slices.Sorted(maps.Keys(d.Plugins)))
		}
	}
	if m, err := boot.ReadManifest("echoer", d.Plugins["aiops/example-echoer"].Manifest, boot.ManifestLenient); err != nil || !m.Instantiable {
		t.Errorf("the echoer of the test release is not instantiable: %v", err)
	}
	// The signed manifest records, for each of the six modules that the release serves,
	// the hash of its zip and of its go.mod as the module source serves them, whether or
	// not a release binary compiles it (ADR-044 decisions 37 and 40).
	for _, m := range []string{"", "/sdk", "/sdk/kernel", "/sdk/testkit", "/sdk/remote", "/sdk/remotehost"} {
		path := "github.com/mutex-solutions/aiops-platform" + m
		at := filepath.Join(src, path, "@v", testVersion) // the path needs no escape
		zip, err := dirhash.HashZip(at+".zip", dirhash.Hash1)
		mod, merr := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) { return os.Open(at + ".mod") })
		i := slices.IndexFunc(d.Pins, func(p boot.DistPin) bool { return p.Path == path && p.Version == testVersion })
		if err != nil || merr != nil || i < 0 || d.Pins[i].Sum != zip || d.Pins[i].GoMod != mod || d.Pins[i].Unchecked {
			t.Errorf("the signed manifest pins %s %s at index %d of %v; want the hashes %s and %s of its zip and go.mod (%v, %v)", path, testVersion, i, d.Pins, zip, mod, err, merr)
		}
	}

	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	sum := sha256.Sum256(der)
	bundle := []byte(`{"mediaType": "application/vnd.dev.sigstore.bundle.v0.3+json", "note": "the bundle of the test release manifest of this case"}`)
	q.Out = filepath.Join(t.TempDir(), "release")
	q.Signed = &builder.Signed{Manifest: first.Manifest, Bundle: bundle, Key: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), Definition: def}
	if _, err := builder.Build(ctx, q); err != nil {
		t.Fatalf("the second phase: %v\n%s", err, progress.String())
	}
	// No package of sdk/remotehost is linked for its pin: none is in the graph of the
	// server, of aiopsctl or of a suite binary that aiopsctl embeds, whose SBOM lists the
	// modules of each (ADR-044 decisions 30, 37 and 40).
	const remotehost = "github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	for _, p := range d.Packages {
		if p == remotehost || strings.HasPrefix(p, remotehost+"/") {
			t.Errorf("the server of the test release links %s", p)
		}
	}
	for _, f := range []string{"aiops/aiops.spdx.json", "aiopsctl/aiopsctl.spdx.json"} {
		if b, err := os.ReadFile(filepath.Join(q.Out, filepath.FromSlash(f))); err != nil || bytes.Contains(b, []byte(`"`+remotehost)) {
			t.Errorf("the SBOM %s names %s, or does not read: %v", f, remotehost, err)
		}
	}
	// The binary that drives a remote process (ADR-044 decisions 31, 32, 34 and 37): the
	// serves of the test release mark the test definition probe callback, which a plugin of
	// its table provides; the second phase compiled the binary and held it to the marks of
	// the serves, which fail closed on a callback whose fake it does not link; and the SBOM
	// of the builder image names it with its build list.
	sbom := tagged(t, filepath.Join(q.Out, "image"), "builder")["builder.spdx.json"]
	if s := d.Serves.Definitions["probe"]; len(s) != 1 || s[0].Remote != "callback" {
		t.Errorf("the test release serves probe as %+v, want one major marked callback", s)
	}
	for _, w := range []string{`"aiopsctl/suites/runtime-remote.test"`, `"google.golang.org/grpc"`} {
		if !bytes.Contains(sbom, []byte(w)) {
			t.Errorf("the SBOM of the builder image lists no %s", w)
		}
	}
	cmd := exec.Command(filepath.Join(q.Out, "aiopsctl", "aiopsctl"), "profile", "verify")
	cmd.Env = []string{"AIOPS_HOME=" + t.TempDir(), "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	b, err := cmd.CombinedOutput()
	want := fmt.Sprintf("the default release root, key %s, is trusted; the built-in record of %s is in use", base64.StdEncoding.EncodeToString(sum[:]), d.Digest)
	if err != nil || !strings.Contains(string(b), want) {
		t.Errorf("the aiopsctl of the test release with no trust.yaml: %v, want %q\n%s", err, want, b)
	}
	if _, err := os.Stat(filepath.Join(q.Out, "aiops", "aiops")); err != nil {
		t.Errorf("the second phase wrote no server: %v", err)
	}

	// The case of the connector template of the template job, which this job runs since it
	// builds the release (ADR-060 decision 24, note of 2026-11-26): plugin new connector of
	// the release's aiopsctl writes a pack of the release's instantiable echoer, and
	// plugin check fails each obligation of echoers once, on the suite binary that the
	// release embeds.
	work := t.TempDir()
	ctl := func(dir string, args ...string) (int, string) {
		cmd := exec.Command(filepath.Join(q.Out, "aiopsctl", "aiopsctl"), args...)
		cmd.Dir, cmd.Env = dir, []string{"AIOPS_HOME=" + t.TempDir(), "HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
		b, err := cmd.CombinedOutput()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), string(b)
	}
	if code, out := ctl(work, "plugin", "new", "connector", "acme/job-connector"); code != 0 {
		t.Fatalf("plugin new connector of the test release: exit %d\n%s", code, out)
	}
	code, out := ctl(filepath.Join(work, "job-connector"), "plugin", "check")
	var failed []string
	for _, l := range strings.Split(out, "\n") {
		if id, ok := strings.CutSuffix(strings.TrimSpace(l), ": the obligation failed"); ok {
			failed = append(failed, id)
		}
	}
	if code != 1 || !strings.Contains(out, "step 5 conformance: fail\n") || !slices.Equal(failed, echoers.Obligations) {
		t.Errorf("plugin check of the connector pack: exit %d, the failed obligations %v; want step 5 failing each of %v once\n%s", code, failed, echoers.Obligations, out)
	}

	// The case of the remote Go form of the template job (ADR-061 decision 51; G3-D33):
	// on the aiopsctl of the test release, which embeds the binary that drives a remote
	// process, the form of each registry that has one, its modules from the module
	// source of the release, passes steps 1 to 4, step 4 in the runtime remote with the
	// entrypoint compiled from ./cmd/<name>, and fails step 5 with one line per obligation
	// of its suite that the stubs of the form fail. In the runtime remote the kernel side
	// meets two obligations of each suite whatever the plugin does: it ends a call whose
	// context is cancelled before the call leaves the kernel (<registry>/cancel), and
	// drops the contribution of a released fiber from the registry (<registry>/release),
	// so those two pass on the stubs (section 4 (an) 6 of the S2b report). No step needs a
	// container runtime.
	env := []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GOPROXY=file://" + src, "GOSUMDB=off", "GOFLAGS=-mod=mod -modcacherw",
		"GOTOOLCHAIN=local", "GOCACHE=" + goEnv(t, "GOCACHE"), "GOMODCACHE=" + t.TempDir()}
	run := func(dir, name string, args ...string) (int, string) {
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Env = dir, append([]string{"AIOPS_HOME=" + t.TempDir()}, env...)
		b, err := cmd.CombinedOutput()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), string(b)
	}
	bin := filepath.Join(q.Out, "aiopsctl", "aiopsctl")
	for reg, obligations := range map[string][]string{"echoers": echoers.Obligations, "stampers": stampers.Obligations} {
		if code, out := run(work, bin, "plugin", "new", reg, "acme/job-"+reg+"-remote", "--lang", "go", "--runtime", "remote"); code != 0 {
			t.Fatalf("plugin new %s --runtime remote of the test release: exit %d\n%s", reg, code, out)
		}
		dir := filepath.Join(work, "job-"+reg+"-remote")
		run(dir, bin, "plugin", "check", "--write")
		if code, out := run(dir, "go", "mod", "tidy", "-e"); code != 0 {
			t.Fatalf("go mod tidy of the remote Go form of %s: exit %d\n%s", reg, code, out)
		}
		code, out := run(dir, bin, "plugin", "check")
		var failed []string
		for _, l := range strings.Split(out, "\n") {
			if id, ok := strings.CutSuffix(strings.TrimSpace(l), ": the obligation failed"); ok {
				failed = append(failed, id)
			}
		}
		for _, w := range []string{"step 1 manifest: pass\n", "step 2 parity: pass\n", "step 3 static: pass\n", "step 4 alone: pass\n", "step 5 conformance: fail\n"} {
			if !strings.Contains(out, w) {
				t.Errorf("plugin check of the remote Go form of %s prints no %q", reg, w)
			}
		}
		want := slices.DeleteFunc(slices.Clone(obligations), func(id string) bool { return id == reg+"/cancel" || id == reg+"/release" })
		slices.Sort(want)
		if code != 1 || !slices.Equal(slices.Sorted(slices.Values(failed)), want) {
			t.Errorf("plugin check of the remote Go form of %s: exit %d, the failed obligations %v; want step 5 failing each of %v once\n%s", reg, code, failed, want, out)
		}
	}

	// The case of the Python template of the template job (ADR-061 decision 51; G4-D24 and
	// G4-D37): on the aiopsctl of the test release, plugin new --lang python writes the
	// plugin and aiops-sdk manifest writes its manifest; plugin check passes steps 1 to 4
	// through the entrypoint `python -m <pkg>`, and fails step 5 with one line per
	// obligation that the stubs fail, the lines that the remote Go form fails. The
	// template's own test, run with pytest, fails through host() on the same stubs, since
	// the fixture runs the check of the plugin.
	expectfail.Run(t, "the Python template of the registries is not written yet", func(t testing.TB) {
		py := cmp.Or(os.Getenv("AIOPS_PYTHON"), "python")
		sdk := cmp.Or(os.Getenv("AIOPS_SDK"), "aiops-sdk")
		pyenv := append(slices.Clone(env), "AIOPSCTL="+bin)
		runWith := func(dir, name string, args ...string) (int, string) {
			cmd := exec.Command(name, args...)
			cmd.Dir, cmd.Env = dir, append([]string{"AIOPS_HOME=" + t.TempDir()}, pyenv...)
			b, err := cmd.CombinedOutput()
			if err != nil && cmd.ProcessState == nil {
				t.Fatal(err)
			}
			return cmd.ProcessState.ExitCode(), string(b)
		}
		for reg, obligations := range map[string][]string{"echoers": echoers.Obligations, "stampers": stampers.Obligations} {
			if code, out := run(work, bin, "plugin", "new", reg, "acme/job-"+reg+"-python", "--lang", "python"); code != 0 {
				t.Fatalf("plugin new %s --lang python of the test release: exit %d\n%s", reg, code, out)
			}
			dir := filepath.Join(work, "job-"+reg+"-python")
			if _, err := os.Stat(filepath.Join(dir, "plugin.yaml")); err == nil {
				t.Errorf("plugin new wrote a plugin.yaml, and aiops-sdk manifest writes the whole of it")
			}
			if code, out := runWith(dir, sdk, "manifest", dir); code != 0 {
				t.Fatalf("aiops-sdk manifest of the Python template of %s: exit %d\n%s", reg, code, out)
			}
			code, out := run(dir, bin, "plugin", "check")
			var failed []string
			for _, l := range strings.Split(out, "\n") {
				if id, ok := strings.CutSuffix(strings.TrimSpace(l), ": the obligation failed"); ok {
					failed = append(failed, id)
				}
			}
			for _, w := range []string{"step 1 manifest: pass\n", "step 2 parity: pass\n", "step 3 static: pass\n", "step 4 alone: pass\n", "step 5 conformance: fail\n"} {
				if !strings.Contains(out, w) {
					t.Errorf("plugin check of the Python template of %s prints no %q\n%s", reg, w, out)
				}
			}
			want := slices.DeleteFunc(slices.Clone(obligations), func(id string) bool { return id == reg+"/cancel" || id == reg+"/release" })
			slices.Sort(want)
			if code != 1 || !slices.Equal(slices.Sorted(slices.Values(failed)), want) {
				t.Errorf("plugin check of the Python template of %s: exit %d, the failed obligations %v; want each of %v once\n%s", reg, code, failed, want, out)
			}
			pycode, pyout := runWith(dir, py, "-I", "-B", "-m", "pytest", "-p", "no:cacheprovider", "-q", "tests")
			if pycode == 0 || !slices.ContainsFunc(obligations, func(id string) bool { return strings.Contains(pyout, id) }) {
				t.Errorf("the template's own test of %s with pytest: exit %d; want the failure of host() on the stubs, naming an obligation\n%s", reg, pycode, pyout)
			}
		}
	})
}

// tagged returns, by layerNames, the files of the one layer of the image that the OCI
// image layout dir tags tag.
func tagged(t *testing.T, dir, tag string) map[string][]byte {
	t.Helper()
	var index struct {
		Manifests []struct {
			Digest      string
			Annotations map[string]string
		}
	}
	var m struct{ Layers []struct{ Digest string } }
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err == nil {
		err = json.Unmarshal(raw, &index)
	}
	digest := ""
	for _, e := range index.Manifests {
		if e.Annotations["org.opencontainers.image.ref.name"] == tag {
			digest = e.Digest
		}
	}
	if err == nil && digest != "" {
		raw, err = os.ReadFile(filepath.Join(dir, "blobs", "sha256", strings.TrimPrefix(digest, "sha256:")))
	}
	if err == nil && digest != "" {
		err = json.Unmarshal(raw, &m)
	}
	if err != nil || digest == "" || len(m.Layers) != 1 {
		t.Fatalf("the layout %s holds no image of one layer tagged %s: %v", dir, tag, err)
	}
	return layerNames(t, dir, m.Layers[0].Digest)
}
