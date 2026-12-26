// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	toyconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/toy-consumer"
	unsignedrow "github.com/mutex-solutions/aiops-platform/test/dist/plugins/unsigned-row"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The cells of a ${secret:} reference on the built binary (ADR-064 decisions 38 and 43). No
// row writes a secret in the scope of another, so a case puts one through a row of
// aiops/example-scoped, the seeder, and reads it as the note of a second row of that plugin,
// whose scope is the same one.

// asServer makes this test binary the server of the test distribution, for the plain run of
// make check (-short), which builds no other binary.
const asServer = "AIOPS_TEST_AS_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(asServer) != "" {
		os.Exit(server())
	}
	flag.Parse()
	_ = flag.Set("test.parallel", "64") // slots bounds what runs at once, and most of it waits
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

// server is what test/dist/cmd/aiops-test does.
func server() int {
	d, err := Distribution()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return boot.ExitInternal
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	return serve.Run(context.Background(), "aiops-test", serve.Env{Args: os.Args[1:], Getenv: os.Getenv, Stdout: os.Stdout, Stderr: os.Stderr, Signals: sigs}, d)
}

// refsBudget bounds each wait of these cases.
const refsBudget = 40 * time.Second

const (
	// kekKey is what kek-local-file wraps with, 32 bytes.
	kekKey = "an example of a key for the test"
	// secretRows are the rows between sql and secrets, and kv, beside durableRows. The key
	// of kek is a file, so that a case says when secrets starts.
	secretRows = `    - {id: kek, plugin: aiops/kek-local-file, roles: [api], config: {key: "${file:kek}"}}
    - {id: secrets, plugin: aiops/secrets, roles: [api]}
    - {id: kvp, plugin: aiops/kv-postgres, roles: [api]}
`
	// scopedRows are the seeder, what it needs beside, and the caller that asks it. The site has
	// no jobs and no events, so audit-test and tenants-test stand for the chain and the directory.
	scopedRows = `    - {id: blobs, plugin: aiops/blob-s3, roles: [api], config: {endpoint: "${env:AIOPS_REF_OBJECTS}", bucket: objects, accessKey: id, secretKey: "${env:AIOPS_REF_OBJECTS_KEY}"}}
    - {id: audit-test, plugin: aiops-test/audit-test, roles: [api]}
    - {id: tenants-test, plugin: aiops-test/tenants-test, roles: [api], config: {tenants: [default]}}
    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api], config: {deadline: 30s}}
    - {id: caller, plugin: aiops/example-caller, roles: [api]}
    - {id: seeder, plugin: aiops/example-scoped, roles: [api], config: {name: seeder}}
`
	// packedRow and plainRow are the rows of installArtifact.
	packedRow, plainRow = "unsigned-row:packed", "unsigned-row:plain"
	readerRow           = `    - {id: reader, plugin: aiops/example-scoped, roles: [api], required: %t, config: {name: reader, note: "${secret:%s}"}}
`
)

