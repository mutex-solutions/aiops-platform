// SPDX-License-Identifier: Apache-2.0

package contrib

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// version is the version at which the exit serves the modules of the repository, a pre-release
// that no tag carries.
const version = "v0.2.0-s6a.exit"

// image is one server image of the release.
type image struct {
	server   string // aiops, taken out of the image; on a runtime the reference of the image
	aiopsctl string // of the same distribution
	manifest []byte // signed
	layout   string // the OCI layout of the image
	sbom     string // of the image
}

// release is what the exit builds: the two images, the T3 of aiops as a program, and the directory
// that holds it and the programs of buildTools.
type release struct {
	aiops, contrib image
	tools          string
}

// imagesVar names the directory of a built release: the test that builds leaves it there, and
// TestS6aExit takes it from there, so that one build serves the host and both runtimes.
const imagesVar = "AIOPS_S6A_IMAGES"

// TestS6aExitOnTheHost is the S6a exit with a kernel on the host (08-profiles-roadmap-adrs.md
// section 2.2; ADR-067, "Exit, made checkable"): the two images are built from the served modules,
// and the server of each, taken out of its image, runs as a process of this host on the stores of
// AIOPS_TEST_DSN and AIOPS_TEST_S3.
func TestS6aExitOnTheHost(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two releases from nothing; make s6a-exit-host runs it")
	}
	dir := os.Getenv(imagesVar)
	if dir == "" {
		dir = t.TempDir()
	}
	build(t, dir)
	exits(t, nil, load(t, dir))
}

// TestS6aExit is the same exit with a kernel in a container, on the runtime that
// AIOPS_REMOTE_RUNTIME names: the server of each image runs from the image, in the container form of
// ADR-047 decision 15, with its internal listener on the routed network alone, on Podman for the
// container itself alone, and published on the loopback of this host, where aiopsctl runs
// (ADR-067 decision 10). The test starts its own stores.
func TestS6aExit(t *testing.T) {
	prog := os.Getenv("AIOPS_REMOTE_RUNTIME")
	if testing.Short() || prog == "" {
		t.Skip("needs a container runtime; make s6a-exit-docker runs it on Docker and make s6a-exit-podman on Podman")
	}
	if prog != "docker" && prog != "podman" {
		t.Fatalf("AIOPS_REMOTE_RUNTIME is %q; the exit runs on docker or podman", prog)
	}
	dir := os.Getenv(imagesVar)
	_, err := os.Stat(filepath.Join(dir, "aiops-contrib"))
	built := dir != "" && err == nil
	if dir == "" {
		dir = t.TempDir()
	}
	tools := dir
	if !built {
		tools = t.TempDir()
		buildTools(t, tools)
	}
	on := newEngine(t, prog, tools)
	if !built {
		build(t, dir)
	}
	r := load(t, dir)
	r.aiops.server, r.contrib.server = on.pull(t, r.aiops), on.pull(t, r.contrib)
	exits(t, on, r)
}

// exits runs the steps of the exit on the two images of r, on the host or, with on, in containers.
func exits(t *testing.T, on *engine, r release) {
	s, other, aiops, contrib := newSiteOn(t, on), newSiteOn(t, on), r.aiops, r.contrib
	t.Run("X1", func(t *testing.T) { sameButContrib(t, aiops, contrib) })
	// Each server is of the whole test, since X4 and X5 go on with that of aiops-contrib.
	want, got := other.start(t, aiops.server), s.start(t, contrib.server)
	t.Run("X2", func(t *testing.T) {
		if !slices.Equal(got, want) || !slices.Contains(got, "blob-s3") {
			t.Errorf("aiops-contrib runs the rows %v, and aiops %v", got, want)
		}
		if out := s.ctl(t, contrib, 0, "profile", "render", "--profile", profile, "--dump").Out; !strings.Contains(out, "row blob-dir plugin=contrib/blob-dir enabled=false ") {
			t.Errorf("the dump of %s has no disabled row blob-dir:\n%s", profile, out)
		}
	})
	t.Run("X3", func(t *testing.T) {
		passesT3(t, on, r, aiops)
		passesT3(t, on, r, contrib)
	})
	t.Run("X4", func(t *testing.T) { s.swapsBlob(t, contrib) })
	t.Run("X5 and X6", func(t *testing.T) { s.installsFromAnIndex(t, contrib) })
	// Each operation so far has its row on the chain of the platform, by the site operator.
	t.Run("audit", func(t *testing.T) {
		want := []string{"plugin.enable blob-dir rejected", "plugin.enable blob-dir passed", "plugin.enable blob-s3 rejected", "plugin.enable blob-s3 passed", "plugin.install acme/runbooks passed"}
		if got := s.chain(t); !slices.Equal(got, want) {
			t.Errorf("the audit chain holds the operations %q, want %q", got, want)
		}
	})
	t.Run("the site operator", func(t *testing.T) { s.operates(t, contrib) })
}

