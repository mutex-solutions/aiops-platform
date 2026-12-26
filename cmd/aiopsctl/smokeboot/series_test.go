// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// What the workload names, none of which may be read in a series.
const (
	secretName  = "seeded-secret-name"
	kvKey       = "seeded-kv-key"
	blobKey     = "seeded/blob/key"
	eventTopic  = "seeded-topic"
	limitName   = "seeded-limit"
	routePath   = "/seeded/path"
	jobUnique   = "seeded-unique"
	seededError = "seeded error"
	subject     = "seeded-issuer#seeded-subject"
)

// workload is a plugin that uses each provider of aiops-base. The test drives it.
type workload struct {
	db       sql.DB
	jobs     jobs.Jobs
	events   events.Events
	secrets  secrets.Secrets
	kv       kv.KV
	blob     blob.Blob
	limiter  limiter.Limiter
	audit    audit.Audit
	tenants  tenants.Tenants
	authz    tenants.Authz
	signals  signals.Registry
	row      *kernel.Context
	gathered atomic.Pointer[metrics.Metrics]
	refused  atomic.Bool // the subscriber refused one event
	applied  chan struct{}
}

const workloadID = "aiops-test/series"

func (w *workload) plugin() kernel.Plugin {
	return plugin.Define(plugin.Spec[struct{}]{
		ID: workloadID,
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(secrets.Key), kernel.Need(kv.Key),
			kernel.Need(blob.Key), kernel.Need(limiter.Key), kernel.Need(httpdef.Key), kernel.Need(audit.Key), kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(signals.Key),
			kernel.Want(metrics.Key)},
		Durable: durable.Spec{KV: true, Blob: true, Secrets: true,
			Schema:   &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: "CREATE TABLE entries (tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id, id));"}}},
			JobKinds: []durable.JobKind{{Name: "ends", Class: durable.QueueReconcile}, {Name: "fails", Class: durable.QueueReconcile}, {Name: "panics", Class: durable.QueueReconcile}, {Name: "snoozes", Class: durable.QueueReconcile}}},
		Apply: func(c *kernel.Context, _ *struct{}) error {
			w.row, w.db, w.jobs, w.events, w.secrets = c, sql.Key.Of(c), jobs.Key.Of(c), events.Key.Of(c), secrets.Key.Of(c)
			w.kv, w.blob, w.limiter, w.audit = kv.Key.Of(c), blob.Key.Of(c), limiter.Key.Of(c), audit.Key.Of(c)
			w.tenants, w.authz, w.signals = tenants.Key.Of(c), tenants.AuthzKey.Of(c), signals.Key.Of(c)
			c.When([]kernel.Dep{kernel.Need(metrics.Key)}, func(m *kernel.Context) error {
				v := metrics.Key.Of(m)
				w.gathered.Store(&v)
				return nil
			})
			var err error
			for kind, h := range map[string]jobs.Handler{
				"ends":    func(context.Context, jobs.Job) error { return nil },
				"fails":   func(context.Context, jobs.Job) error { return errors.New(seededError) },
				"panics":  func(context.Context, jobs.Job) error { panic(seededError) },
				"snoozes": func(context.Context, jobs.Job) error { return jobs.SnoozeFor(time.Hour) },
			} {
				err = errors.Join(err, w.jobs.Handle(c, kind, h))
			}
			err = errors.Join(err, w.events.Subscribe(c, eventTopic, func(context.Context, events.Event) error {
				if w.refused.CompareAndSwap(false, true) {
					return errors.New(seededError)
				}
				return nil
			}), httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: "GET " + routePath, Permission: tenants.IncidentsView, Handler: nethttp.NotFoundHandler()}))
			if err == nil {
				close(w.applied)
			}
			return err
		},
	})
}