// objects answers the calls on one object at a time, in memory. It is no S3 server and checks
// no signature: these cases read nothing of blob, whose own cases run on the object store.
func objects(t *testing.T) string {
	var held sync.Map
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch v, ok := held.Load(r.URL.Path); {
		case r.Method == http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			held.Store(r.URL.Path, b)
		case ok:
			_, _ = w.Write(v.([]byte))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// secretSite is a site whose secrets outlive its processes: one database, the files of its
// references and its live layer.
type secretSite struct {
	t          *testing.T
	opts       harness.Options
	live, rows string
}

func newSecretSite(t *testing.T) *secretSite {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	db, env := durableSite(t)
	env["AIOPS_REF_OBJECTS"], env["AIOPS_REF_OBJECTS_KEY"] = objects(t), "key"
	dir := t.TempDir()
	s := &secretSite{t: t, live: filepath.Join(dir, "live.yml"), rows: fmt.Sprintf(durableRows, db.RolePrefix, "RUNTIME") + secretRows + scopedRows}
	s.opts = harness.Options{Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: dir, Install: installArtifact, Patches: []string{harness.PatchFile("restart-policy.patient.yml"), s.live}}
	for k, v := range env {
		s.opts.Env = append(s.opts.Env, k+"="+v)
	}
	s.unlock()
	return s
}

// installArtifact installs in home an artifact whose code this binary links, for the profile
// smoke, with two disabled rows: one of the seeder's plugin, and one of its own that needs
// nothing of a site of secrets.
func installArtifact(home string) error {
	err := trusted.Install(home, trusted.Artifact{Manifest: dist.Manifest(manifests, "plugins/unsigned-row"), Definitions: `{"toy": {"version": "0.1"}}`,
		Bundle: []byte("- insert:\n    - {id: packed, plugin: " + scoped.ID + ", roles: [api], enabled: false, config: {name: packed}}\n" +
			"    - {id: plain, plugin: " + unsignedrow.ID + ", roles: [api], enabled: false}\n")})
	if err == nil {
		err = os.MkdirAll(filepath.Join(home, "profiles", "smoke"), 0o755)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(home, "profiles", "smoke", "profile.yaml"), []byte("bundles: [smoke, "+unsignedrow.ID+"]\n"), 0o644)
	}
	return err
}

// unlock writes the key of kek, without which secrets waits.
func (s *secretSite) unlock() { s.file(filepath.Join(s.opts.RefsDir, "kek"), kekKey) }

func (s *secretSite) file(name, body string) {
	s.t.Helper()
	if err := os.WriteFile(name+".tmp", []byte(body), 0o600); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		s.t.Fatal(err)
	}
}

// start starts a process of the site with the rows more on its live layer.
func (s *secretSite) start(more string) *refsProc {
	s.t.Helper()
	s.file(s.live, s.rows+more)
	return startRefs(s.t, s.opts)
}

// refsProc is one process of the built binary.
type refsProc struct {
	*harness.Proc
	t    *testing.T
	ops  uint64
	asks int
}

func startRefs(t *testing.T, o harness.Options) *refsProc {
	t.Helper()
	bin, err := os.Executable()
	if testing.Short() {
		o.Env = append(o.Env, asServer+"=1")
	} else {
		bin = harness.Binary(t)
	}
	if err != nil {
		t.Fatal(err)
	}
	p, err := harness.Start(t, bin, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", p.Output())
		}
		p.Release()
	})
	return &refsProc{Proc: p, t: t}
}

// until waits for a snapshot of which ok holds.
func (p *refsProc) until(what string, ok func(harness.Snapshot) bool) harness.Snapshot {
	p.t.Helper()
	s, held := p.Until(refsBudget, ok)
	if !held {
		p.t.Fatalf("timed out waiting for %s; exited %t with %d, status %+v", what, s.Exited, s.Code, s.Status)
	}
	return s
}

func (p *refsProc) active(ids ...string) harness.Snapshot {
	p.t.Helper()
	return p.until(fmt.Sprintf("ACTIVE rows %q", ids), func(s harness.Snapshot) bool {
		return s.Running() && !slices.ContainsFunc(ids, func(id string) bool { return s.RowState(id) != "ACTIVE" })
	})
}

func (p *refsProc) stop() {
	p.t.Helper()
	if code := p.Stop(refsBudget); code != boot.ExitOK {
		p.t.Errorf("the process ended with %d", code)
	}
}

// ask has the caller send msg to each echoer and returns their replies.
func (p *refsProc) ask(msg string) map[string]caller.Reply {
	p.t.Helper()
	control := filepath.Join(p.RunDir(), caller.Control)
	if err := os.WriteFile(control+".tmp", []byte(msg), 0o600); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Rename(control+".tmp", control); err != nil {
		p.t.Fatal(err)
	}
	var out caller.Outcome
	p.until("the answers to "+msg, func(harness.Snapshot) bool {
		out = caller.Outcome{} // a map keeps the names of an older file
		return p.ReadJSON(caller.Result, &out) && out.Request == fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
	})
	return out.Echoers
}