// buildTools writes the static programs that a runtime needs beside the images, by their names in
// dir: teststores, which forwards a port to a store, and exitnet, which serves files.
func buildTools(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"build", "-o", filepath.Join(dir, "teststores"), "./tools/teststores"},
		{"build", "-o", filepath.Join(dir, "exitnet"), "./test/internal/exitenv/testdata/exitnet"}, {"test", "-c", "-o", filepath.Join(dir, "t3.test"), "./cmd/aiops"}} {
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir, cmd.Env = filepath.Join("..", ".."), append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly -tags=grpcnotrace") // static, and so with no race detector
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

// build builds aiops and aiops-contrib as the release pipeline does, in one step: both from
// the same served modules, each in two phases with one release key, and with every suite of its
// plugins on the test stores. It leaves them in dir, with the programs of the exit.
func build(t *testing.T, dir string) {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if old, _ := os.ReadDir(dir); len(old) > 0 {
		t.Fatalf("%s holds the build of another run: the exit builds what it runs", dir)
	}
	buildTools(t, dir)
	src, cache := t.TempDir(), t.TempDir()
	if err := builder.Serve(repo, version, src); err != nil {
		t.Fatal(err)
	}
	modsrc.Fill(t, repo, src)
	of := func(name string, contrib []byte) {
		var progress bytes.Buffer
		q := builder.Request{Input: file(t, repo, "dist/dist.yaml"), Contrib: contrib, Root: version, ModCache: src, Cache: cache,
			DSN: os.Getenv("AIOPS_TEST_DSN"), S3: os.Getenv(builder.S3Var), Out: filepath.Join(t.TempDir(), "first"), Progress: &progress}
		first, err := builder.Build(t.Context(), q)
		if err != nil || len(first.Unchecked) > 0 {
			t.Fatalf("%s, the first phase: %v, checked against nothing %q\n%s", name, err, first.Unchecked, progress.String())
		}
		bundle, pub := trusted.Sign(t, first.Manifest)
		q.Out = filepath.Join(t.TempDir(), name)
		q.Signed = &builder.Signed{Manifest: first.Manifest, Bundle: bundle, Key: pub, Definition: file(t, repo, "dist/builder/image.yaml")}
		built, err := builder.Build(t.Context(), q)
		if err != nil {
			t.Fatalf("%s, the second phase: %v\n%s", name, err, progress.String())
		}
		to := filepath.Join(dir, name)
		if err := errors.Join(os.CopyFS(filepath.Join(to, "image"), os.DirFS(built.Image)), os.CopyFS(filepath.Join(to, "aiopsctl"), os.DirFS(filepath.Dir(built.Aiopsctl)))); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(to, "distribution.yaml"), first.Manifest)
	}
	of("aiops", nil)
	of("aiops-contrib", file(t, repo, "dist/contrib.yaml"))
}

// load reads what build left in dir.
func load(t *testing.T, dir string) release {
	t.Helper()
	of := func(name string) image {
		at := filepath.Join(dir, name)
		img := image{layout: filepath.Join(at, "image"), aiopsctl: filepath.Join(at, "aiopsctl", "aiopsctl"), manifest: file(t, at, "distribution.yaml")}
		img.server = unpack(t, img.layout)
		img.sbom = string(file(t, filepath.Dir(img.server), "aiops.spdx.json"))
		return img
	}
	return release{aiops: of("aiops"), contrib: of("aiops-contrib"), tools: dir}
}

