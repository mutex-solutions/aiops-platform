// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/templates"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The version of the plugins of the repository, at which the case serves its modules: a toy
// of the exit carries the version of the exit in its place.
const served = "v0.1.0"

// modules is a module proxy with the modules of the repository at served, made once for the
// cases that read it, since a race-built test takes a minute to write the zip of the root
// module. TestMain removes it.
var modules = sync.OnceValues(func() (dir string, err error) {
	if dir, err = os.MkdirTemp("", "exitenv-proxy-"); err == nil {
		modulesDir = dir
		err = builder.Serve(filepath.Join("..", "..", ".."), served, dir)
	}
	return dir, err
})

var modulesDir string

func TestMain(m *testing.M) {
	code := m.Run()
	if modulesDir != "" {
		_ = os.RemoveAll(modulesDir)
	}
	os.Exit(code)
}

// proxied is an exit whose module proxy is modules.
func proxied(t *testing.T) *Exit {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	x := NewExit(t, repo, "")
	if x.Proxy, err = modules(); err != nil {
		t.Fatal(err)
	}
	return x
}

// The artifact of a plugin of the release names the module that the release links: its
// path, its version and the sum of the zip that the module proxy serves, so an install of
// it takes no rebuild. The aiopsctl of the repository stands in for that of the release, and
// a registry inside the test for that of the job.
func TestSelfPackSumIsTheServedOne(t *testing.T) {
	x := proxied(t)
	x.AIOPSctl = filepath.Join(x.Root, "aiopsctl")
	cmd := exec.Command("go", "build", "-trimpath", "-o", x.AIOPSctl, "./cmd/aiopsctl")
	cmd.Dir = x.Repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// Step 7 of plugin check lists the whole module graph, which SelfPack reads from the module
	// proxy of the exit, filled by BuildRelease, and from the module cache, never from a
	// network. Here the module cache is its one source, and a build leaves there only the part
	// that it reads. The same listing adds the rest, from the module proxy of the job.
	cmd = exec.Command("go", "list", "-m", "-json", "all")
	cmd.Dir = x.Repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go list -m -json all, which fills the module cache: %v\n%s", err, out)
	}
	trusted.Write(t, x.selfHome(), []byte(Read(t, filepath.Join(x.Repo, "dist", "distribution.yaml"))))
	reg := ocitest.New(t, ocitest.Options{NoReferrers: true}) // as the pinned image of the exit
	x.Reg = reg.Host
	t.Setenv("AIOPS_TEST_DSN", "postgres://unused") // the plugin has no suite that reads a store
	t.Setenv("AIOPS_TEST_S3", "http://unused")
	specs := x.SelfPack(t, served, "plugins/clock")

	spec, ok := strings.CutPrefix(specs["aiops/clock"], "oci://"+x.Reg+"/aiops/clock@")
	if !ok || len(specs) != 1 {
		t.Fatalf("the specs are %v", specs)
	}
	raw, ok := reg.Fetch("aiops/clock", spec)
	var m struct {
		Layers []struct{ MediaType, Digest string }
	}
	if err := json.Unmarshal(raw, &m); !ok || err != nil {
		t.Fatalf("the registry holds no artifact at %s: %v", spec, err)
	}
	var got struct{ Path, Version, Sum string }
	for _, l := range m.Layers {
		if l.MediaType == LayerModule {
			b, _ := reg.Fetch("aiops/clock", l.Digest)
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
		}
	}
	sum := h1(t, filepath.Join(x.Proxy, filepath.FromSlash(rootModule), "@v", served+".zip"))
	if got.Path != rootModule || got.Version != served || got.Sum != sum {
		t.Errorf("the artifact names the module %+v; the module proxy serves %s@%s %s", got, rootModule, served, sum)
	}
	// Signed, with the key that a site is to trust: the referrers index holds a signature and
	// an attestation, each a Sigstore bundle.
	if _, err := os.Stat(x.SelfKey); err != nil || KeyID(t, x.SelfKey) == "" {
		t.Errorf("no public key for the site: %v", err)
	}
	index, _ := reg.Fetch("aiops/clock", strings.Replace(spec, ":", "-", 1))
	if n := strings.Count(string(index), BundleType); n != 2 {
		t.Errorf("the artifact has %d signed referrers, want its signature and its attestation: %s", n, index)
	}
}

