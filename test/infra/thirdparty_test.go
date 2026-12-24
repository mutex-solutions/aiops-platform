// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

// module is a module of the third-party owner: a provider that no release knows. X2 and X4 take
// each the same way: the author checks and publishes it, the site builds, signs and runs a
// distribution with it, and the author packs its artifact against that distribution.
type module struct {
	name          string // of its directory in testdata and of what is made from it
	path, version string
	plugin        string
	key           string // that it provides
}

var (
	blobFS     = module{"blobfs", "example.com/acme/blobfs", "v0.1.0", "acme/blob-fs", "blob"}
	eventsPull = module{"eventspull", "example.com/acme/eventspull", "v0.1.0", "acme/events-pull", "events"}
)

// sources is the directory of what the author writes.
func (m module) sources(t testing.TB) string {
	t.Helper()
	dir := filepath.Join("testdata", m.name)
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("the author has no module %s: %v", m.name, err)
	}
	return dir
}

// The author's repository of one module: where it is, and how a program runs there. Each has an
// aiops home of its own, since the distribution of a site that takes the one says nothing of
// the other.
type author struct {
	work string
	run  func(t *testing.T, dir string, args ...string) exitenv.Result
}

// inRepository is the machine of the third-party author or, where there is no container
// runtime, a directory of this host whose go command has the module proxy and a module cache
// of its own, and whose suites get the database alone.
func (e *exit) inRepository(t *testing.T, m module) author {
	t.Helper()
	if e.author != nil {
		return author{filepath.Join(e.author.Work, m.name), func(t *testing.T, dir string, args ...string) exitenv.Result {
			t.Helper()
			on := e.author.With("AIOPS_HOME=" + filepath.Join(e.author.Root, "aiops-"+m.name))
			on.T = t
			return on.Run(dir, args...)
		}}
	}
	root := filepath.Join(e.Root, "author")
	mod := filepath.Join(root, "mod")
	e.t.Cleanup(func() { exitenv.Writable(mod) })
	return author{filepath.Join(root, "work", m.name), func(t *testing.T, dir string, args ...string) exitenv.Result {
		t.Helper()
		if args[0] == "aiopsctl" {
			args = append([]string{e.AIOPSctl}, args[1:]...)
		}
		return onHost(t, dir, []string{"AIOPS_HOME=" + filepath.Join(root, "aiops-"+m.name), "GOMODCACHE=" + mod, "GOPROXY=file://" + e.Proxy, "GOSUMDB=off",
			"GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-mod=readonly", "AIOPS_TEST_S3="}, args...)
	}}
}

// does is run for a program that has to end with 0.
func (a author) does(t *testing.T, dir string, args ...string) exitenv.Result {
	t.Helper()
	r := a.run(t, dir, args...)
	if r.Code != 0 {
		t.Fatalf("the author runs %q: exit %d", args, r.Code) // its output is in the log of the test
	}
	return r
}

// source is the directory of the module in the author's repository.
func (a author) source() string { return filepath.Join(a.work, "source") }

// checks is the author's part: from the sources of the module alone, plugin check writes the
// generated half and passes steps 1 to 5, the suite of its key among them. Step 7 denies what
// the site has to add to the bindings of the release, and nothing else. The author then
// publishes the module through the module proxy, and checks returns its sum.
func (e *exit) checks(t *testing.T, m module) (sum string) {
	t.Helper()
	a := e.inRepository(t, m)
	dir := a.source()
	exitenv.CopyDir(t, m.sources(t), dir)
	exitenv.Write(t, filepath.Join(dir, "LICENSE"), exitenv.Read(t, filepath.Join(e.Repo, "LICENSE")))
	exitenv.Write(t, filepath.Join(dir, "go.mod"), strings.ReplaceAll(exitenv.Read(t, filepath.Join(dir, "go.mod")), " v0.0.0\n", " "+version+"\n"))
	a.run(t, dir, "aiopsctl", "plugin", "check", "--write") // fails until go mod tidy adds the modules of the tests that it writes
	a.does(t, dir, "go", "mod", "tidy")
	if mod := exitenv.Read(t, filepath.Join(dir, "go.mod")); strings.Contains(mod, "replace") || !strings.Contains(mod, "github.com/mutex-solutions/aiops-platform/sdk "+version+"\n") {
		t.Errorf("the go.mod of the author has a replace line, or requires another SDK than %s:\n%s", version, mod)
	}
	r := a.run(t, dir, "aiopsctl", "plugin", "check", "--json")
	var rep operations.CheckReport
	if err := json.Unmarshal([]byte(r.Out), &rep); err != nil || len(rep.Steps) != 8 {
		t.Fatalf("plugin check --json: exit %d, %v", r.Code, err)
	}
	for _, step := range rep.Steps {
		if step.N <= 5 && step.Outcome != operations.StepPass {
			t.Fatalf("step %d of plugin check, %s, is %s: %+v", step.N, step.Name, step.Outcome, step.Diagnostics)
		}
		for _, d := range step.Diagnostics {
			if step.N > 5 && !d.Warning && !strings.Contains(d.Text, "is not in its binding") {
				t.Errorf("step %d of plugin check denies more than the bindings of the release: %s", step.N, d.Text)
			}
		}
	}
	return modsrc.Zip(t, e.Proxy, m.path, m.version, dir)
}