func file(t *testing.T, repo, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// unpack writes the files of the image that the layout dir tags latest, as a container runtime
// does, and returns the program that the image starts.
func unpack(t *testing.T, dir string) string {
	t.Helper()
	index, at := exitenv.ReadIndex(t, dir), -1
	for i, d := range index {
		if d.Annotations["org.opencontainers.image.ref.name"] == "latest" {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("the layout %s holds no image tagged latest", dir)
	}
	m := exitenv.ManifestOf(t, dir, index[at])
	var config struct {
		OS, Architecture string
		Config           struct{ Entrypoint []string }
	}
	if err := json.Unmarshal(exitenv.Blob(t, dir, m.Config), &config); err != nil || !slices.Equal(config.Config.Entrypoint, []string{"/aiops"}) || config.OS != "linux" || config.Architecture != "amd64" {
		t.Fatalf("the image is of %s/%s and starts %q, %v", config.OS, config.Architecture, config.Config.Entrypoint, err)
	}
	if len(m.Layers) != 1 {
		t.Fatalf("the image has %d layers: one, on no base layer", len(m.Layers))
	}
	var layer io.Reader = bytes.NewReader(exitenv.Blob(t, dir, m.Layers[0]))
	if strings.HasSuffix(m.Layers[0].MediaType, "gzip") {
		z, err := gzip.NewReader(layer)
		if err != nil {
			t.Fatal(err)
		}
		layer = z
	}
	root := t.TempDir()
	for r := tar.NewReader(layer); ; {
		h, err := r.Next()
		if err == io.EOF {
			return filepath.Join(root, "aiops")
		}
		if err == nil && h.Typeflag == tar.TypeReg {
			to := filepath.Join(root, filepath.Clean("/"+h.Name))
			var b []byte
			b, err = io.ReadAll(r)
			err = errors.Join(err, os.MkdirAll(filepath.Dir(to), 0o755), os.WriteFile(to, b, h.FileInfo().Mode().Perm()))
		}
		if err != nil {
			t.Fatalf("the layer of the image: %v", err)
		}
	}
}

// sameButContrib holds the signed manifest of aiops-contrib to that of aiops with the plugins of
// contrib/ beside it: each binding, the required set, the definitions and the pins of aiops
// unchanged, and no accepted licence.
// The SBOM and the licence texts of the image name the module.
func sameButContrib(t *testing.T, aiops, contrib image) {
	t.Helper()
	read := func(b []byte) boot.Distribution {
		d, err := boot.ReadDistribution("distribution.yaml", b)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, c := read(aiops.manifest), read(contrib.manifest)
	ours := []string{"contrib/blob-dir", "contrib/signal-ingest-sample"}
	for id, p := range c.Plugins {
		if own, ok := a.Plugins[id]; ok && (own.Package != p.Package || !bytes.Equal(own.Manifest, p.Manifest) || !bytes.Equal(own.Attestation, p.Attestation)) {
			t.Errorf("%s differs in aiops-contrib", id)
		} else if !ok && !slices.Contains(ours, id) {
			t.Errorf("aiops-contrib adds %s", id)
		}
	}
	for id, halves := range map[string]string{"contrib/blob-dir": `"halves":["obligations","guard"]`, "contrib/signal-ingest-sample": `"halves":["obligations"]`} {
		st, err := boot.ReadAttestation(id, c.Plugins[id].Attestation)
		if err != nil || !strings.Contains(string(c.Plugins[id].Attestation), halves) {
			t.Errorf("the statement of %s: %+v, %v", id, st, err)
		}
	}
	for _, b := range c.Release.Consumers { // what dist.yaml binds of contrib/
		b.Plugins = slices.DeleteFunc(slices.Clone(b.Plugins), func(id string) bool { return id == "contrib/blob-dir" })
		i := slices.IndexFunc(a.Release.Consumers, func(x boot.Binding) bool { return x.Key == b.Key })
		if i < 0 || !slices.Equal(a.Release.Consumers[i].Plugins, b.Plugins) {
			t.Errorf("aiops-contrib binds %s to %v", b.Key, b.Plugins)
		}
	}
	consumers := len(a.Release.Consumers) == len(c.Release.Consumers)
	a.Release.Consumers, c.Release.Consumers = nil, nil
	if !consumers || len(c.Plugins) != len(a.Plugins)+len(ours) || !reflect.DeepEqual(a.Release, c.Release) || !reflect.DeepEqual(a.Serves, c.Serves) || len(a.AcceptLicenses)+len(c.AcceptLicenses) > 0 {
		t.Errorf("aiops-contrib has %d plugins beside %d, or another binding, required set or definition, or accepts a licence", len(c.Plugins), len(a.Plugins))
	}
	for _, p := range a.Pins {
		if !slices.Contains(c.Pins, p) {
			t.Errorf("aiops-contrib has another pin of %s than %s", p.Path, p.Version)
		}
	}
	for name, img := range map[string]image{"aiops": aiops, "aiops-contrib": contrib} {
		for _, id := range ours {
			if got := strings.Contains(img.sbom, "aiops-platform/"+id); got != (name == "aiops-contrib") {
				t.Errorf("the SBOM of %s names %s: %t", name, id, got)
			}
		}
	}
}

// passesT3 runs on the server of img the T3 of aiops, which boots the shipped profile dev, from the
// package of its own that holds it, so that what a later step adds to it runs here too. On a
// runtime the image itself is the server, on the network of this host, where the stores of the
// test are.
func passesT3(t *testing.T, on *engine, r release, img image) {
	t.Helper()
	dir, server := t.TempDir(), img.server
	if on != nil {
		server = on.program(t, img.server, dir)
	}
	manifest := filepath.Join(dir, "distribution.yaml")
	write(t, manifest, img.manifest)
	cmd := exec.CommandContext(t.Context(), filepath.Join(r.tools, "t3.test"), "-test.count=1", "-test.v", "-test.run=^TestBootsTheShippedDevProfile$")
	cmd.Dir = filepath.Join("..", "..", "cmd", "aiops")
	cmd.Env = append(os.Environ(), "TMPDIR="+dir, "AIOPS_T3_SERVER="+server, "AIOPS_T3_MANIFEST="+manifest)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestBootsTheShippedDevProfile") {
		t.Errorf("the T3 of aiops on %s: %v\n%s", img.server, err, out)
	}
}

// ctl runs the aiopsctl of img on the site, in its work directory, and requires its exit code.
func (s *site) ctl(t *testing.T, img image, code int, args ...string) exitenv.Result {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), img.aiopsctl, args...)
	var out, errOut strings.Builder
	cmd.Dir, cmd.Stdout, cmd.Stderr = s.work, &out, &errOut
	cmd.Env = []string{"AIOPS_HOME=" + s.home, "HOME=" + s.home, "PATH=" + os.Getenv("PATH"), "AIOPS_KEY_PASSWORD=a throwaway key of the exit"}
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	r := exitenv.Result{Code: cmd.ProcessState.ExitCode(), Out: out.String(), ErrOut: errOut.String()}
	if r.Code != code {
		t.Fatalf("aiopsctl %q: exit %d, want %d\n%s%s", args, r.Code, code, r.Out, r.ErrOut)
	}
	return r
}

