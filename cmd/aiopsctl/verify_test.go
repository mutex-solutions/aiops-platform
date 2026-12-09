// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

// plugin verify and plugin smoke of remote code on a container runtime (ADR-061 decisions
// 54, 55, 71 and 74 to 85; ADR-020 decisions 34 and 38; ADR-063 decision 37; G3-D14,
// G3-D25, G3-D28, G3-D38, G3-D40): on the aiopsctl of the test release, which embeds the
// binary that drives a remote process (ADR-044 decision 34), and on the artifact of
// examples/echoer-remote. The server image of the test release is pushed to a registry of
// the case, and image.yaml of the site home names it by a reference of that registry,
// which the runtime holds, as the kernel container of a site runs it (ADR-061 decision
// 81). The release aiopsctl runs as a process of its own.

// releasedVar names a directory that holds the test release, written on the host by
// TestBuildTheTestRelease for the machine of make systemd-units, which has no module
// source of the pinned toolchain.
const releasedVar = "AIOPS_CASE_RELEASED"

// testRelease returns the output directory of the test release: the one that releasedVar
// names, or one built in its two phases as TestTestRelease builds it.
func testRelease(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv(releasedVar); dir != "" {
		return dir
	}
	host := goEnv(t, "GOMODCACHE")
	if _, err := os.Stat(filepath.Join(host, "cache", "download", builder.Toolchain, "@v", builder.ToolchainVersion+".zip")); err != nil {
		t.Fatalf("the module cache holds no %s@%s, which the test release builds with: go mod download it", builder.Toolchain, builder.ToolchainVersion)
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
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	q.Out = filepath.Join(t.TempDir(), "release")
	q.Signed = &builder.Signed{Manifest: first.Manifest, Bundle: []byte(`{"mediaType": "application/vnd.dev.sigstore.bundle.v0.3+json", "note": "the bundle of the test release of this case"}`),
		Key: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), Definition: def}
	if _, err := builder.Build(ctx, q); err != nil {
		t.Fatalf("the second phase: %v\n%s", err, progress.String())
	}
	return q.Out
}

// TestBuildTheTestRelease writes the test release into the directory that
// AIOPS_CASE_RELEASE names, on the host, for the machine of make systemd-units
// (releasedVar); with none it skips.
func TestBuildTheTestRelease(t *testing.T) {
	dir := os.Getenv("AIOPS_CASE_RELEASE")
	if dir == "" {
		t.Skip("make systemd-units sets AIOPS_CASE_RELEASE on the host")
	}
	if out, err := exec.Command("cp", "-R", testRelease(t)+"/.", dir).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v\n%s", err, out)
	}
}

// verifyWorld is a site of the cases: the test release, its aiopsctl, a registry with the
// release and the artifact of the example, a proxy in front of that registry that serves
// other bytes for the paths that a case swaps, and a home whose image.yaml names the
// server image by digest, which the runtime holds.
type verifyWorld struct {
	t                         testing.TB
	prog                      string // the program of the runtime: docker, or podman
	rel, ctl, home, work      string
	reg                       *ocitest.Registry
	proxy                     string // the host of the proxy
	server, against           string // the server image by digest, and the release artifact by digest
	spec, unit, imageRef      string // the artifact, the unit name and the image of the unit
	artifact, imageLayer, bun string // the digests of the artifact, of its layers image.json and bundle.yaml
	env                       []string
	mu                        *sync.Mutex       // held by the proxy and each case, which share swap
	swap                      map[string][]byte // other bytes, by the path that the proxy serves them at
}