// put keeps value in each store of the seeder.
func (p *refsProc) put(value string) {
	p.t.Helper()
	p.active("seeder", "caller")
	if got := p.ask("put " + value)["seeder"]; got.Reply != "seeder: put "+value {
		p.t.Fatalf("put %s: %+v", value, got)
	}
}

// reads holds what the row name answers to a get to want.
func (p *refsProc) reads(name string, want scoped.Values) {
	p.t.Helper()
	p.asks++ // a message that is not the one before it, or the caller does not send it
	msg := fmt.Sprintf("get %d", p.asks)
	if got := p.ask(msg)[name]; got.Error != "" || got.Reply != want.Reply(name, msg) {
		p.t.Errorf("%s answers %+v, want %q", name, got, want.Reply(name, msg))
	}
}

// submit has the process apply rows as its live layer, and returns the operation.
func (p *refsProc) submit(s *secretSite, rows string) teststate.Op {
	p.t.Helper()
	s.file(s.live, rows)
	p.ops++
	if err := p.Submit(fmt.Sprint(p.ops)); err != nil {
		p.t.Fatal(err)
	}
	return *p.until("the end of the operation", func(s harness.Snapshot) bool { return s.OpDone(p.ops) }).State.Reload
}

// fibers returns the instances of a plugin.
func fibers(s harness.Snapshot, plugin string) []uint64 {
	var out []uint64
	for _, f := range s.Kernel {
		if f.Plugin == plugin {
			out = append(out, f.ID)
		}
	}
	slices.Sort(out)
	return out
}

// A row that a live operation brings reads the secret of its own scope.
func TestSecretRefResolvesInItsOwnScope(t *testing.T) {
	beside(t)
	s := newSecretSite(t)
	p := s.start("")
	p.put("s3cret")
	if op := p.submit(s, s.rows+fmt.Sprintf(readerRow, false, scoped.Name)); op.Status != "passed" {
		t.Fatalf("the operation that brings the reader: %+v", op)
	}
	p.active("reader")
	p.reads("reader", scoped.Values{KV: "s3cret", Blob: "s3cret", Secret: "s3cret", Note: "s3cret"})
	p.reads("seeder", scoped.Values{KV: "s3cret", Blob: "s3cret", Secret: "s3cret"})
	p.stop()
}

// A live operation that points a row at a secret that its scope does not hold is rejected at
// admission, and the row keeps its instance. The name is one that another scope holds: that
// of another plugin, and that of the same plugin outside the artifact of the row.
func TestSecretRefOfAnotherScopeIsRejected(t *testing.T) {
	beside(t)
	s := newSecretSite(t)
	const enable = "- {id: " + packedRow + ", enabled: true}\n"
	p := s.start("")
	p.put("theirs")
	if op := p.submit(s, s.rows+enable); op.Status != "passed" {
		t.Fatalf("the operation that enables the row of the artifact: %+v", op)
	}
	p.active("consumer", "seeder", packedRow)
	for _, c := range []struct {
		what, row, name, plugin string
		rows                    int // of the plugin
	}{
		{"another plugin holds", "consumer", scoped.Name, toyconsumer.ID, 1},
		{"its plugin holds outside its artifact", packedRow, scoped.Name, scoped.ID, 2},
		{"no scope holds", "seeder", "nobody", scoped.ID, 2},
	} {
		before := fibers(p.until("the fibers of "+c.plugin, func(s harness.Snapshot) bool { return len(fibers(s, c.plugin)) == c.rows }), c.plugin)
		op := p.submit(s, s.rows+enable+fmt.Sprintf("- {id: %s, config: {note: \"${secret:%s}\"}}\n", c.row, c.name))
		if op.Status != "rejected" || op.Stage != "admit" || len(op.Applied) != 0 || !strings.Contains(op.Error, "${secret:"+c.name+"}") ||
			!strings.Contains(op.Error, "the row's scope holds no secret of that name") {
			t.Errorf("a secret that %s: %+v; want it rejected at admit with the reference and the reason", c.what, op)
		}
		if after := fibers(p.active(c.row), c.plugin); !slices.Equal(before, after) {
			t.Errorf("a secret that %s: the rows of %s ran as %d and run as %d", c.what, c.plugin, before, after)
		}
	}
	p.reads("packed", scoped.Values{})
	p.reads("seeder", scoped.Values{KV: "theirs", Blob: "theirs", Secret: "theirs"})
	p.stop()
}