// h1 is the sum of a module zip as go.sum has it: the SHA-256 of the lines of sha256sum over
// its files, by name.
func h1(t *testing.T, file string) string {
	t.Helper()
	z, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	slices.SortFunc(z.File, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })
	lines := sha256.New()
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, r); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(lines, "%x  %s\n", sum.Sum(nil), f.Name)
	}
	return "h1:" + base64.StdEncoding.EncodeToString(lines.Sum(nil))
}

// The proxy gets what a third-party module of the exit needs, at the version of the exit
// whatever version its go.mod names, and the module stays as it is.
func TestPrimeModuleFillsTheProxy(t *testing.T) {
	x := proxied(t)
	t.Setenv("GOPROXY", network(t))
	t.Setenv("GOSUMDB", "off") // the module is new and has no go.sum
	data, err := templates.NewData("acme/third", "v0.0.0", false)
	if err != nil {
		t.Fatal(err)
	}
	files, err := templates.Render("echoers", data)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "third")
	for name, b := range files {
		Write(t, filepath.Join(dir, filepath.FromSlash(name)), string(b))
	}
	// Its own code needs a module that no module of the repository is.
	Write(t, filepath.Join(dir, "internal", "needs", "needs.go"), "package needs\n\nimport _ \"go.uber.org/goleak\"\n")
	before := Tree(t, nil, dir)
	x.PrimeModule(served, dir)
	if diff := Changed(before, Tree(t, nil, dir)); len(diff) != 0 {
		t.Errorf("PrimeModule changed %v", diff)
	}
	// The author of the exit has nothing but the proxy.
	author := filepath.Join(t.TempDir(), "author")
	CopyDir(t, dir, author)
	Write(t, filepath.Join(author, "go.mod"), strings.ReplaceAll(Read(t, filepath.Join(author, "go.mod")), "v0.0.0", served))
	mod := filepath.Join(t.TempDir(), "mod")
	t.Cleanup(func() { Writable(mod) })
	cmd := exec.Command("go", "mod", "tidy")
	cmd.Dir = author
	cmd.Env = append(os.Environ(), "GOPROXY=file://"+x.Proxy, "GOSUMDB=off", "GOFLAGS=-mod=mod", "GOMODCACHE="+mod, "GOTOOLCHAIN=local", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy with the proxy alone: %v\n%s", err, out)
	}
}

// network is a module proxy that stands in for the one of the job, so that the case needs no
// network. Tidy asks it for testify alone, at a version that it draws from the module cache:
// the tests of goleak import two of its packages, and no build of the repository does. Both
// are empty here.
func network(t *testing.T) string {
	const path = "github.com/stretchr/testify"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, ok := strings.CutPrefix(r.URL.Path, "/"+path+"/@v/")
		ext := filepath.Ext(file)
		version := strings.TrimSuffix(file, ext)
		switch {
		case ok && file == "list":
			fmt.Fprintln(w, "v1.8.0")
		case ok && ext == ".info":
			fmt.Fprintf(w, `{"Version":%q}`, version)
		case ok && ext == ".mod":
			fmt.Fprintln(w, "module "+path)
		case ok && ext == ".zip":
			z := zip.NewWriter(w)
			for name, text := range map[string]string{"go.mod": "module " + path, "assert/assert.go": "package assert", "require/require.go": "package require"} {
				if f, err := z.Create(path + "@" + version + "/" + name); err == nil {
					_, _ = io.WriteString(f, text+"\n")
				}
			}
			_ = z.Close()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
