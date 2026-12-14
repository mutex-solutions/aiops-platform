// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/templates"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// registryImage is the registry the exit runs inside the job, pinned by digest, with its
// register entry distribution-registry (ADR-047 decision 4; ADR-060 decision 34).
const registryImage = "registry:3.1.2@sha256:82f6ff4a7f982960c8aa51617fea3aabc485df6e55cce80d22deb1de36f1bc3c"

// Exit is what the release pipeline of the exit built.
type Exit struct {
	t            *testing.T
	Root         string
	Repo         string
	Builder      string // the path of the clean machine's builds: image or local
	Proxy        string // the module proxy: a directory, served at http://proxy and the module source of the builds
	Reg          string // the registry: its host and port on the loopback interface
	Manifest     []byte // the test release's signed manifest
	Signed       string // the file that the release publishes it in, for plugin gate --against
	Release      string // the release artifact, by digest
	AIOPSctl     string // the aiopsctl of the test release
	BuilderImage string // the builder image, by digest
	images       []string
}

// NewExit returns the pipeline of an exit of the repository at repo, whose clean machine
// builds on the path b: image or local. Its directory is temporary, and it removes the
// images it records when the test ends.
func NewExit(t *testing.T, repo, b string) *Exit {
	x := &Exit{t: t, Root: t.TempDir(), Repo: repo, Builder: b}
	t.Cleanup(func() {
		for _, img := range x.images {
			_ = exec.Command("docker", "image", "rm", img).Run()
		}
	})
	return x
}

// Image imports into the container runtime an image of one layer on no base layer that
// holds files: at each path of the image, the file of the host that it names.
func (x *Exit) Image(files map[string]string) string {
	t := x.t
	t.Helper()
	f, err := os.CreateTemp(x.Root, "layer-*.tar")
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		b, err := os.ReadFile(files[name])
		if err == nil {
			err = w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o755, Size: int64(len(b))})
		}
		if err == nil {
			_, err = w.Write(b)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	id := Docker(t, "import", f.Name())
	x.images = append(x.images, id)
	return id
}

// Exitnet builds the program of the package's testdata/exitnet, static, into the
// directory of the exit. It builds from the repository root, by the program's path
// there, since go test runs in the working directory of the calling package, which
// varies between the exits.
func (x *Exit) Exitnet() string {
	out := filepath.Join(x.Root, "exitnet", "exitnet")
	cmd := exec.Command("go", "build", "-o", out, "./test/internal/exitenv/testdata/exitnet")
	cmd.Dir = x.Repo
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly")
	if b, err := cmd.CombinedOutput(); err != nil {
		x.t.Fatalf("go build of testdata/exitnet: %v\n%s", err, b)
	}
	return out
}

// Networks makes the network of each environment and returns, by name, the container
// whose network namespace its containers join (ADR-060 decision 21; the owner's answer
// of 2026-11-26). Each is an internal network whose bridge has no address on the host,
// so that it routes to no address outside it, the host's among them. The registry is on
// each. The module proxy, the image netd serving the module proxy's directory at
// http://proxy, is on the author's repository's alone, whose go command resolves
// modules through it: the pack author's machine reaches the registry alone (ADR-060
// decision 30), and the clean machine's only module reader is the builder, whose module
// source is that directory until L14 clears (ADR-044 decision 7). The container of each
// network forwards, on its loopback interface, the registry's host and port to the
// registry, so that the registry has inside each environment the name it has on the
// host, where the container runtime pulls from it, and aiopsctl speaks plain HTTP to it
// there as it does on the host. Each network is removed with the test.
func (x *Exit) Networks(registry, netd string) map[string]string {
	t := x.t
	netns := map[string]string{}
	for _, name := range []string{"author", "packer", "clean"} {
		n := fmt.Sprintf("aiops-exit-%d-%s", time.Now().UnixNano(), name)
		Docker(t, "network", "create", "--internal", "-o", "com.docker.network.bridge.inhibit_ipv4=true", n)
		t.Cleanup(func() {
			_ = exec.Command("docker", "network", "disconnect", "-f", n, registry).Run()
			_ = exec.Command("docker", "network", "rm", n).Run()
		})
		Docker(t, "network", "connect", "--alias", "registry", n, registry)
		reach := []string{x.Reg}
		if name == "author" {
			proxy := Docker(t, append(append([]string{"run", "-d", "--network", n, "--network-alias", "proxy"}, Bound(x.Proxy)...), netd, "/exitnet", "serve", ":80", x.Proxy)...)
			t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", proxy).Run() })
			reach = append(reach, "proxy:80")
		}
		id := Docker(t, "run", "-d", "--network", n, netd, "/exitnet", "forward", x.Reg, "registry:5000")
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })
		netns[name] = id
		// Its containers start once what it reaches answers.
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
			got := dial(t, id, reach...)
			if !slices.ContainsFunc(reach, func(a string) bool { return got[a] != "connected" }) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the network of the %s reaches no %v within a minute: %v", name, reach, got)
			}
		}
	}
	return netns
}