// newVerifyWorld makes the site, with the artifact of examples/echoer-remote packed by
// the release aiopsctl, or the one packed on the host for the machine (packedVar),
// signed by a key that trust.yaml lists for example/* and the runtime remote, and pushed.
func newVerifyWorld(t *testing.T, prog string) *verifyWorld {
	t.Helper()
	w := &verifyWorld{t: t, prog: prog, rel: testRelease(t), reg: ocitest.New(t, ocitest.Options{}), work: t.TempDir(), swap: map[string][]byte{}, mu: &sync.Mutex{}}
	w.ctl = filepath.Join(w.rel, "aiopsctl", "aiopsctl")
	target, _ := url.Parse("http://" + w.reg.Host)
	rp := httputil.NewSingleHostReverseProxy(target)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) {
		w.mu.Lock()
		b, ok := w.swap[q.URL.Path]
		w.mu.Unlock()
		if !ok {
			rp.ServeHTTP(rw, q)
			return
		}
		rw.Header().Set("Docker-Content-Digest", q.URL.Path[strings.LastIndex(q.URL.Path, "/")+1:])
		rw.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		rw.Header().Set("Content-Length", fmt.Sprint(len(b)))
		if q.Method != http.MethodHead {
			_, _ = rw.Write(b)
		}
	}))
	t.Cleanup(srv.Close)
	w.proxy = strings.TrimPrefix(srv.URL, "http://")
	refs := pushLayout(t, w.reg, "aiops/release", filepath.Join(w.rel, "image"))
	w.server, w.against = w.reg.Host+"/aiops/release@"+refs["latest"].digest, "oci://"+w.reg.Host+"/aiops/release@"+refs[""].digest
	sum := sha256.Sum256([]byte("example/echoer-remote"))
	w.unit = fmt.Sprintf("remote-plugin-example--echoer-remote-%x", sum[:8])
	home, err := os.MkdirTemp("", "v3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	w.home = home
	if err := os.WriteFile(filepath.Join(home, "image.yaml"), []byte("image: "+w.server+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.env = append(os.Environ(), "AIOPS_HOME="+home, "AIOPS_KEY_PASSWORD=test")
	must(t, prog, "pull", w.server)
	t.Cleanup(func() { _, _ = runtimeCmd(t, prog, "image", "rm", w.server) })
	out := filepath.Join(w.work, "out")
	if packed := os.Getenv(packedVar); packed != "" {
		must(t, "cp", "-R", filepath.Join(packed, "out"), filepath.Join(packed, "author.pub"), w.work)
	} else {
		w.ok(filepath.Join("..", "..", "examples", "echoer-remote"), "plugin", "pack", "--out", out)
		w.ok(w.work, "key", "generate", "author")
		w.ok(w.work, "plugin", "sign", "--key", "author.key", "--out", out)
	}
	w.ok(w.work, "trust", "add", "author.pub", "--ids", "example/*", "--runtimes", "remote")
	w.spec = strings.TrimSpace(w.ok(w.work, "plugin", "push", w.reg.Host+"/example/echoer-remote", "--out", out).out)
	_, w.artifact, _ = strings.Cut(w.spec, "@")
	a := pushLayout(t, w.reg, "example/echoer-remote", out) // the layers of the artifact, from its layout
	for tag, r := range a {
		for i, mt := range r.layers {
			switch {
			case r.digest == w.artifact && mt == "application/vnd.aiops.plugin.image.v1+json":
				w.imageLayer = r.layerDigests[i]
			case r.digest == w.artifact && mt == "application/vnd.aiops.plugin.bundle.v1+yaml":
				w.bun = r.layerDigests[i]
			}
		}
		if strings.HasPrefix(tag, "image-") {
			w.imageRef = w.reg.Host + "/example/echoer-remote@" + r.digest
		}
	}
	if w.imageLayer == "" || w.bun == "" || w.imageRef == "" {
		t.Fatalf("the layout of the artifact %s names no image.json, bundle or image: %+v", w.artifact, a)
	}
	t.Cleanup(func() {
		for _, n := range []string{w.unit} {
			_, _ = runtimeCmd(t, prog, "rm", "-f", n)
			_, _ = runtimeCmd(t, prog, "network", "rm", n)
		}
		_, _ = runtimeCmd(t, prog, "image", "rm", w.imageRef, strings.Replace(w.imageRef, w.reg.Host, w.proxy, 1))
	})
	return w
}

// try runs the release aiopsctl in dir and returns what it did.
func (w *verifyWorld) try(dir string, args ...string) result {
	w.t.Helper()
	var out, errOut bytes.Buffer
	cmd := exec.Command(w.ctl, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, w.env, &out, &errOut
	err := cmd.Run()
	if err != nil && cmd.ProcessState == nil {
		w.t.Fatal(err)
	}
	r := result{cmd.ProcessState.ExitCode(), out.String(), errOut.String()}
	w.t.Logf("aiopsctl %s: exit %d, stdout:\n%s\nstderr:\n%s", strings.Join(args, " "), r.code, r.out, r.errOut)
	return r
}

// ok is try that fails the case unless aiopsctl exits 0.
func (w *verifyWorld) ok(dir string, args ...string) result {
	w.t.Helper()
	r := w.try(dir, args...)
	if r.code != 0 {
		w.t.Fatalf("aiopsctl %s: exit %d", strings.Join(args, " "), r.code)
	}
	return r
}

// verify runs plugin verify of spec.
func (w *verifyWorld) verify(spec string) result {
	w.t.Helper()
	return w.try(w.work, "plugin", "verify", spec)
}

// left fails the case where a container or network of the run, or the image of the
// unit, is left in the runtime, or the image of the runner is not.
func (w *verifyWorld) left(after string) {
	w.t.Helper()
	if out := must(w.t, w.prog, "ps", "-a", "--format", "{{.Names}}"); regexp.MustCompile(`(?m)^(aiops-runner-|aiops-kernel-|` + w.unit + `$)`).MatchString(out) {
		w.t.Errorf("after %s the runtime holds the containers %q", after, out)
	}
	if _, err := runtimeCmd(w.t, w.prog, "network", "inspect", w.unit); err == nil {
		w.t.Errorf("after %s the network %s is left", after, w.unit)
	}
	if _, err := runtimeCmd(w.t, w.prog, "image", "inspect", w.imageRef); err == nil {
		w.t.Errorf("after %s the image %s, which the runtime did not hold before, is left", after, w.imageRef)
	}
	if _, err := runtimeCmd(w.t, w.prog, "image", "inspect", w.server); err != nil {
		w.t.Errorf("after %s the image of the runner %s was removed: %v", after, w.server, err)
	}
}

// with is w for the body of a case.
func (w *verifyWorld) with(tb testing.TB) *verifyWorld {
	c := &verifyWorld{t: tb, prog: w.prog, rel: w.rel, ctl: w.ctl, home: w.home, work: w.work, reg: w.reg, proxy: w.proxy, server: w.server, against: w.against,
		spec: w.spec, unit: w.unit, imageRef: w.imageRef, artifact: w.artifact, imageLayer: w.imageLayer, bun: w.bun, env: w.env, mu: w.mu, swap: w.swap}
	return c
}

// swapped runs body with the proxy serving b at path, and the spec of the artifact
// through the proxy.
func (w *verifyWorld) swapped(path string, b []byte, body func(spec string)) {
	w.mu.Lock()
	w.swap[path] = b
	w.mu.Unlock()
	defer func() { w.mu.Lock(); delete(w.swap, path); w.mu.Unlock() }()
	body(strings.Replace(w.spec, w.reg.Host, w.proxy, 1))
}

// steps returns the lines of the steps that plugin verify printed.
func steps(out string) []string { return regexp.MustCompile(`(?m)^step .*$`).FindAllString(out, -1) }

// verifyCases are the cases of plugin verify and plugin smoke of remote code on one site,
// in order.
var verifyCases = []struct {
	name string
	body func(w *verifyWorld)
}{
	{"the changed copies fail and name what differs", func(w *verifyWorld) {
		// A manifest rewritten after signing has a digest that no signature names.
		b, ok := w.reg.Fetch("example/echoer-remote", w.artifact)
		var m map[string]any
		if !ok || json.Unmarshal(b, &m) != nil {
			w.t.Fatalf("the registry serves no manifest %s", w.artifact)
		}
		m["annotations"] = map[string]string{"org.example.rewritten": "after signing"}
		b, _ = json.Marshal(m)
		d := w.reg.Manifest("example/echoer-remote", "", ocitest.ManifestType, b)
		if r := w.verify(strings.Replace(w.spec, w.artifact, d.Digest, 1)); r.code != 1 || !strings.Contains(r.errOut, "check 5") || len(steps(r.out)) != 0 {
			w.t.Errorf("plugin verify of a rewritten manifest: exit %d, stderr %q, steps %q; want check 5 and no step", r.code, r.errOut, steps(r.out))
		}
		// A changed layer that pins the image fails the step image, and a changed bundle the
		// step suites, each with both digests. A changed image under the pinned digest is not
		// a case here: the content that the build of the pack left in the image store of the
		// runtime answers the pull by that digest, and the registry is not reached.
		for _, c := range []struct{ path, step, digest string }{
			{"/v2/example/echoer-remote/blobs/" + w.imageLayer, "step image: fail: ", w.imageLayer},
			{"/v2/example/echoer-remote/blobs/" + w.bun, "step suites: fail: ", w.bun},
		} {
			// The bytes of the same length, one of them other, so that only the digest
			// differs from the descriptor.
			b, ok := w.reg.Fetch("example/echoer-remote", c.digest)
			if !ok {
				w.t.Fatalf("the registry serves nothing at %s", c.digest)
			}
			changed := bytes.Clone(b)
			changed[len(changed)/2] ^= 1
			w.swapped(c.path, changed, func(spec string) {
				r := w.verify(spec)
				if r.code != 1 || !strings.Contains(r.out, c.step) || !strings.Contains(r.out, c.digest) {
					w.t.Errorf("plugin verify of a copy that serves other bytes at %s: exit %d, steps %q; want %q naming %s", c.path, r.code, steps(r.out), c.step, c.digest)
				}
				if !strings.Contains(r.out, fmt.Sprintf("sha256:%x", sha256.Sum256(changed))) {
					w.t.Errorf("plugin verify of a copy that serves other bytes at %s names no digest of those bytes: %q", c.path, steps(r.out))
				}
			})
		}
		w.left("the changed copies")
	}},
	{"verify passes against the pulled image and leaves nothing", func(w *verifyWorld) {
		r := w.verify(w.spec)
		if r.code != 0 || !strings.Contains(r.out, "step image: pass: ") || !strings.Contains(r.out, "step suites: pass: ") || len(steps(r.out)) != 4 {
			w.t.Errorf("plugin verify: exit %d, steps %q; want the four steps passed", r.code, steps(r.out))
		}
		w.left("plugin verify")
	}},
	{"a runtime that holds the unit name gives suites not-run and leaves it untouched", func(w *verifyWorld) {
		must(w.t, w.prog, "network", "create", "--internal", w.unit)
		id := must(w.t, w.prog, "create", "--name", w.unit, "--network", w.unit, w.server)
		r := w.verify(w.spec)
		if r.code != 1 || !strings.Contains(r.out, "step suites: not-run: the container runtime holds the container "+w.unit) {
			w.t.Errorf("plugin verify with a container of the unit name: exit %d, steps %q; want suites not-run naming it", r.code, steps(r.out))
		}
		if got := must(w.t, w.prog, "inspect", "--format", "{{.Id}}", w.unit); !strings.HasPrefix(id, got) && !strings.HasPrefix(got, id) {
			w.t.Errorf("the container of the unit name is %q after plugin verify, and was %q", got, id)
		}
		must(w.t, w.prog, "rm", "-f", w.unit)
		must(w.t, w.prog, "network", "rm", w.unit)
	}},
	{"smoke pushes, installs the spec that the push answered and reaches ACTIVE", func(w *verifyWorld) {
		repo := w.reg.Host + "/smoke/echoer-remote"
		r := w.try(filepath.Join("..", "..", "examples", "echoer-remote"), "plugin", "smoke", ".", "--against", w.against, "--repository", repo)
		m := regexp.MustCompile(`the artifact of this run stays in ` + regexp.QuoteMeta(repo) + `: oci://` + regexp.QuoteMeta(repo) + `@(sha256:[0-9a-f]{64})\n`).FindStringSubmatch(r.errOut)
		if r.code != 0 || m == nil || !strings.Contains(r.out, "row echoer-remote:echoer-remote: ACTIVE\n") {
			w.t.Fatalf("plugin smoke: exit %d, stdout %q; want the line of the repository and the row ACTIVE", r.code, r.out)
		}
		if _, ok := w.reg.Fetch("smoke/echoer-remote", m[1]); !ok {
			w.t.Errorf("the repository holds no artifact %s, which the line names", m[1])
		}
		w.left("plugin smoke")
	}},
}

// verifyFails marks the cases that fail until plugin verify and plugin smoke of remote
// code are built.
var verifyFails = expectfail.Set{
	"verify passes against the pulled image and leaves nothing":                           "lane V3: plugin verify of remote code is not built",
	"the changed copies fail and name what differs":                                       "lane V3: plugin verify of remote code is not built",
	"a runtime that holds the unit name gives suites not-run and leaves it untouched":     "lane V3: plugin verify of remote code is not built",
	"smoke pushes, installs the spec that the push answered and reaches ACTIVE":           "lane V3: plugin smoke of remote code is not built",
	"verify and the path of smoke after its pack on the rootless Podman of the site user": "lane V3: plugin verify and Boot of remote code are not built",
}

// TestRemoteVerifyAndSmoke runs the cases of plugin verify and plugin smoke of remote
// code, in order, on one site of make remote-runtime.
func TestRemoteVerifyAndSmoke(t *testing.T) {
	remoteRuntime(t)
	w := newVerifyWorld(t, "docker")
	for _, c := range verifyCases {
		t.Run(c.name, func(t *testing.T) { verifyFails.Run(t, c.name, func(tb testing.TB) { c.body(w.with(tb)) }) })
	}
}

// TestSystemdUnitsVerifyOnPodman runs plugin verify of the example on the rootless Podman
// of the site user, whose runner container gets --userns=keep-id (ADR-061 decision 80),
// and then the path of plugin smoke after its pack on the same artifact: install into the
// test-only profile of a throwaway home, enable, start with no kernel container, Boot of
// the released image on the network aiops-kernel-<hash> (ADR-047 decision 69; G3-D40),
// start again, which attaches it, and the row ACTIVE. The machine has no C toolchain, so
// the pack of smoke, whose step 4 runs the plugin's tests under -race, runs on the host,
// as the artifact of the case does (packedVar). The images of the case are built on the
// machine's Docker and pushed to a registry of the case.
func TestSystemdUnitsVerifyOnPodman(t *testing.T) {
	systemdUnits(t)
	must(t, "systemctl", "--user", "start", "podman.socket")
	t.Setenv("DOCKER_HOST", fmt.Sprintf("unix:///run/user/%d/podman/podman.sock", os.Getuid()))
	w := newVerifyWorld(t, "podman")
	const name = "verify and the path of smoke after its pack on the rootless Podman of the site user"
	verifyFails.Run(t, name, func(tb testing.TB) {
		w := w.with(tb)
		r := w.verify(w.spec)
		if r.code != 0 || len(steps(r.out)) != 4 || strings.Count(r.out, ": pass: ") != 4 {
			tb.Errorf("plugin verify on Podman: exit %d, steps %q; want the four steps passed", r.code, steps(r.out))
		}
		w.left("plugin verify on Podman")
		home, err := os.MkdirTemp("", "v3-smoke-")
		if err != nil {
			tb.Fatal(err)
		}
		defer os.RemoveAll(home)
		x := w.with(tb)
		x.env = append(os.Environ(), "AIOPS_HOME="+home, "AIOPS_KEY_PASSWORD=test")
		if err := writeFiles(home, map[string]string{"profiles/smoke/profile.yaml": "bundles: [aiops-core, aiops-selfhost, providers]\n",
			"bundles/providers/bundle.yaml": "- insert:\n    - {id: example-dispatch, plugin: aiops/example-dispatch, roles: [edge, api, worker]}\n"}); err != nil {
			tb.Fatal(err)
		}
		x.ok(w.work, "trust", "add", "author.pub", "--ids", "example/*", "--runtimes", "remote")
		x.ok(w.work, "plugin", "install", w.spec, "--profile", "smoke")
		x.ok(w.work, "plugin", "enable", "echoer-remote:echoer-remote", "--profile", "smoke")
		defer func() { _ = x.try(w.work, "plugin", "remove", "example/echoer-remote", "--profile", "smoke") }()
		if r := x.ok(w.work, "plugin", "start", "example/echoer-remote"); !strings.Contains(r.errOut, "no kernel container of") {
			tb.Errorf("the first start attached a kernel container: %q", r.errOut)
		}
		boot := func(action string) (launch.BootState, error) {
			return authoring.Tools{}.Boot(context.Background(), launch.BootRequest{Action: action, Image: w.server, Home: home, Profile: "smoke", Bound: time.Minute})
		}
		defer func() { _, _ = boot("stop") }()
		if _, err := boot("start"); err != nil {
			tb.Fatalf("Boot start on Podman: %v", err)
		}
		if r := x.ok(w.work, "plugin", "start", "example/echoer-remote"); !strings.Contains(r.errOut, ": attached\n") {
			tb.Errorf("the second start did not attach the kernel container: %q", r.errOut)
		}
		var st launch.BootState
		for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
			if st, err = boot("state"); err == nil && rowIs(st, "echoer-remote:echoer-remote", kernel.Active) {
				break
			}
		}
		if !rowIs(st, "echoer-remote:echoer-remote", kernel.Active) {
			tb.Errorf("the row is not ACTIVE within 2m: %+v, %v", st.Rows, err)
		}
	})
}

// rowIs reports whether st holds the row id in state s.
func rowIs(st launch.BootState, id string, s kernel.State) bool {
	for _, r := range st.Rows {
		if r.ID == id {
			return r.State == s
		}
	}
	return false
}
