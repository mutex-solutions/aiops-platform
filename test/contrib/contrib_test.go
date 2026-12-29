// SPDX-License-Identifier: Apache-2.0

package contrib

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/dist/contrib"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// asServer has the test binary run as the server of withContrib.
const asServer = "AIOPS_CONTRIB_TEST_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(asServer) == "" {
		os.Exit(m.Run())
	}
	d, err := withContrib()
	if err != nil {
		panic(err)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	os.Exit(serve.Run(context.Background(), "aiops-test", serve.Env{Args: os.Args[1:], Getenv: os.Getenv, Stdout: os.Stdout, Stderr: os.Stderr, Signals: sigs}, d))
}

// withContrib is the test distribution with the plugins under contrib/, as aiops-contrib is the
// release with them: the release links no in-process consumer of blob, and the test
// distribution has example-scoped.
func withContrib() (serve.Distribution, error) {
	d, err := testdist.Distribution()
	if err != nil {
		return d, err
	}
	keys, table := d.Registry.Keys, append(testdist.Modules(), contribModules()...)
	if d.Registry, err = dist.Table(d.Registry.Remote, table...); err != nil {
		return d, err
	}
	d.Registry.Keys = keys
	defs := map[string]string{"contrib/blob-dir": `{"blob": {"version": "0.2", "suite": 1}, "launch": {"version": "0.10"}}`, "contrib/signal-ingest-sample": `{"signals": {"version": "0.1", "suite": 1}}`}
	for _, m := range contribModules() {
		if d.Signed, err = trusted.With(d.Signed, dist.ModulePath+"/"+m.Plugin.ID, m.Manifest, defs[m.Plugin.ID]); err != nil {
			return d, err
		}
	}
	signed := string(d.Signed)
	for _, key := range []string{"drained", "moduleTable"} { // what dist.yaml binds of contrib/
		list := regexp.MustCompile(`(?m)^    ` + key + `:\n(      - .*\n)+`).FindString(signed)
		if list == "" {
			return d, fmt.Errorf("the signed manifest has no binding of %s", key)
		}
		signed = strings.Replace(signed, list, list+"      - contrib/blob-dir\n", 1) // a sorted set
	}
	d.Signed = []byte(signed)
	// The site holds durable, for whose first start the second of the test distribution is too short on a busy host.
	if _, _, d.Limits, err = dist.Load(); err != nil {
		return d, err
	}
	// The profile and the bundles are those of the image.
	d.Shipped = contrib.Shipped()
	return d, nil
}

// contribModules are the modules that aiops-contrib adds to the table of aiops.
func contribModules() []dist.Module { return contrib.Modules()[len(dist.Modules()):] }

// aiops-contrib boots self-host-full with every contrib row disabled: the rows that run are those
// of aiops on the same profile, each ACTIVE, and none is of a contrib plugin
// (08-profiles-roadmap-adrs.md section 2.2).
func TestSelfHostFullBootsAlikeOnBothImagesOnDSN(t *testing.T) {
	var rows [][]string
	for _, c := range []struct {
		cmd  string
		load func() ([]byte, error)
	}{
		{"cmd/aiops", func() ([]byte, error) { _, b, _, err := dist.Load(); return b, err }},
		{"cmd/aiops-contrib", func() ([]byte, error) { _, b, _, err := contrib.Load(); return b, err }},
	} {
		signed, err := c.load()
		if err != nil {
			t.Fatal(err)
		}
		s := newSite(t)
		trusted.Write(t, s.home, signed)
		rows = append(rows, s.start(t, built(t, c.cmd)))
	}
	if !slices.Equal(rows[0], rows[1]) || !slices.Contains(rows[1], "blob-s3") {
		t.Errorf("aiops runs the rows %v, and aiops-contrib %v", rows[0], rows[1])
	}
}

