// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/mutex-solutions/aiops-platform/test/release"
)

// registryImage is the registry the exit runs inside the job, pinned by digest, with its
// register entry distribution-registry (ADR-047 decision 4; ADR-060 decision 34).
const registryImage = "registry:3.1.2@sha256:82f6ff4a7f982960c8aa51617fea3aabc485df6e55cce80d22deb1de36f1bc3c"

// rootModule is the module of the repository. The SDK modules have it as their prefix.
const rootModule = "github.com/mutex-solutions/aiops-platform"

// Exit is what the release pipeline of the exit built.
type Exit struct {
	t            *testing.T
	Root         string
	Repo         string
	Builder      string                   // the path of the clean machine's builds: image or local
	Proxy        string                   // the module proxy: a directory, served at http://proxy and the module source of the builds
	Reg          string                   // the registry: its host and port on the loopback interface
	Manifest     []byte                   // the test release's signed manifest
	Signed       string                   // the file that the release publishes it in, for plugin gate --against
	Release      string                   // the release artifact, by digest
	ServerImage  string                   // the subject of the release artifact, for dist use
	AIOPSctl     string                   // the aiopsctl of the test release
	BuilderImage string                   // the builder image, by digest
	CheckOutput  func(*testing.T, []byte) // optional checks before reporting command output
	OnSigned     func(func([]byte) bool)  // arm the check before the second phase runs; nil for a release that was given
	SelfKey      string                   // the public key of the artifacts of SelfPack

	DatabaseInMemory bool // of the sites that StartSite starts
	owned            *objects
	suite            *Stores // the throwaway stores of the pipeline, once started
	netd             string  // the image of exitnet, of Networks
}