// A process that starts on a database that holds the secrets has each row with a reference
// PENDING until the row of secrets registers its resolver. Then the rows are ACTIVE, with no
// operation. The plain row waits for the resolver and nothing else, so only the registration
// can start it.
func TestSecretRefWaitsAtBootAndNeedsNoOtherEvent(t *testing.T) {
	beside(t)
	s := newSecretSite(t)
	const enable = "- {id: " + packedRow + ", enabled: true}\n"
	seed := s.start(enable)
	seed.active(packedRow)
	seed.put("kept")
	seed.stop()
	if err := os.Remove(filepath.Join(s.opts.RefsDir, "kek")); err != nil {
		t.Fatal(err)
	}
	p := s.start(fmt.Sprintf(readerRow, false, scoped.Name) + "- {id: " + plainRow + ", enabled: true, config: {note: \"${secret:value}\"}}\n")
	waits := func(row string) (out []string) {
		p.until("a boot that ended with "+row+" PENDING", func(s harness.Snapshot) bool {
			i := slices.IndexFunc(s.Status.Rows, func(r serve.StatusRow) bool { return r.ID == row && r.State == "PENDING" })
			if i >= 0 {
				out = s.Status.Rows[i].WaitsFor
			}
			return s.Running() && i >= 0
		})
		return out
	}
	const resolver = "the resolver of `secret`"
	if got := waits("reader"); !slices.Contains(got, resolver) {
		t.Errorf("the reader waits for %q; want %s among it", got, resolver)
	}
	if got := waits(plainRow); !slices.Equal(got, []string{resolver}) {
		t.Errorf("the plain row waits for %q; want %s alone", got, resolver)
	}
	s.unlock()
	if s := p.active("reader", "caller", plainRow); s.State.Reload != nil {
		t.Errorf("an operation ran: %+v", s.State.Reload)
	}
	p.reads("reader", scoped.Values{KV: "kept", Blob: "kept", Secret: "kept", Note: "kept"})
	p.stop()
}

// With secrets composed, an optional row whose secret is missing is FAILED with the reason
// once the resolver answers, and the process serves.
func TestMissingSecretFailsAnOptionalRow(t *testing.T) {
	beside(t)
	s := newSecretSite(t)
	p := s.start(fmt.Sprintf(readerRow, false, "nobody"))
	p.active("secrets", "seeder")
	p.until("a FAILED reader", func(s harness.Snapshot) bool { return s.Running() && s.RowState("reader") == "FAILED" })
	refused(t, p.Output(), "nobody", "the row's scope holds no secret of that name")
	p.stop()
}

// The same for a required row stops the boot.
func TestMissingSecretStopsBootForARequiredRow(t *testing.T) {
	beside(t)
	s := newSecretSite(t)
	var more strings.Builder
	more.WriteString(fmt.Sprintf(readerRow, true, "nobody"))
	for _, id := range []string{"tenants", "postgres", "platform", "durable", "kek", "secrets", "kvp", "blobs", "audit-test", "tenants-test", "dispatch"} {
		fmt.Fprintf(&more, "- {id: %s, required: true}\n", id) // what a required reader needs
	}
	p := s.start(more.String())
	p.ends(boot.ExitRequired)
	refused(t, p.Output(), "nobody", "the row's scope holds no secret of that name")
}

