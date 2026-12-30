// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	loaddriver "github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver"
	child "github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// fullShape is the profile of the restart suite and of the exit (ADR-064 decision 34).
const fullShape = "self-host-full-shape"

// agentRuntime are the rows of S8a in aiops-base. The load has no run of an agent.
//
//kernelcheck:allow-var a list that nothing writes
var agentRuntime = []string{"llm-gateway", "llm-provider-openai-compatible", "tools", "agent-runs", "ask-api", "harness-native", "loop-budget", "loop-repeat-guard", "loop-tool-failures", "loop-compaction", "context-pack", "rca-contract", "tool-oncall-who"}

// memoryBlobID is the plugin of memoryBlob, linked into no binary.
const memoryBlobID = "aiops-test/memory-blob"

// memoryBlob is a provider of blob for a case that needs one and no object store: the store
// of the fake, with the scopes of the module table and the reconciler that a purge asks for.
// It returns the module and the signed manifest with it.
func memoryBlob(t *testing.T, signed []byte) (dist.Module, []byte) {
	t.Helper()
	store, fake := blobfake.New()
	p := kernel.Define(kernel.Plugin{ID: memoryBlobID, Inject: []kernel.Dep{kernel.Need(launch.ModuleTableKey)}, Provides: []kernel.AnyKey{blob.Key},
		Apply: func(c *kernel.Context, _ any) error {
			store.Modules(launch.ModuleTableKey.Of(c).Lookup)
			c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(w *kernel.Context) error {
				return durable.Key.Of(w).Declare(w, durable.KindBlob, store.Reconcile)
			})
			return fake.Apply(c, nil)
		}})
	man := manifestOf(t, p, "blob", "launch")
	signed, err := trusted.With(signed, dist.ModulePath+"/test/dist", man, `{"blob": {"version": "0.2", "suite": 1}, "launch": {"version": "0.11"}}`)
	if err != nil {
		t.Fatal(err)
	}
	return dist.Module{Plugin: p, Manifest: man}, bind(t, signed, launch.ModuleTableKey.Name(), p.ID)
}