// dial dials each of addrs from the network namespace of the container netns and
// returns, by address, "connected" or why it did not connect.
func dial(t *testing.T, netns string, addrs ...string) map[string]string {
	t.Helper()
	return dialed(Docker(t, append([]string{"exec", netns, "/exitnet", "dial"}, addrs...)...))
}

// dialed reads what exitnet dial printed.
func dialed(out string) map[string]string {
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		a, r, _ := strings.Cut(l, " ")
		got[a] = r
	}
	return got
}

// StartRegistry runs the pinned registry image with its port published on the loopback
// interface, and returns its host and port and its container, which Networks attaches to
// the network of each environment. It removes the container with the volume that the
// image declares, which holds what the exit pushed, and the image when the job held none
// before; a volume left behind fails the test, which then removes it.
func StartRegistry(t *testing.T) (string, string) {
	t.Helper()
	if exec.Command("docker", "image", "inspect", registryImage).Run() != nil {
		t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", registryImage).Run() })
	}
	id := Docker(t, "run", "-d", "-p", "127.0.0.1::5000", registryImage)
	if len(Removed(t, id)) == 0 {
		t.Errorf("the registry's container mounts no volume: the pinned image declares /var/lib/registry one")
	}
	host := Docker(t, "port", id, "5000/tcp")
	if i := strings.IndexByte(host, '\n'); i >= 0 {
		host = host[:i]
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if r, err := http.Get("http://" + host + "/v2/"); err == nil {
			r.Body.Close()
			if r.StatusCode == http.StatusOK {
				return host, id
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the registry %s did not answer within a minute: %s", host, Docker(t, "logs", id))
		}
	}
}

// PushLayout copies each manifest of the OCI image layout dir, with what it points to,
// into the repository repo of the registry on the loopback interface, tagged as the
// layout tags it, referrers after their subjects, and returns the index of the layout.
func PushLayout(t *testing.T, dir, repo string) []ocispec.Descriptor {
	t.Helper()
	ctx := context.Background()
	src, err := oci.NewFromFS(ctx, os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	dst, err := remote.NewRepository(repo)
	if err != nil {
		t.Fatal(err)
	}
	dst.PlainHTTP = true
	idx := ReadIndex(t, dir)
	slices.SortStableFunc(idx, func(a, b ocispec.Descriptor) int {
		return boolInt(ManifestOf(t, dir, a).Subject != nil) - boolInt(ManifestOf(t, dir, b).Subject != nil)
	})
	for _, d := range idx {
		if err := oras.CopyGraph(ctx, src, dst, d, oras.DefaultCopyGraphOptions); err != nil {
			t.Fatalf("push %s of %s to %s: %v", d.Digest, dir, repo, err)
		}
		if tag := d.Annotations[ocispec.AnnotationRefName]; tag != "" {
			if err := dst.Tag(ctx, d, tag); err != nil {
				t.Fatal(err)
			}
		}
	}
	return idx
}

// BuildRelease builds what the release pipeline of the exit builds: the module proxy,
// the test release of the release definition releaseFile at the version in two phases
// with a throwaway release key, and the release image, builder image and release
// artifact in the registry. PrimeProxy makes the proxy serve the modules of each Go
// template of forms before the release is built.
func (x *Exit) BuildRelease(releaseFile []byte, version string, forms []string) {
	t := x.t
	x.Proxy = filepath.Join(x.Root, "proxy")
	if err := builder.Serve(x.Repo, version, x.Proxy); err != nil {
		t.Fatal(err)
	}
	modsrc.Fill(t, x.Repo, x.Proxy)
	x.PrimeProxy(version, forms)
	def, err := os.ReadFile(filepath.Join(x.Repo, "dist", "builder", "image.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(x.Root, "pipeline-cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("GOPROXY", "")
	var progress bytes.Buffer
	q := builder.Request{Input: releaseFile, Root: version, ModCache: x.Proxy, Cache: filepath.Join(cache, "aiopsctl"), Out: filepath.Join(x.Root, "release-first"), Progress: &progress}
	first, err := builder.Build(context.Background(), q)
	if err != nil {
		t.Fatalf("the test release, its first phase: %v\n%s", err, progress.String())
	}
	bundle, pub := trusted.Sign(t, first.Manifest)
	q.Out, q.Signed = filepath.Join(x.Root, "release"), &builder.Signed{Manifest: first.Manifest, Bundle: bundle, Key: pub, Definition: def}
	if _, err := builder.Build(context.Background(), q); err != nil {
		t.Fatalf("the test release, its second phase: %v\n%s", err, progress.String())
	}
	x.Manifest, x.AIOPSctl = first.Manifest, filepath.Join(q.Out, "aiopsctl", "aiopsctl")
	x.Signed = filepath.Join(x.Root, "release.yaml")
	Write(t, x.Signed, string(first.Manifest))
	layout := filepath.Join(q.Out, "image")
	idx := PushLayout(t, layout, x.Reg+"/aiops/release")
	for _, d := range idx {
		m := ManifestOf(t, layout, d)
		switch {
		case m.ArtifactType == Distribution && m.Subject != nil:
			x.Release = x.Reg + "/aiops/release@" + d.Digest.String()
		case d.Annotations[ocispec.AnnotationRefName] == "builder":
			x.BuilderImage = x.Reg + "/aiops/release@" + d.Digest.String()
		}
	}
	if x.Release == "" || x.BuilderImage == "" {
		t.Fatalf("the release layout holds no release artifact or no builder image: %+v", idx)
	}
}

// PrimeProxy makes the module proxy serve what the module of a plugin of each Go
// template of forms resolves at the version, the modules that the tests of its
// dependencies import among them, which the build list of the release need not hold
// (go mod tidy reads those tests): the release pipeline renders each template at the
// served SDK version, writes its generated half and tests as plugin check --write does,
// and runs go mod tidy through the module proxy and then the host's module cache and
// module proxy, which checks every module of another path against the checksum database;
// it adds to the module proxy what that fetched.
func (x *Exit) PrimeProxy(version string, forms []string) {
	x.t.Run("proxy", func(t *testing.T) {
		gopath := t.TempDir()
		t.Cleanup(func() { Writable(gopath) })
		env := func(name string) string {
			out, err := exec.Command("go", "env", name).Output()
			if err != nil {
				t.Fatal(err)
			}
			return strings.TrimSpace(string(out))
		}
		t.Setenv("GOPROXY", "file://"+x.Proxy+",file://"+filepath.Join(env("GOMODCACHE"), "cache", "download")+","+env("GOPROXY"))
		t.Setenv("GONOSUMDB", "github.com/mutex-solutions/aiops-platform")
		t.Setenv("GOMODCACHE", filepath.Join(gopath, "mod"))
		t.Setenv("GOFLAGS", "-mod=mod")
		t.Setenv("GOTOOLCHAIN", "local")
		t.Setenv("GOWORK", "off")
		for _, reg := range forms {
			data, err := templates.NewData("acme/proxy-"+reg, version, false)
			var files map[string][]byte
			if err == nil {
				files, err = templates.Render(reg, data)
			}
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(gopath, reg)
			for name, b := range files {
				Write(t, filepath.Join(dir, filepath.FromSlash(name)), string(b))
			}
			if ds, err := authoring.New().Generate(context.Background(), launch.GenerateRequest{Dir: dir, Write: true}); err != nil || len(ds) > 0 {
				t.Fatalf("plugin check --write of the template of %s: %+v, %v", reg, ds, err)
			}
			cmd := exec.Command("go", "mod", "tidy")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go mod tidy of the template of %s: %v\n%s", reg, err, out)
			}
		}
		modsrc.Merge(t, filepath.Join(gopath, "mod", "cache", "download"), x.Proxy)
	})
}