// On contrib/blob-dir a row of another plugin keeps its object as the file
// aiops/<tenant>/<scope>/<key> of the directory that the site names, under the scope that the
// module table gives it, and a later process finds it there. The row is enabled by a patch of the
// row that the image ships, in place of blob-s3.
func TestARowKeepsItsObjectInTheDirectoryOnDSN(t *testing.T) {
	d, err := withContrib()
	if err != nil {
		t.Fatal(err)
	}
	s := newSite(t)
	trusted.Write(t, s.home, d.Signed)
	dir := t.TempDir()
	toys, err := os.ReadFile(harness.PatchFile("full-shape.toys.yml")) // what the test distribution requires
	if err != nil {
		t.Fatal(err)
	}
	s.append(t, fmt.Sprintf(`- {id: blob-s3, enabled: false}
- {id: blob-dir, enabled: true, config: {dir: %q}}
- {id: "pillar-incident:remediation-executor-kubernetes", enabled: false} # it makes keys required that this distribution does not list
- insert:
    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api], config: {deadline: 30s}}
    - {id: caller, plugin: %s, roles: [api]}
    - {id: keeper, plugin: %s, roles: [api], config: {name: keeper}}
%s`, dir, caller.ID, scoped.ID, toys))
	t.Setenv(asServer, "1")
	object := filepath.Join(dir, "aiops", "default", filepath.FromSlash(scoped.ID), scoped.Name)
	for i, c := range []struct{ msg, reply, file string }{
		{"put v", "keeper: put v", "v"},
		{"get", scoped.Values{KV: "v", Blob: "v", Secret: "v"}.Reply("keeper", "get"), "v"},
		{"delete", "keeper: delete", ""},
	} {
		if i < 2 { // the get asks a process that did not put
			if rows := s.start(t, os.Args[0]); !slices.Contains(rows, "blob-dir") || slices.Contains(rows, "blob-s3") {
				t.Fatalf("the site runs the rows %v", rows)
			}
		}
		if got := s.calls(t, c.msg); got.Reply != c.reply || got.Error != "" {
			t.Fatalf("the consumer answers %q with %+v, want %q", c.msg, got, c.reply)
		}
		if b, err := os.ReadFile(object); string(b) != c.file || (c.file == "") != errors.Is(err, fs.ErrNotExist) {
			t.Errorf("after %q the file of the object holds %q, %v; want %q", c.msg, b, err, c.file)
		}
		if i == 0 {
			s.stop(t)
		}
	}
	if objects, err := s.bucket.Objects(t.Context()); err != nil || len(objects) != 0 {
		t.Errorf("the bucket of blob-s3 holds %v, %v; want nothing", objects, err)
	}
}

// plugin check passes on each plugin under contrib/, run by the aiopsctl of the repository in the
// module of the plugin, against the signed manifest of aiops-contrib: the manifest and its generated
// half, the static checks, the tests, the suites of what it provides, and the gate
// (08-profiles-roadmap-adrs.md section 1.5).
func TestPluginCheckOnEveryContribPlugin(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the tests of each contrib module once more; make contrib runs it")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	home, ctl := t.TempDir(), built(t, "cmd/aiopsctl")
	trusted.Write(t, home, signed)
	for _, m := range contribModules() {
		t.Run(m.Plugin.ID, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), ctl, "plugin", "check", "--against", filepath.Join(repo, "dist", "contrib", "distribution.yaml"))
			cmd.Dir, cmd.Env = filepath.Join(repo, filepath.FromSlash(m.Plugin.ID)), append(os.Environ(), "AIOPS_HOME="+home)
			out, err := cmd.CombinedOutput()
			for n, step := range []string{"manifest", "parity", "static", "alone", "conformance"} {
				if want := fmt.Sprintf("step %d %s: pass\n", n+1, step); err != nil || !strings.Contains(string(out), want) {
					t.Fatalf("plugin check: %v, want %q in\n%s", err, want, out)
				}
			}
		})
	}
}

// calls has the caller of the site ask every echoer msg, and returns what keeper answers.
func (s *site) calls(t *testing.T, msg string) caller.Reply {
	t.Helper()
	run := runfile.Dir(s.home)
	if err := runfile.Write(run, caller.Control, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	var out caller.Outcome
	for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(run, caller.Result))
		if err == nil && json.Unmarshal(b, &out) == nil && out.Request == fmt.Sprintf("%x", sha256.Sum256([]byte(msg))) {
			return out.Echoers["keeper"]
		}
		if time.Now().After(end) {
			t.Fatalf("no reply to %q", msg)
		}
	}
}