// ends waits for the process to end by itself with code.
func (p *refsProc) ends(code int) {
	p.t.Helper()
	select {
	case <-p.Exited():
	case <-time.After(refsBudget):
		p.t.Fatal("the process did not end")
	}
	if p.Code() != code {
		p.t.Errorf("the process ended with %d, want %d", p.Code(), code)
	}
}

// refused holds the output of a process to a line that names a secret and why it was refused.
func refused(t *testing.T, output, name, reason string) {
	t.Helper()
	if !slices.ContainsFunc(strings.Split(output, "\n"), func(l string) bool {
		return strings.Contains(l, "${secret:"+name+"}") && strings.Contains(l, reason)
	}) {
		t.Errorf("no line names ${secret:%s} and %q", name, reason)
	}
}

// In a composition with no row that needs configRefsResolvers a secret reference fails at
// once with the reason: the optional row is FAILED and the process serves, the required one
// stops the boot. No store is needed.
func TestSecretRefWithNoResolverComposed(t *testing.T) {
	beside(t)
	const reason = "no resolver of `secret` is composed"
	t.Run("optional", func(t *testing.T) {
		p := startRefs(t, harness.Options{Context: t.Context(), Patches: []string{harness.PatchFile("refs-unresolved.optional.yml")}})
		p.until("a FAILED row", func(s harness.Snapshot) bool { return s.Running() && s.Status.Ready && s.RowState("fault") == "FAILED" })
		refused(t, p.Output(), "x", reason)
		p.stop()
	})
	t.Run("required", func(t *testing.T) {
		p := startRefs(t, harness.Options{Context: t.Context(), Patches: []string{harness.PatchFile("refs-unresolved.required.yml")}})
		p.ends(boot.ExitRequired)
		refused(t, p.Output(), "x", reason)
	})
}

// A reference of a row that secrets needs would wait for itself, so it fails at once and
// names the cycle, for sql-postgres as for the key of kek. No store is needed: nothing asks
// the database before that.
func TestSecretRefOfSqlPostgresNamesTheCycle(t *testing.T) {
	beside(t)
	const rows = `- insert:
    - {id: tenants, plugin: aiops/tenant-handle, roles: [api]}
    - {id: postgres, plugin: aiops/sql-postgres, roles: [api], required: %t, config: {rolePrefix: t_, dsn: "%s"}}
    - {id: kek, plugin: aiops/kek-local-file, roles: [api], config: {key: "%s"}}
    - {id: secrets, plugin: aiops/secrets, roles: [api]}
`
	const dsn = "postgres://nobody@127.0.0.1:1/none"
	for _, c := range []struct {
		row, name string
		required  bool
		config    string
	}{
		{"postgres", "dsn", false, fmt.Sprintf(rows, false, "${secret:dsn}", kekKey)},
		{"postgres", "dsn", true, fmt.Sprintf(rows, true, "${secret:dsn}", kekKey)},
		{"kek", "key", false, fmt.Sprintf(rows, false, dsn, "${secret:key}")},
	} {
		t.Run(fmt.Sprintf("%s required %t", c.row, c.required), func(t *testing.T) {
			live := filepath.Join(t.TempDir(), "live.yml")
			if err := os.WriteFile(live, []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			p := startRefs(t, harness.Options{Context: t.Context(), Patches: []string{live}})
			if c.required {
				p.ends(boot.ExitRequired)
			} else {
				p.until("a FAILED row", func(s harness.Snapshot) bool { return s.Running() && s.RowState(c.row) == "FAILED" })
			}
			refused(t, p.Output(), c.name, "cycle: secrets needs "+c.row+", which the reference would wait for")
			if !c.required {
				p.stop()
			}
		})
	}
}