// run calls each provider in the ways that end differently. An error that a case wants is
// one of the definition; any other fails the test.
func (w *workload) run(t *testing.T) {
	t.Helper()
	ctx := tenantsfake.As(t.Context(), "default")
	particular := errors.New(seededError)
	want := func(what string, err, is error) {
		t.Helper()
		if !errors.Is(err, is) {
			t.Errorf("%s = %v; want %v", what, err, is)
		}
	}
	in := func(fn func(sql.Tx) error) error { return w.db.InTx(ctx, fn) }
	want("a transaction that fails", in(func(sql.Tx) error { return particular }), particular)
	func() {
		defer func() { _ = recover() }()
		_ = in(func(sql.Tx) error { panic(particular) })
	}()

	want("Append", w.audit.Append(ctx, audit.Record{Action: "series.ran"}), nil)

	want("PutPlatformUser", w.tenants.PutPlatformUser(ctx, tenants.PlatformUser{Subject: subject, Role: tenants.PlatformAdmin}), nil)
	want("Check of a platform user", w.authz.Check(ctx, subject, tenants.ManagePlatform), nil)
	want("Check of nobody", w.authz.Check(ctx, subject, tenants.ChatAsk), tenants.ErrDenied)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	want("Check that nobody waits for", w.authz.Check(gone, subject, tenants.ChatAsk), context.Canceled)

	want("Set", w.kv.Set(ctx, kvKey, []byte("v"), 0), nil)
	_, _, err := w.kv.Get(ctx, kvKey)
	want("Get", err, nil)
	_, _, err = w.kv.Get(ctx, "")
	want("Get of no key", err, kv.ErrKeyRequired)
	want("SetTx", in(func(tx sql.Tx) error { return w.kv.SetTx(tx, kvKey, []byte("v"), 0) }), nil)
	want("DeleteTx", in(func(tx sql.Tx) error { return w.kv.DeleteTx(tx, kvKey) }), nil)
	want("Delete", w.kv.Delete(ctx, kvKey), nil)
	_, err = w.kv.Sweep(ctx)
	want("Sweep", err, nil)

	_, err = w.secrets.Get(ctx, secretName)
	want("Get of no secret", err, secrets.ErrNotFound)
	want("Put", w.secrets.Put(ctx, secretName, []byte("v")), nil)
	_, err = w.secrets.Get(ctx, secretName)
	want("Get of a secret", err, nil)
	_, err = w.secrets.Get(t.Context(), secretName)
	want("Get of a secret with no tenant", err, secrets.ErrTenantRequired)

	want("Put of an object", w.blob.Put(ctx, blobKey, []byte("v")), nil)
	_, _, err = w.blob.Get(ctx, blobKey)
	want("Get of an object", err, nil)
	_, _, err = w.blob.Get(t.Context(), blobKey)
	want("Get of an object with no tenant", err, blob.ErrTenantRequired)
	want("Delete of an object", w.blob.Delete(ctx, blobKey), nil)

	lease, err := w.limiter.Acquire(w.row, ctx, limiter.Request{Name: limitName, Amount: 1, Limit: 1})
	want("Acquire", err, nil)
	_, err = w.limiter.Acquire(w.row, ctx, limiter.Request{Name: limitName, Amount: 1, Limit: 1})
	want("Acquire past the limit", err, limiter.ErrLimit)
	_, err = w.limiter.Acquire(w.row, ctx, limiter.Request{Name: limitName})
	want("Acquire of nothing", err, limiter.ErrRequest)
	if lease != nil {
		want("Release", lease.Release(ctx, 0), nil)
	}

	for _, kind := range []string{"ends", "fails", "panics", "snoozes"} {
		_, err := w.jobs.Enqueue(ctx, jobs.Job{Kind: kind, Unique: jobUnique, MaxAttempts: 1})
		want("Enqueue of "+kind, err, nil)
	}
	want("EmitTx", in(func(tx sql.Tx) error {
		return w.events.EmitTx(tx, events.Event{Topic: eventTopic, Payload: []byte("v")})
	}), nil)
}