// startFull boots d on the profile self-host-full-shape as the restart suite does, with the
// role all and the limits of the release, on a database of its own and ports of its own,
// with the patch files and the lines of patch above the profile.
func startFull(t *testing.T, d serve.Distribution, patch string, files ...string) *proc {
	t.Helper()
	db := sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	// blob-s3 dials nothing before a call.
	refs, err := smokeboot.Refs(db.DSN, db.RolePrefix, cmp.Or(os.Getenv("AIOPS_TEST_S3"), "http://id:secret@127.0.0.1:1/bucket"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sql-runtime-dsn", "sql-platform-dsn"} { // see load-driver/internal/run
		refs[key] = append(refs[key], "&pool_min_conns=4&pool_max_conns=4&pool_health_check_period=1s"...)
	}
	p := &proc{t: t, home: t.TempDir(), out: &buf{ready: make(chan struct{})}, errb: &buf{}, sig: make(chan os.Signal, 1), done: make(chan int, 1)}
	// The registry that it starts ends with its test, and its connections are none of the process.
	t.Run("home", func(t *testing.T) { trusted.Write(t, p.home, d.Signed) })
	dir := filepath.Join(p.home, "refs")
	site := []any{db.RolePrefix}
	for range 3 { // the listeners, which keep their addresses over a restart
		site = append(site, child.Address(t))
	}
	refs["site.yml"] = fmt.Appendf(nil, `- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]q}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]q}}
- {id: durable, config: {rolePrefix: %[1]q}}
- {id: http-server, config: {listen: {public: "%[2]s", internal: "%[3]s", edge: "%[4]s"}}}
%[5]s`, append(site, patch)...)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range refs {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--profile", fullShape, "--home", p.home, "--role", "all", "--limits", filepath.Join("..", "..", "dist", "limits.yaml"), "--refs-dir", dir,
		"--patch", filepath.Join(dir, "site.yml")}
	for _, f := range files {
		args = append(args, "--patch", filepath.Join("patches", f+".yml"))
	}
	env := serve.Env{Args: args, Getenv: func(string) string { return "" }, Stdout: p.out, Stderr: p.errb, Signals: p.sig}
	go func() { p.done <- serve.Run(context.Background(), "aiops-test", env, d) }()
	p.ready()
	t.Cleanup(func() {
		if code := p.stop(); code != boot.ExitOK {
			t.Errorf("exit %d", code)
		}
		if t.Failed() {
			t.Logf("stderr:\n%s", p.errb.String())
		}
	})
	return p
}

// The profile boots with the server rule on, on the required set of the release, as the
// test release has it, with no provider outside that set in its closure, and on the test
// binary with the toy rows that its own set asks for. Every row is ACTIVE but the two that a
// swap enables.
func TestSelfHostFullShapeBoots(t *testing.T) {
	if besideOthers(t) {
		return
	}
	input, err := os.ReadFile(filepath.Join("..", "..", "dist", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := boot.ParseDist("dist.yaml", input)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		keys  []string // the required keys, those of the test distribution with none
		files []string
	}{{"the release's required set", release.RequiredKeys, nil}, {"the test binary", nil, []string{"full-shape.toys"}}} {
		t.Run(c.name, func(t *testing.T) {
			d, err := Distribution()
			if err != nil {
				t.Fatal(err)
			}
			if c.keys != nil {
				const own = "\n    keys: [clock, toy.spine, toy.store]\n"
				if strings.Count(string(d.Signed), own) != 1 {
					t.Fatal("the signed manifest has other required keys")
				}
				d.Signed = []byte(strings.Replace(string(d.Signed), own, "\n    keys: ["+strings.Join(c.keys, ", ")+"]\n", 1))
			}
			p := startFull(t, d, "", c.files...)
			want := append(loaddriver.Providers(), "load", "load-driver", "state", "submit", "ledger", "ledger-two")
			var wrong []string
			defer func() {
				if t.Failed() {
					t.Logf("last seen: %s", strings.Join(wrong, "; "))
				}
			}()
			// The rows of the way of a write and of the agents come after those of want.
			poll(t, "every row ACTIVE but the two", func() bool {
				wrong = nil
				for _, r := range p.readStatus().Rows {
					if off := r.ID == "events-poll" || r.ID == "kv-test"; r.State != "ACTIVE" && !off || r.State == "ACTIVE" && off {
						wrong = append(wrong, fmt.Sprintf("the row %s is %s, waiting for %q", r.ID, r.State, r.WaitsFor))
					}
				}
				return len(wrong) == 0 && !slices.ContainsFunc(want, func(id string) bool { return p.rowStatus(id).State != "ACTIVE" })
			})
			if strings.Contains(p.errb.String(), string(boot.RuleRequiredClosure)) {
				t.Error("a provider of the closure is outside the required set")
			}
		})
	}
}

// The restart suite restarts every infrastructure provider: a row that a later change adds
// to the profile is one of them, or is named here as none.
func TestProvidersAreTheRowsOfAiopsBase(t *testing.T) {
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	profile, err := fs.ReadFile(d.Shipped, "profiles/"+fullShape+"/profile.yaml")
	if err != nil || !strings.Contains(string(profile), "\nbundles: [aiops-core, aiops-base, aiops-selfhost, infra-load]\n") {
		t.Errorf("the profile reads %s, %v", profile, err)
	}
	others := []string{"clock", "config-refs", "restart-policy", "reload", "readiness", "plugin-inventory", "plugin-index", "plugin-manager", "operations", "sidecars-static",
		"load", "load-driver", "state", "submit", "ledger", "ledger-two", "events-poll", "kv-test",
		"log-export", "telemetry-otlp", // of S7: neither provides a key of the load, and the exporter is disabled
		"audit-chain", "tenant-directory", // of S4a: no operation of the load appends or asks for a tenant
		"tenant-lifecycle", "tenant-trees", // of S4a too: they make the tenants and their trees, and the load has neither
		"admin-api",                                           // and this one, routes with no store of their own
		"identity", "identity-oidc", "identity-service-token", // of S5: a dispatcher and its verifiers, of the group tenancy and identity (00-decisions.md:279)
		"dialer-guarded", "pii-pseudonym", "approval", "approval-surface-api", "change-hub", "credential-lease", "remediation", "verify-readback", "verify-alert-cleared", "notifications", "notifier-webhook", "notifier-email", // and the policy spine: the load asks for no write and sends no
		"signal-core", "signal-ingest-generic-json", "storm-mode", "correlate", "casefile", "router", "chat", "paging", "content", // of S8b: they wait for alerts and for people, and the load has neither
		"identity-site-operator", // of S6a: a verifier that reads one file of the home (ADR-067 decision 9)
		"update-check",           // of 0.1.1: with no key it registers no job (ADR-069 decision 13)
		// The web interface is disabled: a site names its address and its client (ADR-072).
		"web"}
	c, _, err := boot.Compose(boot.Sources{Profile: fullShape, Bundles: d.Shipped, Home: d.Shipped}, boot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range c.Rows {
		if !slices.Contains(others, r.ID) && !slices.Contains(agentRuntime, r.ID) {
			got = append(got, r.ID)
		}
	}
	want := loaddriver.Providers()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || len(got) != 13 {
		t.Errorf("the infrastructure rows of the profile are %v, and the suite restarts %v", got, want)
	}
}

// restarts runs one command of the load driver in p and returns its report.
func restarts(t *testing.T, p *proc, cmd loaddriver.Command) (baseline restartgate.Resources, cycles []restartgate.Cycle, err error) {
	t.Helper()
	body, err := json.Marshal(cmd)
	if err == nil {
		err = runfile.Write(filepath.Join(p.home, "run"), loaddriver.Control, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	report, size := filepath.Join(p.home, "run", loaddriver.Report), int64(0)
	for end := time.Now().Add(4 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		// The driver counts the open files of this process, so none is opened to find nothing new.
		if st, err := os.Stat(report); err != nil || st.Size() == size {
			continue
		} else {
			size = st.Size()
		}
		data, _ := os.ReadFile(report)
		var lines []loaddriver.Line
		for dec := json.NewDecoder(strings.NewReader(string(data))); ; {
			var l loaddriver.Line
			if dec.Decode(&l) != nil {
				break // the end, or a line that is not whole yet
			}
			lines = append(lines, l)
		}
		if len(lines) == 0 || lines[0].Seq != cmd.Seq || !lines[len(lines)-1].Done {
			continue
		}
		for _, l := range lines {
			for _, note := range l.Notes {
				err = errors.Join(err, errors.New(note))
			}
			if l.Error != "" {
				err = errors.Join(err, errors.New(l.Error))
			}
			if l.Baseline != nil {
				baseline = *l.Baseline
			}
			if l.Cycle != nil {
				cycles = append(cycles, *l.Cycle)
			}
		}
		return baseline, cycles, err
	}
	t.Fatalf("the restarts of %s did not end", cmd.Provider)
	return baseline, nil, nil
}

// The two load rows on the real providers, in the profile of the restart suite: a short run
// for the leader, whose restart leaves the load alone, for http-server, whose operations are
// the requests, for sql-postgres, whose sessions are told apart by its generation, and with an
// object store for blob-s3. The report passes each bound. The rate
// and the times are far below those of decision 40, what a busy machine starts late is not
// counted, and a restart has 13 s in place of 5: the leader reads every schema again after one of
// sql-platform, which took a race-built process 0.5 to 5.7 s beside other work. So this is a test
// of the rows and no evidence on a provider: TestRestart and X5 hold the 5 s.
func TestLoadDriverRestartsOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	if testing.Short() {
		t.Skip("it takes minutes, and infra-suites runs it")
	}
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("memory", func(t *testing.T) {
		keys, d := d.Registry.Keys, d
		blobs, signed := memoryBlob(t, d.Signed)
		if d.Registry, err = dist.Table(dist.Remote(), append(Modules(), blobs)...); err != nil {
			t.Fatal(err)
		}
		d.Registry.Keys, d.Signed = keys, signed
		p := startFull(t, d, "- {id: blob-s3, enabled: false}\n- insert: [{id: memory-blob, plugin: "+memoryBlobID+", roles: [worker]}]\n", "full-shape.toys")
		restartsPass(t, p, nil, "durable", restartgate.HTTPServer, "sql-postgres", "sql-platform")
	})
	if s3 := os.Getenv("AIOPS_TEST_S3"); s3 != "" {
		t.Run("s3", func(t *testing.T) {
			u, err := url.Parse(s3)
			if err != nil {
				t.Fatal("the object test store is no URL")
			}
			port, _ := strconv.Atoi(u.Port())
			restartsPass(t, startFull(t, d, "", "full-shape.toys"), map[int]string{port: "s3"}, "blob-s3")
		})
	}
}

// restartsPass restarts each of the providers once in p and holds the reports to the bounds.
func restartsPass(t *testing.T, p *proc, peers map[int]string, providers ...string) {
	t.Helper()
	poll(t, "an ACTIVE load", func() bool { return p.rowStatus("load").State == "ACTIVE" })
	time.Sleep(5 * time.Second) // the queue library starts its maintenance some seconds after it leads
	for i, provider := range providers {
		cmd := loaddriver.Command{Seq: i + 1, Peers: peers, Config: restartgate.Config{Provider: provider, Cycles: 1, Rate: 20, RecoveryIDs: 20,
			Before: time.Second, After: 15 * time.Second, Hold: 200 * time.Millisecond, OpTimeout: 5 * time.Second, Recovery: 13 * time.Second,
			Complete: 30 * time.Second, Drain: 10 * time.Second}}
		baseline, cycles, err := restarts(t, p, cmd)
		if err != nil {
			t.Errorf("%s: %v", provider, err)
		}
		for i := range cycles {
			cycles[i].Ops.Late, cycles[i].After.Late = 0, 0
		}
		for _, b := range restartgate.Evaluate(cmd.Config, cycles, baseline) {
			t.Logf("%s: bound %d, %s: %t: %s", provider, b.ID, b.Name, b.Pass, b.Observed)
			if !b.Pass {
				t.Errorf("%s: bound %d, %s: %s; want %s", provider, b.ID, b.Name, b.Observed, b.Limit)
			}
		}
	}
}