// NewExit returns the pipeline of an exit of the repository at repo, whose clean machine
// builds on the path b: image or local. Its directory is temporary, and it removes the
// images it records when the test ends.
func NewExit(t *testing.T, repo, b string) *Exit {
	return &Exit{t: t, Root: t.TempDir(), Repo: repo, Builder: b}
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
	files = libraries(t, files)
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
	o := x.objects()
	return o.make("image", "import", "--change", "LABEL "+o.label(), f.Name())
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

// Access lists the services on one environment's private network. Packages
// names the directory to serve, or is empty for an environment without it.
type Access struct {
	Name            string
	Registry, Proxy bool
	Packages        string
}

// Networks returns the container whose namespace each machine joins. Only
// machines with registry access get a forwarder on the same loopback port
// as the host (ADR-060 decision 21; ADR-063 decision 27). The Python author's
// machine joins the namespace of its package server and has no forwarder.
func (x *Exit) Networks(registry, netd string, machines ...Access) map[string]string {
	t := x.t
	o := x.objects()
	x.netd = netd
	netns := map[string]string{}
	for _, a := range machines {
		name := a.Name
		n := o.make("network", "network", "create", "--internal", "--label", o.label(), "-o", "com.docker.network.bridge.inhibit_ipv4=true", o.name(name))
		var reach []string
		var id string
		serve := func(alias, dir string) string {
			reach = append(reach, alias+":80")
			args := append([]string{"--network", n, "--network-alias", alias}, Bound(dir)...)
			return o.run(name+"-"+alias, append(args, netd, "/exitnet", "serve", ":80", dir)...)
		}
		if a.Proxy {
			id = serve("proxy", x.Proxy)
		}
		if a.Packages != "" {
			id = serve("packages", a.Packages)
		}
		if a.Registry {
			Docker(t, "network", "connect", "--alias", "registry", n, registry)
			id = o.run(name+"-forward", "--network", n, netd, "/exitnet", "forward", x.Reg, "registry:5000")
			reach = append(reach, x.Reg)
		}
		if id == "" {
			t.Fatalf("no service for the %s network", name)
		}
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
// interface. It records the address in Reg and returns the container for
// Networks. Give the image's declared data directory a labelled volume.
func (x *Exit) StartRegistry() string {
	t := x.t
	t.Helper()
	o := x.objects()
	ref := o.pull(registryImage)
	if Docker(t, "image", "inspect", "-f", `{{json .Config.Volumes}}`, ref) != `{"/var/lib/registry":{}}` {
		t.Fatal("the pinned registry must declare just its data volume")
	}
	id := o.run("registry", "--pull=never", "--mount", o.volume("registry-data", "/var/lib/registry"), "-p", "127.0.0.1::5000", ref)
	host := Docker(t, "port", id, "5000/tcp")
	if i := strings.IndexByte(host, '\n'); i >= 0 {
		host = host[:i]
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if r, err := http.Get("http://" + host + "/v2/"); err == nil {
			r.Body.Close()
			if r.StatusCode == http.StatusOK {
				x.Reg = host
				return id
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the registry %s did not answer within a minute: %s", host, Docker(t, "logs", id))
		}
	}
}

// PushLayout copies each manifest of the OCI image layout dir, with what it points to,
// into the repository repo of the registry on the loopback interface, tagged as the
// layout tags it, referrers after their subjects, and returns the index of the layout. With
// tags it copies the manifests of these tags and returns them.
func PushLayout(t *testing.T, dir, repo string, tags ...string) []ocispec.Descriptor {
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
	dst.SkipReferrersGC = true // the loopback registry has no referrers API and refuses DELETE of the old fallback index with 405
	idx := slices.DeleteFunc(ReadIndex(t, dir), func(d ocispec.Descriptor) bool {
		return len(tags) > 0 && !slices.Contains(tags, d.Annotations[ocispec.AnnotationRefName])
	})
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

// Form selects a Go template. The remote form adds a main and a build file
// to the in-process plugin (ADR-061 decisions 50 and 51).
type Form struct {
	Registry string
	Remote   bool
}

// InProcess selects the in-process form of each registry, as at S2a.
func InProcess(registries ...string) []Form {
	forms := make([]Form, len(registries))
	for i, r := range registries {
		forms[i] = Form{Registry: r}
	}
	return forms
}

// BuildRelease primes the module proxy, takes the test release that the job was given, or
// builds it in two phases with a throwaway key, and pushes the two images and the release
// artifact, with the signatures, to the registry of the job.
func (x *Exit) BuildRelease(forms []Form) {
	t := x.t
	x.Proxy = filepath.Join(x.Root, "proxy")
	if err := builder.Serve(x.Repo, release.Version, x.Proxy); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(x.Root, "release")
	given := release.Given(t, x.Proxy, out)
	var dsn, s3 string
	if !given {
		// A release build runs the suites of its plugins, some of which need a test store.
		dsn, s3 = x.suiteStores() // on the caches of the job, before the pipeline takes its own
	}
	modsrc.Fill(t, x.Repo, x.Proxy)
	x.PrimeProxy(release.Version, forms)
	cache := filepath.Join(x.Root, "pipeline-cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("GOPROXY", "")
	if !given {
		release.Build(t, release.Request{Repo: x.Repo, Source: x.Proxy, Cache: filepath.Join(cache, "aiopsctl"), Out: out, DSN: dsn, S3: s3,
			Output: func(b []byte) { checkOutput(t, x.CheckOutput, b) }, OnSigned: x.OnSigned})
	} else if x.OnSigned != nil {
		// The key of a release that is given never was on this machine: the one way for it to get
		// here is a file of the release, and release.Build let none out that holds it.
		x.OnSigned(nil)
	}
	x.Signed = filepath.Join(x.Root, "release.yaml")
	x.Manifest, x.AIOPSctl = []byte(Read(t, filepath.Join(out, "distribution.yaml"))), filepath.Join(out, "aiopsctl", "aiopsctl")
	Write(t, x.Signed, string(x.Manifest))
	layout := filepath.Join(out, "image")
	idx := PushLayout(t, layout, x.Reg+"/aiops/release")
	for _, d := range idx {
		m := ManifestOf(t, layout, d)
		switch {
		case m.ArtifactType == Distribution && m.Subject != nil && len(m.Annotations) > 0: // that of the builder, and not the copy of dist sign
			x.Release = x.Reg + "/aiops/release@" + d.Digest.String()
			x.ServerImage = x.Reg + "/aiops/release@" + m.Subject.Digest.String()
		case d.Annotations[ocispec.AnnotationRefName] == "builder":
			x.BuilderImage = x.Reg + "/aiops/release@" + d.Digest.String()
		}
	}
	if x.Release == "" || x.BuilderImage == "" {
		t.Fatalf("the release layout holds no release artifact or no builder image: %+v", idx)
	}
}

// PrimeProxy adds the dependencies of each template to the module proxy. An exit whose author
// starts from no template has none.
func (x *Exit) PrimeProxy(version string, forms []Form) {
	if len(forms) == 0 {
		return
	}
	x.prime("proxy", func(t *testing.T, dir string) (dirs []string) {
		for _, form := range forms {
			name := form.Registry
			if form.Remote {
				name += "-remote"
			}
			data, err := templates.NewData("acme/proxy-"+name, version, false)
			var files map[string][]byte
			if err == nil {
				data.Remote = form.Remote
				files, err = templates.Render(form.Registry, data)
			}
			if err != nil {
				t.Fatalf("the template form %s: %v", name, err)
			}
			dirs = append(dirs, filepath.Join(dir, name))
			for file, b := range files {
				Write(t, filepath.Join(dir, name, filepath.FromSlash(file)), string(b))
			}
		}
		return dirs
	})
}

// PrimeModule adds the dependencies of the third-party module in dir to the module proxy,
// with each module of the repository that it requires at version, which its go.mod names by
// any version. It changes nothing in dir. A replace line is refused: the author of the exit
// has none (ADR-064 decision 42).
func (x *Exit) PrimeModule(version, dir string) {
	x.prime("module "+filepath.Base(dir), func(t *testing.T, tmp string) []string {
		to := filepath.Join(tmp, "module")
		CopyDir(t, dir, to)
		for _, path := range ownRequires(t, to) {
			cmd := exec.Command("go", "mod", "edit", "-require="+path+"@"+version)
			cmd.Dir = to
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go mod edit in the module of %s: %v\n%s", dir, err, out)
			}
		}
		return []string{to}
	})
}

// prime adds to the module proxy, in a subtest named name, what the modules need that write
// makes under a directory of its own and returns. Run plugin check --write's generator and go mod tidy at the served SDK
// version: tidy reads the tests of dependencies too, which can need modules
// outside the release's build list. Only the job may fetch these modules.
func (x *Exit) prime(name string, write func(t *testing.T, dir string) (dirs []string)) {
	x.t.Run(name, func(t *testing.T) {
		gopath := t.TempDir()
		t.Cleanup(func() { Writable(gopath) })
		t.Setenv("GOPROXY", "file://"+x.Proxy+",file://"+filepath.Join(goEnv(t, "GOMODCACHE"), "cache", "download")+","+goEnv(t, "GOPROXY"))
		t.Setenv("GONOSUMDB", rootModule)
		t.Setenv("GOMODCACHE", filepath.Join(gopath, "mod"))
		t.Setenv("GOFLAGS", "-mod=mod")
		t.Setenv("GOTOOLCHAIN", "local")
		t.Setenv("GOWORK", "off")
		for _, dir := range write(t, filepath.Join(gopath, "src")) {
			if ds, err := authoring.New().Generate(context.Background(), launch.GenerateRequest{Dir: dir, Write: true}); err != nil || len(ds) > 0 {
				t.Fatalf("plugin check --write of %s: %+v, %v", filepath.Base(dir), ds, err)
			}
			cmd := exec.Command("go", "mod", "tidy")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go mod tidy of %s: %v\n%s", filepath.Base(dir), err, out)
			}
		}
		modsrc.Merge(t, filepath.Join(gopath, "mod", "cache", "download"), x.Proxy)
	})
}

// ownRequires returns the modules of the repository that the go.mod in dir requires. It
// refuses a replace line, which no module of an exit has.
func ownRequires(t *testing.T, dir string) (paths []string) {
	t.Helper()
	cmd := exec.Command("go", "mod", "edit", "-json")
	cmd.Dir = dir
	out, err := cmd.Output()
	var m struct {
		Require []struct{ Path string }
		Replace []any
	}
	if err := errors.Join(json.Unmarshal(out, &m), err); err != nil {
		t.Fatalf("go mod edit -json in %s: %v", dir, err)
	}
	if len(m.Replace) > 0 {
		t.Fatalf("the go.mod in %s has a replace line", dir)
	}
	for _, r := range m.Require {
		if r.Path == rootModule || strings.HasPrefix(r.Path, rootModule+"/") {
			paths = append(paths, r.Path)
		}
	}
	return paths
}

// goEnv is what go env answers for name.
func goEnv(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.Command("go", "env", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}