// sends has a sender post an alert, and a payload that is none, to the public listener at the address.
func (w *workload) sends(t *testing.T, at string) {
	t.Helper()
	_, token, err := w.signals.CreateToken(tenantsfake.As(t.Context(), "default"), "seeded sender")
	if err != nil {
		t.Fatal(err)
	}
	bodies := []string{`{"signals": [{"id": "seeded", "startsAt": "2026-01-02T03:04:05Z", "labels": {"service": "seeded", "severity": "warning"}}]}`, `{"signals": 7}`}
	for end := time.Now().Add(30 * time.Second); len(bodies) > 0; {
		req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodPost, "http://"+at+signals.Prefix+"signal-ingest-generic-json", strings.NewReader(bodies[0]))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := nethttp.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		// The row of the sender mounts after signals, and the tenant is made after the boot.
		if (res.StatusCode == nethttp.StatusNotFound || res.StatusCode == nethttp.StatusForbidden) && time.Now().Before(end) {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if bodies = bodies[1:]; res.StatusCode != nethttp.StatusOK {
			t.Errorf("a payload is answered %d, want 200", res.StatusCode)
		}
	}
}

// said is what the process writes.
type said struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *said) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *said) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// linked is the release distribution with one more plugin, as a binary that links it.
func linked(t *testing.T, p kernel.Plugin) (d serve.Distribution) {
	t.Helper()
	var err error
	if _, d.Signed, d.Limits, err = dist.Load(); err != nil {
		t.Fatal(err)
	}
	d.Shipped = dist.Shipped()
	g, err := plugin.Generate(p)
	if err != nil {
		t.Fatal(err)
	}
	var defs []plugingen.Definition
	var ran []string
	for _, name := range []string{"audit", "blob", "durable", "events", "http", "jobs", "kv", "limiter", "metrics", "secrets", "signals", "sql", "tenants"} {
		src, err := os.ReadFile(filepath.Join("..", "..", "..", "sdk", "def", name, "v0", "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		def, err := plugingen.ParseDefinition(dist.ModulePath+"/sdk/def/"+name+"/v0", src)
		if err != nil {
			t.Fatal(err)
		}
		if name != "durable" { // which it does not use
			defs = append(defs, def)
			ran = append(ran, fmt.Sprintf(`%q: {"version": %q}`, name, def.Version))
		}
	}
	if err := plugingen.Requires(&g, defs); err != nil {
		t.Fatal(err)
	}
	man, err := plugingen.Rewrite([]byte("manifestVersion: \"1.0\"\nid: "+p.ID+"\nversion: 0.1.0\ntitle: Series\nlicense: Apache-2.0\n"+
		"publisher: {id: aiops-test}\nstability: experimental\nscope: [process]\nruntimes: [inproc]\n"), g)
	if err != nil {
		t.Fatal(err)
	}
	if d.Signed, err = trusted.With(d.Signed, dist.ModulePath+"/cmd/aiopsctl/smokeboot", man, "{"+strings.Join(ran, ", ")+"}"); err != nil {
		t.Fatal(err)
	}
	if d.Registry, err = dist.Table(dist.Remote(), append(dist.Modules(), dist.Module{Plugin: p, Manifest: man})...); err != nil {
		t.Fatal(err)
	}
	return d
}

// objects is the address of an object store: that of the run, or one that keeps nothing,
// since what a store holds says nothing of a series.
func objects(t *testing.T) string {
	if at := os.Getenv("AIOPS_TEST_S3"); at != "" {
		return at
	}
	s := httptest.NewServer(nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {}))
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	u.User, u.Path = url.UserPassword("id", "key"), "/bucket"
	return u.String()
}

// seriesOf boots the release on aiops-core and aiops-base as they are shipped, on
// the stores of the run, runs the workload and reads the provider of metrics until enough
// holds of what it gathers.
func seriesOf(t *testing.T, enough func([]metrics.Series) error) []metrics.Series {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	db := sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(db.DSN, db.RolePrefix, objects(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, dsn := range files { // the server is shared, and pgx sizes a pool by the CPUs
		if strings.HasSuffix(name, "-dsn") {
			u, err := url.Parse(string(dsn))
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			q.Set("pool_max_conns", "4")
			u.RawQuery = q.Encode()
			files[name] = []byte(u.String())
		}
	}
	w := &workload{applied: make(chan struct{})}
	d, home, refs := linked(t, w.plugin()), t.TempDir(), t.TempDir()
	trusted.Write(t, home, d.Signed)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(refs, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"profiles/series/profile.yaml": "bundles: [aiops-core, aiops-base, series]\n",
		"bundles/series/bundle.yaml":   "- insert:\n    - {id: series, plugin: " + workloadID + ", roles: [worker]}\n",
		"series.patch.yml": fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: audit-chain, config: {sealEvery: 1s}}
`, db.RolePrefix) + smokeboot.AnyPorts,
	} {
		p := filepath.Join(home, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	var log said
	signals, done := make(chan os.Signal, 1), make(chan int, 1)
	go func() {
		done <- serve.Run(context.Background(), "aiops", serve.Env{Getenv: func(string) string { return "" }, Stdout: &log, Stderr: &log, Signals: signals,
			Args: []string{"--profile", "series", "--home", home, "--patch", filepath.Join(home, "series.patch.yml"), "--refs-dir", refs}}, d)
	}()
	ended := false
	defer func() {
		if !ended {
			signals <- syscall.SIGTERM
			if code := <-done; code != boot.ExitOK {
				t.Errorf("exit %d", code)
			}
		}
		if t.Failed() {
			t.Logf("the process:\n%s", log.String())
		}
	}()
	select {
	case <-w.applied:
	case code := <-done:
		ended = true
		t.Fatalf("exited with %d", code)
	case <-time.After(time.Minute):
		t.Fatal("the workload did not mount")
	}
	w.run(t)
	public := regexp.MustCompile(`http listener open.*listener=public.*?(127\.0\.0\.1:\d+)`).FindStringSubmatch(log.String())
	if public == nil {
		t.Fatal("the process names no address of the public listener")
	}
	// A job makes the tenant of the site after the boot, and until then no payload is taken for it.
	for end := time.Now().Add(30 * time.Second); !strings.Contains(log.String(), `msg="a tenant is made"`); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the tenant default is not made")
		}
	}
	w.sends(t, public[1])
	at, client, _ := harness.Internal(t, home)
	res, err := client.Get(at + routePath)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != nethttp.StatusUnauthorized {
		t.Errorf("the route answers %d; want 401", res.StatusCode)
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var got []metrics.Series
		if m := w.gathered.Load(); m != nil {
			if got, err = (*m).Gather(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		err := enough(got)
		if err == nil {
			return got
		}
		if time.Now().After(end) {
			t.Fatalf("%v; the provider of metrics holds:\n%s", err, strings.Join(texts(got), "\n"))
		}
	}
}

// texts writes each series as its labels, the tenant left out, and its name.
func texts(all []metrics.Series) (out []string) {
	for _, s := range all {
		var labels []string
		for _, l := range s.Labels {
			if l.Key != metrics.LabelTenant {
				labels = append(labels, l.Key+"="+l.Value)
			}
		}
		out = append(out, strings.Join(labels, " ")+" "+s.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// wanted are the series of the providers of aiops-base after the workload.
// The attempt that the subscriber refuses is an error of its delivery. As a job it may end as a
// snooze, when the relay brings the job forward while it runs.
var wanted = strings.Split(strings.TrimSpace(`
plugin=aiops/audit-chain outcome=ok aiops_audit_seal_seconds
plugin=aiops/blob-s3 operation=delete outcome=ok aiops_blob_operation_seconds
plugin=aiops/blob-s3 operation=get outcome=error aiops_blob_operation_seconds
plugin=aiops/blob-s3 operation=get outcome=ok aiops_blob_operation_seconds
plugin=aiops/blob-s3 operation=put outcome=ok aiops_blob_operation_seconds
plugin=aiops/casefile aiops_correlate_incident_seconds
plugin=aiops/durable outcome=ok aiops_durable_migration_total
plugin=aiops/events-outbox outcome=error aiops_events_deliver_total
plugin=aiops/events-outbox outcome=ok aiops_events_deliver_total
plugin=aiops/http-server listener=internal code=4xx aiops_http_request_seconds
plugin=aiops/jobs-queue kind=aiops_test__series.ends outcome=ok aiops_jobs_run_seconds
plugin=aiops/jobs-queue kind=aiops_test__series.fails outcome=error aiops_jobs_run_seconds
plugin=aiops/jobs-queue kind=aiops_test__series.panics outcome=error aiops_jobs_run_seconds
plugin=aiops/jobs-queue kind=aiops_test__series.snoozes outcome=snoozed aiops_jobs_run_seconds
plugin=aiops/jobs-queue kind=events_outbox.deliver outcome=ok aiops_jobs_run_seconds
plugin=aiops/kek-local-file operation=key_id outcome=ok aiops_kek_operation_total
plugin=aiops/kek-local-file operation=unwrap outcome=ok aiops_kek_operation_total
plugin=aiops/kek-local-file operation=wrap outcome=ok aiops_kek_operation_total
plugin=aiops/kv-postgres operation=delete outcome=ok aiops_kv_operation_seconds
plugin=aiops/kv-postgres operation=delete_tx outcome=ok aiops_kv_operation_seconds
plugin=aiops/kv-postgres operation=get outcome=error aiops_kv_operation_seconds
plugin=aiops/kv-postgres operation=get outcome=ok aiops_kv_operation_seconds
plugin=aiops/kv-postgres operation=set outcome=ok aiops_kv_operation_seconds
plugin=aiops/kv-postgres operation=set_tx outcome=ok aiops_kv_operation_seconds
plugin=aiops/kv-postgres operation=sweep outcome=ok aiops_kv_operation_seconds
plugin=aiops/limiter outcome=error aiops_limiter_lease_total
plugin=aiops/limiter outcome=granted aiops_limiter_lease_total
plugin=aiops/limiter outcome=refused aiops_limiter_lease_total
plugin=aiops/secrets outcome=error aiops_secrets_read_total
plugin=aiops/secrets outcome=not_found aiops_secrets_read_total
plugin=aiops/secrets outcome=ok aiops_secrets_read_total
plugin=aiops/signal-core row=signal-ingest-generic-json aiops_ingest_ack_seconds
plugin=aiops/signal-core row=signal-ingest-generic-json aiops_ingest_refused_total
plugin=aiops/sql-platform outcome=ok aiops_sql_platform_seconds
plugin=aiops/sql-postgres outcome=error aiops_sql_transaction_seconds
plugin=aiops/plugin-inventory key=http aiops_inventory_key_up
plugin=aiops/plugin-inventory key=sql aiops_inventory_key_up
plugin=aiops/sql-postgres outcome=ok aiops_sql_transaction_seconds
plugin=aiops/tenant-directory outcome=denied aiops_authz_check_total
plugin=aiops/tenant-directory outcome=error aiops_authz_check_total
plugin=aiops/tenant-directory outcome=granted aiops_authz_check_total
plugin=aiops/tenant-lifecycle outcome=ok aiops_tenant_saga_total
plugin=aiops/tenant-trees outcome=ok aiops_tenant_trees_pass_total
`), "\n")

// lacks returns what of wanted is not there, or nil.
func lacks(got []metrics.Series) error {
	have := texts(got)
	if missing := slices.DeleteFunc(slices.Clone(wanted), func(s string) bool { return slices.Contains(have, s) }); len(missing) > 0 {
		return fmt.Errorf("there is no series\n%s", strings.Join(missing, "\n"))
	}
	return nil
}

// silent are the plugins of aiops-base that the workload finds no series of: tenant-handle makes values;
// http-server counts the requests of identity, its verifiers, admin-api and approval-surface-api; and
// whoever dials counts the calls through dialer-guarded. approval and remediation have one each, of a
// ticket that ends and of a write, which their own tests hold, since the release has no executor.
// The other rows of the policy spine have none, and storm-mode and correlate of S8b have none. router measures the
// first notice of an incident, and the workload has no target for one.
// signal-core counts the payloads of the rows of senders, paging the pages and chat the envelopes, of which
// the workload has none. An alert of it opens an incident, whose run fails once it asks for a model: whether the rows
// of the agent runtime have counted that by then is not certain.
var silent = []string{"aiops/tenant-handle", "aiops/identity", "aiops/identity-service-token", "aiops/admin-api", "aiops/approval-surface-api", "aiops/dialer-guarded",
	"aiops/approval", "aiops/remediation", "aiops/pii-pseudonym", "aiops/change-hub", "aiops/credential-lease", "aiops/verify-readback", "aiops/verify-alert-cleared", "aiops/notifications", "aiops/notifier-webhook", "aiops/storm-mode",
	"aiops/signal-ingest-generic-json", "aiops/correlate", "aiops/router", "aiops/chat", "aiops/paging", "aiops/content",
	"aiops/llm-gateway", "aiops/tools", "aiops/tool-oncall-who", "aiops/agent-runs", "aiops/ask-api", "aiops/harness-native", "aiops/loop-budget", "aiops/loop-repeat-guard",
	"aiops/loop-tool-failures", "aiops/loop-compaction", "aiops/context-pack", "aiops/rca-contract"}

// Each provider of aiops-base records its own series, under its own plugin id, in the boot of
// the release (ADR-064 decision 18).
func TestProvidersRecordTheirSeriesOnDSN(t *testing.T) {
	if smokeboot.InOwnProcess(t) {
		return
	}
	bundle, err := fs.ReadFile(dist.Shipped(), "bundles/aiops-base/bundle.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range regexp.MustCompile(`(?m)^ +plugin: (\S+)\n(?: +roles: .*\n)?( +enabled: false\n)?`).FindAllStringSubmatch(string(bundle), -1) {
		if slices.Contains(silent, row[1]) || row[2] != "" {
			continue // or the release boots with the row disabled
		}
		if !slices.ContainsFunc(wanted, func(s string) bool { return strings.HasPrefix(s, "plugin="+row[1]+" ") }) {
			t.Errorf("no series of %s is wanted here", row[1])
		}
	}
	seriesOf(t, lacks)
}

// A series is for good and for every reader of the store that holds it, so none names what a
// plugin stores or asks for: no secret, key, topic, path or text of an error.
func TestSeriesHoldNoIdentifier(t *testing.T) {
	if smokeboot.InOwnProcess(t) {
		return
	}
	labels := []string{metrics.LabelPlugin, metrics.LabelTenant, "code", "kind", "listener", "operation", "outcome",
		"state", // of an investigation, one of the states of incidents.RunState
		"key",   // of aiops_inventory_key_up: the names of definitions that aiops-base lists
		"row"}   // the names of the rows of senders
	for _, s := range seriesOf(t, lacks) {
		for _, l := range s.Labels {
			if !slices.Contains(labels, l.Key) {
				t.Errorf("%s has the label %s, whose values this case does not know", s.Name, l.Key)
			}
			for _, id := range []string{secretName, kvKey, blobKey, eventTopic, limitName, routePath, jobUnique, seededError, subject, "seeded"} {
				if strings.Contains(l.Value, id) {
					t.Errorf("%s names %q in the label %s", s.Name, l.Value, l.Key)
				}
			}
		}
	}
}
