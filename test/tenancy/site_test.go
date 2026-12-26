// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// budget bounds every wait for a process.
const budget = time.Minute

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	if released.dir != "" {
		_ = os.RemoveAll(released.dir)
	}
	os.Exit(code)
}

// released is cmd/aiops, built once for all tests.
var released struct {
	sync.Once
	dir string
	err error
}

func release(t testing.TB) string {
	t.Helper()
	if testing.Short() {
		t.Skip(harness.SkipMessage)
	}
	released.Do(func() {
		if released.dir, released.err = os.MkdirTemp("", "aiops-release-"); released.err != nil {
			return
		}
		out, err := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags,
			[]string{"-o", filepath.Join(released.dir, "aiops"), "github.com/mutex-solutions/aiops-platform/cmd/aiops"})...).CombinedOutput()
		if err != nil {
			released.err = fmt.Errorf("go build of cmd/aiops: %w\n%s", err, out)
		}
	})
	if released.err != nil {
		t.Fatal(released.err)
	}
	return filepath.Join(released.dir, "aiops")
}

// site is one empty database with the roles of a site, and the files that aiops-base names.
type site struct {
	testing.TB
	db   *sqlfake.Bundle
	refs string
}

func newSite(t testing.TB) *site {
	t.Helper()
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: the exit runs on the real stores")
	}
	s := &site{TB: t, db: sqlfake.New(t), refs: t.TempDir()}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s3)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(s.refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// layer is what the patch of every profile here begins with: the role prefix of the database,
// which other sites share the server with, and any ports. The rest of aiops-base runs as it ships.
func (s *site) layer() string {
	return fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
`, s.db.RolePrefix) + smokeboot.AnyPorts
}

func patchOf(profile string) string { return "profiles/" + profile + "/aiops.patch.yml" }

// proc is a process of a site.
type proc struct {
	*harness.Proc
	s    *site
	home string // the patch of the profile, below the home
	ops  uint64
}

// noGateway is what a site of dev with no gateway and no telemetry stores beside it says: with the
// row, every tenant waits until its four stores are proven (ADR-068 decision 39).
const noGateway = "- {id: stack-provisioning, enabled: false}\n"

// shipped starts the release on the profile, with more behind the layer of the site and files
// for its home.
func (s *site) shipped(profile, more string, files map[string]string) *proc {
	s.Helper()
	_, signed, _, err := dist.Load()
	if err != nil {
		s.Fatal(err)
	}
	if profile == "dev" {
		more = noGateway + more
	}
	return s.start(release(s.TB), harness.Options{Profile: profile, Signed: signed}, more, files)
}

// toys starts the test distribution, which holds the plugins of the release beside its toys.
func (s *site) toys(profile, more string, files map[string]string) *proc {
	s.Helper()
	return s.start(harness.Binary(s.TB), harness.Options{Profile: profile}, more, files)
}

func (s *site) start(bin string, o harness.Options, more string, files map[string]string) *proc {
	s.Helper()
	o.Context, o.Limits, o.RefsDir = s.Context(), harness.ReleaseLimits, s.refs
	o.Install = func(home string) error {
		for name, text := range files {
			if err := write(home, name, text); err != nil {
				return err
			}
		}
		return write(home, patchOf(o.Profile), s.layer()+more)
	}
	p, err := harness.Start(s, bin, o)
	if err != nil {
		s.Fatal(err)
	}
	s.Cleanup(func() {
		if s.Failed() {
			s.Logf("the output of a process:\n%s", p.Output())
		}
		p.Release()
	})
	return &proc{Proc: p, s: s, home: patchOf(o.Profile)}
}

func write(home, name, text string) error {
	p := filepath.Join(home, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(text), 0o600)
}

// wait waits until ok holds.
func (p *proc) wait(what string, ok func(harness.Snapshot) bool) harness.Snapshot {
	p.s.Helper()
	got, held := p.Until(budget, ok)
	if !held {
		p.s.Fatalf("not in %s: %s: status %+v, state %+v", budget, what, got.Status, got.State)
	}
	return got
}

// states are the rows of the status by their ids, the copies in the trees among them.
func states(got harness.Snapshot) map[string]string {
	out := map[string]string{}
	for _, r := range got.Status.Rows {
		out[r.ID] = r.State
	}
	return out
}

// ready waits until the process is ready and each of the rows is ACTIVE.
func (p *proc) ready(rows ...string) {
	p.s.Helper()
	p.wait("ready with "+strings.Join(rows, ", "), func(got harness.Snapshot) bool {
		is := states(got)
		return got.Running() && got.Status.Ready && !slices.ContainsFunc(rows, func(id string) bool { return is[id] != "ACTIVE" })
	})
}

func (p *proc) stop() {
	p.s.Helper()
	if code := p.Stop(30 * time.Second); code != 0 {
		p.s.Errorf("the process ends with %d", code)
	}
}

// until waits until query gives want.
func (s *site) until(what, query string, want ...string) {
	s.Helper()
	var got []string
	var err error
	for end := time.Now().Add(budget); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got, err = smokeboot.Column(s.Context(), s.db, query); err == nil && slices.Equal(got, want) { // an error: no schema yet
			return
		}
	}
	s.Fatalf("%s: the database holds %q, %v; want %q", what, got, err, want)
}

func (s *site) is(what, query string, want ...string) {
	s.Helper()
	if got, err := smokeboot.Column(s.Context(), s.db, query); err != nil || !slices.Equal(got, want) {
		s.Errorf("%s: the database holds %q, %v; want %q", what, got, err, want)
	}
}

// ask has the row example-caller whose directory is dir send msg, and returns what the echoer
// toy answers.
func (s *site) ask(dir, msg string) caller.Reply {
	s.Helper()
	control := filepath.Join(dir, caller.Control)
	if err := os.WriteFile(control+".tmp", []byte(msg), 0o600); err != nil {
		s.Fatal(err)
	}
	if err := os.Rename(control+".tmp", control); err != nil {
		s.Fatal(err)
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
	for end := time.Now().Add(budget); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var got caller.Outcome
		if b, err := os.ReadFile(filepath.Join(dir, caller.Result)); err == nil && json.Unmarshal(b, &got) == nil && got.Request == want {
			return got.Echoers["toy"]
		}
	}
	s.Fatalf("no answer to %q in %s", msg, budget)
	return caller.Reply{}
}