// swapsBlob enables contrib/blob-dir in place of blob-s3 in the running process, and goes back:
// each way is refused while the provider that runs holds an object, and changes nothing then
// (ADR-064 decision 30).
func (s *site) swapsBlob(t *testing.T, img image) {
	const object = "aiops/default/acme/keeper/object"
	dir := s.blobs
	put := map[string]func() error{
		"blob-s3": func() error { return s.bucket.Put(t.Context(), object, []byte("v")) },
		"blob-dir": func() error {
			at := filepath.Join(dir, filepath.FromSlash(object))
			return errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, []byte("v"), 0o600))
		},
	}
	remove := map[string]func() error{
		"blob-s3":  func() error { return s.bucket.Delete(t.Context(), object) },
		"blob-dir": func() error { return os.RemoveAll(filepath.Join(dir, "aiops")) },
	}
	layer := string(file(t, filepath.Dir(s.layer()), filepath.Base(s.layer())))
	for _, c := range []struct{ from, to string }{{"blob-s3", "blob-dir"}, {"blob-dir", "blob-s3"}} {
		if err := put[c.from](); err != nil {
			t.Fatal(err)
		}
		// The operator writes both rows, the one that leaves disabled, and plugin enable the other.
		write(t, s.layer(), fmt.Appendf(nil, "%s- {id: blob-s3, enabled: false}\n- {id: blob-dir, enabled: false, config: {dir: %q}}\n", layer, dir))
		if r := s.ctl(t, img, 1, "plugin", "enable", c.to, "--profile", profile); !strings.Contains(r.ErrOut, fmt.Sprintf(`Drained() of "blob" is false for row %q`, c.from)) {
			t.Errorf("enable %s while %s holds an object: %s", c.to, c.from, r.ErrOut)
		}
		if rows := s.rows(t); !slices.Contains(rows, c.from) || slices.Contains(rows, c.to) {
			t.Fatalf("the refused swap leaves the rows %v", rows)
		}
		if err := remove[c.from](); err != nil {
			t.Fatal(err)
		}
		if r := s.ctl(t, img, 0, "plugin", "enable", c.to, "--profile", profile); !strings.Contains(r.ErrOut, "result passed, generation ") {
			t.Fatalf("enable %s did not commit in the running process: %s", c.to, r.ErrOut)
		}
		s.until(t, func(rows []string) bool { return slices.Contains(rows, c.to) && !slices.Contains(rows, c.from) })
	}
	write(t, s.layer(), []byte(layer)) // which says what runs
}