// takesModule has the site build, sign and run a distribution of the test release with the
// third-party module, for which its dist.yaml has bindings. It returns the directory that dist
// build wrote. given is that of site.builds.
func (s *site) takesModule(t *testing.T, e *exit, m module, sum, bindings string, given bool) (build string) {
	t.Helper()
	dir, key := filepath.Join(s.work, m.name), "site-"+m.name
	build = filepath.Join(dir, "build")
	exitenv.Write(t, filepath.Join(dir, "dist.yaml"), fmt.Sprintf(`release: %s
plugins:
  - {module: %s, version: %s, sum: %s}
bindings:
%s`, e.Release, m.path, m.version, sum, bindings))
	r := s.builds(t, dir, given)
	if r.Code != 0 {
		t.Fatalf("dist build: exit %d", r.Code) // its output is in the log of the test
	}
	exitenv.Passed(t, r, m.path)
	sameSources(t, filepath.Join(e.Root, "release", "aiops", "aiops"), filepath.Join(build, "aiops", "aiops"), m, sum)
	s.does(t, "key", "generate", key)
	s.does(t, "trust", "add", key+".pub", "--distribution")
	s.does(t, "dist", "sign", filepath.Join(build, "image"), "--key", key+".key")
	if said := s.does(t, "dist", "use", filepath.Join(build, "image")); !strings.Contains(said, "restart-required: image") {
		t.Fatalf("dist use of the image that dist build wrote: %s", said)
	}
	s.takes(t, build)
	return build
}

// installsModule has the author pack the plugin and the site install it into the running
// process, its row disabled: a row of a third party needs the attestation of its artifact.
// The gate at plugin pack reads the manifest of a distribution, and that of the release does
// not allow the plugin, so the site hands the author its own, with its aiopsctl, as an
// operator does who has asked for the plugin. There plugin check passes in full. The author
// reaches no registry, so the job pushes the artifact.
func (s *site) installsModule(t *testing.T, e *exit, m module, build string) {
	t.Helper()
	a := e.inRepository(t, m)
	from, out, key := filepath.Join(a.work, "from-site"), filepath.Join(a.work, "artifact"), "author-"+m.name
	if err := os.CopyFS(from, os.DirFS(build)); err != nil { // which keeps what may run
		t.Fatal(err)
	}
	exitenv.Write(t, filepath.Join(from, "site.pub"), exitenv.Read(t, filepath.Join(s.work, "site-"+m.name+".pub")))
	ctl := filepath.Join(from, "aiopsctl", "aiopsctl")
	a.does(t, from, "aiopsctl", "trust", "add", "site.pub", "--distribution")
	a.does(t, from, "aiopsctl", "dist", "use", filepath.Join(from, "image"))
	a.does(t, a.source(), ctl, "plugin", "check")
	a.does(t, a.work, ctl, "key", "generate", key)
	a.does(t, a.source(), ctl, "plugin", "pack", "--out", out)
	a.does(t, a.work, ctl, "plugin", "sign", "--key", key+".key", "--out", out)
	art, _ := exitenv.ArtifactOf(t, out)
	if got := fmt.Sprint(exitenv.AttestationOf(t, out, art).Predicate.Definitions[m.key]); !strings.Contains(got, "halves:[obligations guard]") {
		t.Errorf("the attestation of %s names %s of %s; want both halves of its suite", m.plugin, got, m.key)
	}
	r := e.hostctl(t, a.work, filepath.Join(e.Root, "packer"), "plugin", "push", e.Reg+"/"+m.plugin, "--out", out)
	if r.Code != 0 {
		t.Fatalf("push the artifact of %s: exit %d", m.plugin, r.Code)
	}
	exitenv.Write(t, filepath.Join(s.work, key+".pub"), exitenv.Read(t, filepath.Join(a.work, key+".pub")))
	s.does(t, "trust", "add", key+".pub", "--ids", m.plugin, "--runtimes", "inproc")
	s.install(t, strings.TrimSpace(r.Out))
}

// sameSources holds the server that a site built to the modules of the server of the release,
// each at its version and sum, those of the repository among them, and to the third-party
// module beside them.
func sameSources(t *testing.T, release, site string, m module, sum string) {
	t.Helper()
	modules := func(file string) map[string]string {
		info, err := buildinfo.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, m := range info.Deps {
			if m.Replace != nil {
				t.Errorf("%s has the module %s replaced", filepath.Base(file), m.Path)
			}
			out[m.Path] = m.Version + " " + m.Sum
		}
		return out
	}
	want, got := modules(release), modules(site)
	if own := "github.com/mutex-solutions/aiops-platform"; !strings.Contains(want[own], version+" h1:") || !strings.Contains(want[own+"/sdk"], version+" h1:") {
		t.Fatalf("the server of the release names its own modules as %q and %q", want[own], want[own+"/sdk"])
	}
	want[m.path] = m.version + " " + sum
	if changed := exitenv.Changed(want, got); len(changed) != 0 {
		t.Errorf("the server of the site has other modules than the release and %s: %q", m.path, changed)
	}
}

// testsPass runs the tests of the module m of a third party against the modules of this
// checkout, in a copy. Their dependencies are those of the checkout, in the module cache.
func testsPass(t *testing.T, m module) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "module")
	exitenv.CopyDir(t, m.sources(t), work)
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	edit := []string{"mod", "edit"}
	for _, own := range []string{"sdk", "sdk/kernel", "sdk/testkit"} {
		edit = append(edit, "-replace=github.com/mutex-solutions/aiops-platform/"+own+"="+filepath.Join(repo, filepath.FromSlash(own)))
	}
	for _, args := range [][]string{edit, {"test", "-race", "-count=1", "./..."}} {
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir, cmd.Env = work, append(os.Environ(), "PWD="+work, "GOWORK=off", "GOFLAGS=-mod=mod", "GOSUMDB=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %q in %s: %v\n%s", args, m.path, err, out)
		}
	}
}
