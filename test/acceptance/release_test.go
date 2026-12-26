// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
	"github.com/mutex-solutions/aiops-platform/test/release"
)

// built is the release on which the legs of a contributor run: what the builder wrote of the modules of this
// tree in the two phases of a release, with a throwaway key. It is the test release, whose module table is
// that of the release with a few toys, since CI builds it once for a commit (make test-release).
type built struct {
	dir string // of the output of the builder
	src string // the module source: the modules of the repository and all that a build on the release needs
}

var theBuilt struct {
	sync.Once
	built
}

// theRelease returns it. It takes the file that AIOPS_TEST_RELEASE names, or builds it, once.
func theRelease(t *testing.T) built {
	t.Helper()
	if testing.Short() || os.Getenv("AIOPS_TEST_DSN") == "" || os.Getenv("AIOPS_TEST_S3") == "" {
		t.Skip("a release is built with every suite on the test stores: make leg-c and make leg-d run it")
	}
	download := filepath.Join(goEnv(t, "GOMODCACHE"), "cache", "download", builder.Toolchain, "@v", builder.ToolchainVersion+".zip")
	if _, err := os.Stat(download); err != nil {
		t.Skipf("the module cache holds no %s@%s, with which a release is built: make leg-c and make leg-d fetch it", builder.Toolchain, builder.ToolchainVersion)
	}
	theBuilt.Do(func() {
		at, err := os.MkdirTemp("", "aiops-acceptance-")
		if err != nil {
			t.Fatal(err)
		}
		r := built{dir: filepath.Join(at, "release"), src: filepath.Join(at, "modules")}
		if err := builder.Serve(repo(), release.Version, r.src); err != nil {
			t.Fatal(err)
		}
		given := release.Given(t, r.src, r.dir)
		t.Setenv("GOPROXY", "")
		modsrc.Fill(t, repo(), r.src)
		if !given {
			release.Build(t, release.Request{Repo: repo(), Source: r.src, Cache: filepath.Join(at, "cache"), Out: r.dir, DSN: os.Getenv("AIOPS_TEST_DSN"), S3: os.Getenv(builder.S3Var)})
		}
		theBuilt.built = r
	})
	if theBuilt.dir == "" {
		t.Fatal("the release was not built")
	}
	return theBuilt.built
}

func goEnv(t *testing.T, name string) string {
	t.Helper()
	b, err := exec.Command("go", "env", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// desk is where a contributor or an operator types: a directory, a home of aiopsctl, the aiopsctl that he
// has, and nothing of the environment of the test but the test stores.
type desk struct {
	*testing.T
	work, home, ctl string
	env             []string
}

// newDesk is a desk with the aiopsctl of the release and programs on its PATH, none for nobody's.
func newDesk(t *testing.T, r built, programs string, env ...string) *desk {
	t.Helper()
	d := &desk{T: t, work: t.TempDir(), home: filepath.Join(t.TempDir(), "home"), ctl: filepath.Join(r.dir, "aiopsctl", "aiopsctl")}
	if programs == "" {
		programs = t.TempDir() // which is empty
	}
	d.env = append([]string{"PATH=" + programs, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "AIOPS_HOME=" + d.home, "AIOPS_KEY_PASSWORD=a throwaway key",
		"AIOPS_TEST_DSN=" + os.Getenv("AIOPS_TEST_DSN"), "AIOPS_TEST_S3=" + os.Getenv("AIOPS_TEST_S3")}, env...)
	return d
}

// forTest has the desk report to a subtest, until what it returns is called.
func (d *desk) forTest(t *testing.T) func() {
	of := d.T
	d.T = t
	return func() { d.T = of }
}

// run runs a program in dir, "" for the working directory: aiopsctl where args do not begin with a path.
func (d *desk) run(dir string, args ...string) exitenv.Result {
	d.Helper()
	if !strings.Contains(args[0], "/") {
		args = append([]string{d.ctl}, args...)
	}
	if dir == "" {
		dir = d.work
	}
	cmd := exec.CommandContext(context.WithoutCancel(d.Context()), args[0], args[1:]...)
	var out, said strings.Builder
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, append(d.env, "PWD="+dir), &out, &said
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		d.Fatal(err)
	}
	return exitenv.Result{Code: cmd.ProcessState.ExitCode(), Out: out.String(), ErrOut: said.String()}
}

// does is run for a program that has to do what it is asked. It returns what was printed, with no space around it.
func (d *desk) does(dir string, args ...string) string {
	d.Helper()
	r := d.run(dir, args...)
	if r.Code != 0 {
		d.Fatalf("%q: exit %d\n%s\n%s", args, r.Code, r.Out, r.ErrOut)
	}
	return strings.TrimSpace(r.Out)
}