// installsFromAnIndex composes, signs and publishes an index in the test, finds a pack in it and
// installs the pack by id and version into the running process. Before that a document that
// another key signed, and after it one with a lower serial and one that has expired, are refused,
// the first before anything reads it (ADR-067 decision 14).
func (s *site) installsFromAnIndex(t *testing.T, img image) {
	do := func(args ...string) exitenv.Result { t.Helper(); return s.ctl(t, img, 0, args...) }
	at := func(name string) string { return filepath.Join(s.work, filepath.FromSlash(name)) }
	reg := ocitest.New(t, ocitest.Options{})
	web := httptest.NewServer(http.FileServer(http.Dir(s.work)))
	t.Cleanup(web.Close)
	s.serves(t, web.Listener.Addr().String(), s.work, img.server)
	// asks has the plugin manager of the process search the index, as an operator with no aiopsctl
	// does: it reads the index itself, through the dialer (ADR-067 decisions 10 and 14).
	asks := func() (int, string) {
		t.Helper()
		return harness.AskAsSite(t, s.home, "POST "+pluginmanager.Root+"/search", `{"query":"runbooks"}`)
	}

	const id = "acme/runbooks"
	manifest := []byte(`manifestVersion: "1.0"
id: ` + id + `
version: 0.1.0
title: Acme runbooks
description: Texts for the person on call.
license: Apache-2.0
publisher: {id: acme}
source: https://example.com/acme/runbooks
support: {url: "https://example.com/acme/help"}
stability: experimental
scope: [process]
runtimes: []
requires: {definitions: {}}
`)
	write(t, at("pack/plugin.yaml"), manifest)
	write(t, at("pack/bundle.yaml"), []byte("[]\n"))
	write(t, at("pack/content/disk-full.md"), []byte("# The disk is full\n"))
	write(t, at("pack/fixtures/scenario/echo.json"), []byte(`{"calls": []}`)) // it has no row to call
	for _, key := range []string{"author", "index", "other"} {
		do("key", "generate", key)
	}
	do("plugin", "pack", "pack", "--out", "out")
	do("plugin", "sign", "--key", "author.key", "--out", "out")
	spec := strings.TrimSpace(do("plugin", "push", reg.Host+"/"+id, "--out", "out").Out)
	_, digest, _ := strings.Cut(spec, "@")
	// The attestation that the entry names is what the layout holds beside the artifact.
	var statement string
	for _, d := range exitenv.ReadIndex(t, at("out")) {
		if m := exitenv.ManifestOf(t, at("out"), d); m.Annotations[exitenv.PredicateKey] == exitenv.AttestationURI {
			statement = m.Layers[0].Digest.String()
		}
	}
	entry, err := json.Marshal(map[string]any{"id": id, "publisher": map[string]any{"id": "acme", "keys": []string{string(file(t, s.work, "author.pub"))}},
		"title": "Acme runbooks", "description": "Texts for the person on call.", "source": "https://example.com/acme/runbooks",
		"support": map[string]string{"url": "https://example.com/acme/help"},
		"versions": []any{map[string]any{"version": "0.1.0", "artifact": spec, "manifestDigest": fmt.Sprintf("sha256:%x", sha256.Sum256(manifest)), "runtimes": []string{},
			"license": "Apache-2.0", "requires": map[string]any{"definitions": map[string]any{}}, "attestations": []any{map[string]string{"type": exitenv.AttestationURI, "digest": statement}}}}})
	if err != nil {
		t.Fatal(err)
	}
	write(t, at("repo/plugins/acme/runbooks.yaml"), entry)
	write(t, at("release.yaml"), img.manifest)
	write(t, at("repo/index.yaml"), []byte("name: project\nlifetime: 24h\n"))
	compose := func(name string, more ...string) {
		t.Helper()
		do(append([]string{"index", "compose", "repo", "--out", name, "--against", "0.1.0=release.yaml"}, more...)...)
	}
	publish := func(name, key string) {
		t.Helper()
		do("index", "sign", name, "--key", key)
		for _, f := range []string{name, name + ".sigstore.json"} {
			write(t, at(strings.Replace(f, name, "served.json", 1)), file(t, s.work, f))
		}
	}
	do("trust", "add", "author.pub", "--ids", "acme/*")
	compose("first.json")
	publish("first.json", "other.key")
	do("index", "add", "project", web.URL+"/served.json", "--key", "index.pub", "--ids", "acme/*")
	refused := func(want string) {
		t.Helper()
		for _, args := range [][]string{{"plugin", "search"}, {"plugin", "install", id + "@0.1.0", "--profile", profile}} {
			if r := s.ctl(t, img, 1, args...); r.Out != "" || !strings.Contains(r.ErrOut, want) {
				t.Errorf("%q says %q and %q, want %q", args, r.Out, r.ErrOut, want)
			}
		}
		if code, text := asks(); code == http.StatusOK || !strings.Contains(text, want) {
			t.Errorf("a search of the plugin manager answers %d %s, want %q", code, text, want)
		}
	}
	refused("does not verify with the key of the index, and nothing reads the document")

	publish("first.json", "index.key")
	compose("second.json", "--previous", "first.json", "--key", "index.pub")
	publish("second.json", "index.key")
	if r := do("plugin", "search", "runbooks"); !strings.HasPrefix(r.Out, id+"@0.1.0: Acme runbooks (index project)\n") || !strings.Contains(r.Out, "spec: "+spec+"\n") {
		t.Errorf("plugin search: %q", r.Out)
	}
	if code, text := asks(); code != http.StatusOK || !strings.Contains(text, spec) {
		t.Errorf("a search of the plugin manager answers %d %s, want %s", code, text, spec)
	}
	if r := do("plugin", "install", id+"@0.1.0", "--profile", profile); !strings.Contains(r.ErrOut, "the index project lists "+id+"@0.1.0 at "+spec) {
		t.Errorf("plugin install by id: %s", r.ErrOut)
	}
	if lock := string(file(t, s.home, "profiles/"+profile+"/plugins.lock")); !strings.Contains(lock, "{id: "+id+", digest: "+digest+",") {
		t.Errorf("plugins.lock names no %s: %s", digest, lock)
	}
	s.rows(t)

	publish("first.json", "index.key")
	refused("serial")
	// A document that nobody composed again in time: compose takes no lifetime under an hour and
	// index sign no document past its end, so the test signs the second one again as the third,
	// with an end that it then waits for.
	second := file(t, s.work, "second.json")
	var doc struct {
		Serial  int
		Expires string
	}
	if err := json.Unmarshal(second, &doc); err != nil || doc.Serial != 2 || doc.Expires == "" {
		t.Fatalf("the second document: %+v, %v", doc, err)
	}
	third := regexp.MustCompile(`("serial": *)2\b`).ReplaceAll(second, []byte("${1}3"))
	end := time.Now().Add(15 * time.Second).UTC().Truncate(time.Second)
	third = bytes.Replace(third, []byte(doc.Expires), []byte(end.Format(time.RFC3339)), 1)
	write(t, at("third.json"), third)
	publish("third.json", "index.key")
	time.Sleep(time.Until(end))
	refused("expired")
}
