// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"text/template"
	"time"

	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

func repo() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

func TestMain(m *testing.M) {
	code := m.Run()
	if released.dir != "" {
		_ = os.RemoveAll(released.dir)
	}
	if theBuilt.dir != "" {
		_ = os.RemoveAll(filepath.Dir(theBuilt.dir))
	}
	os.Exit(code)
}

// TestLegA is leg A on each profile that it has to pass on: the script over the shipped rows as they are,
// with the model of the recordings and the stand-ins of this file.
func TestLegA(t *testing.T) {
	for _, profile := range []string{"self-host-full", "dev"} {
		t.Run(profile, func(t *testing.T) {
			t.Parallel() // each waits five minutes for its first signing key
			m, err := Read(filepath.Join("providers", "default.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			r := newReplay(t, m, profile)
			legA(&leg{T: t, estate: r, m: m, where: profile, strict: true})
			if profile == "dev" {
				t.Run("the script of the live part", func(t *testing.T) { liveOn(t, r, r.clusterID) })
			}
		})
	}
}

// released holds the two commands of the release, built once and as a release is: the leg measures.
var released struct {
	sync.Once
	dir string
	err error
}

func command(t testing.TB, name string) string {
	t.Helper()
	released.Do(func() {
		if released.dir, released.err = os.MkdirTemp("", "aiops-release-"); released.err != nil {
			return
		}
		const at = "github.com/mutex-solutions/aiops-platform/cmd/"
		if out, err := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", released.dir + "/", at + "aiops", at + "aiopsctl"})...).CombinedOutput(); err != nil {
			released.err = fmt.Errorf("go build of the release: %w\n%s", err, out)
		}
	})
	if released.err != nil {
		t.Fatal(released.err)
	}
	return filepath.Join(released.dir, name)
}

// pinned is a program that the Makefile fetches by its SHA-256 and names in variable.
func pinned(t testing.TB, variable string) string {
	t.Helper()
	p := os.Getenv(variable)
	if p == "" {
		t.Skipf("%s is unset: make leg-a sets it to the pinned program", variable)
	}
	return p
}

// scenario is scenario.yaml of the recordings.
type scenario struct {
	Workload struct {
		Labels      map[string]string `yaml:"labels"`
		First, Then []string
		Change      string            `yaml:"change"`
		Objects     map[string]string `yaml:"objects"`
	} `yaml:"workload"`
	Host struct {
		Criticality string `yaml:"criticality"`
		First, Then []string
	} `yaml:"host"`
	Logs []struct {
		With   []string          `yaml:"with"`
		Labels map[string]string `yaml:"labels"`
		Lines  []struct{ At, Text string }
	} `yaml:"logs"`
}

// replay is a site of the release on one host with no container runtime, as the compose file of its
// profile has it: the state that its prepare.sh writes, the layer of that file and the layer of the provider
// map, over PostgreSQL and an S3 store, behind the pinned gateway. What the names of the compose file stand for
// is on the loopback address.
type replay struct {
	testing.TB
	m       *ProviderMap
	play    scenario
	profile string
	began   time.Time // the origin of every time of the recordings

	signed            []byte // the manifest of the distribution
	p                 *harness.Proc
	db                *sqlfake.Bundle
	people            *harness.Operators
	state             string // the directory of prepare.sh
	api               string // the public listener
	edge              string // the gateway, as an agent reaches it
	client            *http.Client
	stores            *stores
	cluster           *kubetest.Server
	chart             *chartAPI
	model             *agentsite.Model
	inbox             *inbox
	chat              *workspace // where the map binds a chat surface
	pager             *engine    // where it binds an on-call provider
	graphs            *graphs
	reader            *pgx.Conn // the login of the dashboards, at readerDSN
	readerDSN         string
	hostID, clusterID string // of the agents

	posts []post    // what the alert router sent
	since time.Time // when what is broken now broke
}

// post is one delivery of alerts, with the time that its answer came.
type post struct {
	on    string
	acked time.Time
	took  time.Duration
}

// port is a free one. The system may give it away before it is used, which fails the boot.
func port(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

func (r *replay) check(errs ...error) {
	r.Helper()
	if err := errors.Join(errs...); err != nil {
		r.Fatal(err)
	}
}

// addresses are what a template of the provider map may name.
type addresses struct {
	*replay
	Issuer, Model, Cluster, Authority, Inbox, Dashboards string
	Kubeconfig, Reader, LeaseIssuer, DashboardToken      string
	Far                                                  map[string]string // of the optional providers
}

// Subject is the name that the issuer gives the person.
func (a addresses) Subject(name string) string { return a.people.Subject("default", name) }

// fill fills a template of the map or of the recordings.
func (r *replay) fill(text string, with any) string {
	r.Helper()
	t, err := template.New("").Option("missingkey=error").Funcs(template.FuncMap{
		"json": func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err },
		"ago": func(d string) (string, error) {
			ago, err := time.ParseDuration(d)
			return r.began.Add(-ago).UTC().Format(time.RFC3339), err
		},
	}).Parse(text)
	r.check(err)
	var out strings.Builder
	r.check(t.Execute(&out, with))
	return out.String()
}

func newReplay(t *testing.T, m *ProviderMap, profile string) *replay {
	t.Helper()
	if testing.Short() {
		t.Skip(harness.SkipMessage)
	}
	proxy := pinned(t, "AIOPS_GATEWAY_BIN")
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: the leg runs on the real stores of the kernel")
	}
	dir, err := os.MkdirTemp("", "aiops-leg-a-") // t.TempDir may hold a sign that prepare.sh refuses
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	r := &replay{TB: t, m: m, profile: profile, began: time.Now(), db: sqlfake.New(t), people: harness.NewOperators(t), state: filepath.Join(dir, "state"),
		cluster: kubetest.New(t), chart: newChartAPI(t), model: agentsite.NewModel(t), inbox: newInbox(t), graphs: newGraphs(t)}
	r.stores = newStores(t, r.lines)
	if m.Rows[Chat] != "" {
		r.chat = newWorkspace(r)
	}
	if m.Rows[OnCall] != "" {
		r.pager = newEngine(r)
	}
	b, err := os.ReadFile(filepath.Join(m.At(m.Recordings), "scenario.yaml"))
	r.check(err, yaml.Unmarshal(b, &r.play))
	for path, text := range r.play.Workload.Objects {
		r.cluster.Add(path, text)
	}
	r.recorded()

	// The state directory is that of prepare.sh. The logins of the database are of this run, and the kernel
	// has a certificate for the loopback address, where that of the script names the service.
	public, internal, api, edge := port(t), port(t), port(t), port(t)
	r.api, r.edge = "http://127.0.0.1:"+api, "https://127.0.0.1:"+public
	home, bootstrap := filepath.Join(dir, "home"), filepath.Join(dir, "bootstrap.sql")
	r.check(smokeboot.ApplyBootstrap(t.Context(), r.db.DSN, r.db.RolePrefix), os.Mkdir(home, 0o700), os.WriteFile(bootstrap, nil, 0o600))
	compose := filepath.Join(repo(), "deploy", "compose")
	script, args := filepath.Join(compose, "prepare.sh"), []string{"--home", home, "--state", r.state, "--bootstrap", bootstrap,
		"--image", "registry.invalid/aiops@sha256:" + strings.Repeat("0", 64), "--edge-host", "127.0.0.1"}
	if profile != "dev" {
		script, args = filepath.Join(compose, profile, "prepare.sh"), append(args, "--platform-health", "https://pager.example.org/dead-kernel")
	}
	prepare := exec.CommandContext(t.Context(), "sh", append([]string{script}, args...)...)
	prepare.Env = append(os.Environ(), "AIOPS_EDGE_PORT="+public)
	if out, err := prepare.CombinedOutput(); err != nil {
		t.Fatalf("prepare.sh: %v\n%s", err, out)
	}
	files, err := smokeboot.Refs(r.db.DSN, r.db.RolePrefix, s3)
	r.check(err)
	authority := conformance.NewAuthority(t)
	pair := authority.Issue(t, "127.0.0.1", 24*time.Hour)
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	r.check(err)
	files["edge-cert"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	files["edge-key"] = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
	refs := filepath.Join(r.state, "refs")
	for _, name := range []string{"metrics-query-url", "logs-query-url", "traces-query-url"} {
		text, err := os.ReadFile(filepath.Join(refs, name))
		r.check(err)
		files[name] = []byte(strings.Replace(string(text), "https://gateway:8443", r.edge, 1))
	}
	for name, data := range files {
		r.check(os.WriteFile(filepath.Join(refs, name), data, 0o600))
	}
	r.check(os.WriteFile(filepath.Join(r.state, "tls", "edge-ca.pem"), authority.PEM(), 0o600))
	ca, err := os.ReadFile(filepath.Join(r.state, "tls", "ca.pem"))
	r.check(err)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	t.Cleanup(transport.CloseIdleConnections)
	r.client = &http.Client{Transport: transport, Timeout: 30 * time.Second}

	_, r.signed, _, err = dist.Load()
	r.check(err)
	layer := filepath.Join(dir, "aiops.patch.yml")
	r.check(os.WriteFile(layer, []byte(r.layer(api, edge, public, internal)), 0o600))
	r.p, err = harness.Start(t, command(t, "aiops"), harness.Options{Profile: profile, Signed: r.signed, Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: refs, Patches: []string{layer},
		Install: func(home string) error { // the commands of a site that has aiops-stack
			err := write(filepath.Join(home, "profiles", "cli", "profile.yaml"), "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n")
			if len(m.Bundles) > 0 { // the operator's own copy of the profile, with the optional bundles behind the shipped ones
				b, berr := fs.ReadFile(dist.Shipped(), "profiles/"+profile+"/profile.yaml")
				var p struct{ Bundles []string }
				berr = errors.Join(berr, yaml.Unmarshal(b, &p))
				err = errors.Join(err, berr, write(filepath.Join(home, "profiles", profile, "profile.yaml"), "bundles: ["+strings.Join(append(p.Bundles, m.Bundles...), ", ")+"]\n"))
			}
			return err
		}})
	r.check(err)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the kernel:\n%s", tail(r.p.Output(), 60000))
		}
		r.p.Release()
	})
	// The kernel renders the first files of the gateway, which a container is started again for until then.
	first := filepath.Join(r.state, "gateway", "bootstrap.json")
	r.until("the first files of the gateway", time.Minute, func() bool { _, err := os.Stat(first); return err == nil })
	r.runs("the gateway", proc.Command(context.Background(), proxy, "-c", first, "--drain-strategy", "immediate", "--reject-unknown-dynamic-fields", "--concurrency", "2", "--disable-hot-restart", "--log-level", "warning"))
	r.settles()
	return r
}

func write(path, text string) error {
	return errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600))
}

func tail(s string, n int) string {
	if len(s) > n {
		return "...\n" + s[len(s)-n:]
	}
	return s
}

// layer is the layer of the compose file with the addresses of this host in place of its names, the logins of
// this run, and what the provider map says.
func (r *replay) layer(api, edge, public, internal string) string {
	r.Helper()
	b, err := os.ReadFile(filepath.Join(r.state, "patch", "aiops.patch.yml"))
	r.check(err)
	upstreams := map[string]string{"kernel-edge": "127.0.0.1:" + edge}
	for name, srv := range r.stores.srv {
		upstreams[name] = strings.TrimPrefix(srv.URL, "http://")
	}
	renderer, err := json.Marshal(map[string]any{"ca": "${file:gateway-ca}", "dir": filepath.Join(r.state, "gateway"), "admin": 0,
		"listen":   map[string]any{"public": "127.0.0.1:" + public, "internal": "127.0.0.1:" + internal},
		"tls":      map[string]any{"cert": r.state + "/tls/cert.pem", "key": r.state + "/tls/key.pem", "edgeAuthority": r.state + "/tls/edge-ca.pem"},
		"replicas": []string{"127.0.0.1:" + internal}, "upstreams": upstreams})
	r.check(err)
	text := string(b)
	for old, now := range map[string]string{
		"0.0.0.0:8080": "127.0.0.1:" + api, "kernel-admin:8081": "127.0.0.1:0", "0.0.0.0:8082": "127.0.0.1:" + edge,
		"https://gateway:8444": "https://127.0.0.1:" + internal,
		`{id: gateway-renderer, config: {ca: "${file:gateway-ca}"}}`: "{id: gateway-renderer, config: " + string(renderer) + "}",
	} {
		if strings.Count(text, old) != 1 {
			r.Fatalf("the layer of the compose file has %d times %q, want one", strings.Count(text, old), old)
		}
		text = strings.Replace(text, old, now, 1)
	}
	text = strings.Replace(text, "http://alert-path:8080", r.api, 1) // which passes the way of the ingest on, and self-host-full alone has it
	text += fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
`, r.db.RolePrefix)
	return text + r.fill(r.m.Layer, r.at())
}

func (r *replay) at() addresses {
	a := addresses{replay: r, Issuer: strings.TrimSuffix(r.people.Subject("default", ""), "#"), Model: r.model.URL, Cluster: r.cluster.URL, Authority: r.cluster.Authority(),
		Inbox: r.inbox.URL, Dashboards: r.graphs.URL, Reader: r.cluster.Token(kubetest.Reader), LeaseIssuer: r.cluster.Token(kubetest.Issuer), DashboardToken: dashboardToken}
	if r.chat != nil {
		a.Far = r.chat.far()
	}
	if r.pager != nil {
		a.Far = r.pager.far()
	}
	a.Kubeconfig = fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: prod\ncontexts: [{name: prod, context: {cluster: prod, user: reader}}]\nclusters: [{name: prod, cluster: {server: %q, certificate-authority-data: %s}}]\nusers: [{name: reader, user: {token: %s}}]\n",
		a.Cluster, base64.StdEncoding.EncodeToString([]byte(a.Authority)), a.Reader)
	return a
}

// until waits for ok, and gives up when the kernel has ended.
func (r *replay) until(what string, bound time.Duration, ok func() bool) {
	r.Helper()
	for end := time.Now().Add(bound); !ok(); time.Sleep(100 * time.Millisecond) {
		select {
		case <-r.p.Exited():
			r.Fatalf("%s: the kernel ended with %d", what, r.p.Code())
		default:
		}
		if time.Now().After(end) {
			var waits []string
			for _, row := range r.p.Snap().Status.Rows {
				if row.State != "ACTIVE" {
					waits = append(waits, fmt.Sprintf("%s is %s and waits for %q", row.ID, row.State, row.WaitsFor))
				}
			}
			r.Fatalf("not in %s: %s\n%s", bound, what, strings.Join(waits, "\n"))
		}
	}
}

// runs starts a program that ends with the test, and fails the test where it ends before that.
func (r *replay) runs(name string, cmd *exec.Cmd) {
	r.Helper()
	log, err := os.CreateTemp(filepath.Dir(r.state), "log-")
	r.check(err)
	cmd.Stdout, cmd.Stderr = log, log
	child, err := proc.Start(cmd) // which dies with this process
	r.check(err)
	r.Cleanup(func() {
		select {
		case <-child.Done():
			r.Errorf("%s ended with %s", name, cmd.ProcessState)
		default:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-child.Done():
			case <-time.After(20 * time.Second):
				child.Kill()
				<-child.Done()
			}
		}
		if b, _ := os.ReadFile(log.Name()); r.Failed() {
			r.Logf("the log of %s:\n%s", name, tail(string(b), 20000))
		}
	})
}

// firstTenant bounds the wait for the tenant default: the first signing key signs five minutes after the
// gateway serves it.
const firstTenant = 20 * time.Minute

// settles waits until every row of the profile is ACTIVE and the tenant is there, and puts the secrets of the
// provider map as the administrator.
func (r *replay) settles() {
	r.Helper()
	// A row of an optional bundle waits for its secrets, which the tenant has once it is there.
	active := func(but []string) func() bool {
		return func() bool {
			s := r.p.Snap()
			if !s.Running() || !s.Status.Ready || len(s.Status.Rows) < 40 {
				return false
			}
			for _, row := range s.Status.Rows {
				if row.State != "ACTIVE" && !slices.Contains(but, row.ID) {
					return false
				}
			}
			return true
		}
	}
	optional := r.optional()
	r.until("every row is ACTIVE", 2*time.Minute, active(optional))
	r.until("the tenant default", firstTenant, func() bool {
		got, err := smokeboot.Column(r.Context(), r.db, "SELECT status FROM tenant_directory.tenant WHERE tenant_id = 'default'")
		return err == nil && slices.Equal(got, []string{"active"})
	})
	r.Logf("the tenant default is there %s after the start of the kernel", time.Since(r.began).Round(time.Second))
	for _, s := range r.m.Secrets {
		value := r.fill(s.Value, r.at())
		if s.Token != "" {
			var err error
			if value, err = r.run(admin, r.api, "service-token", "create", "--name", strings.ReplaceAll(s.Token, ":", "-"), "--scope", s.Token); err != nil {
				r.Fatal(err)
			}
		}
		route := "PUT /v1/admin/secrets/" + strings.ReplaceAll(s.Scope, "/", "%2F") + "/" + s.Name
		if code, text := r.people.At(r.p, "default", admin).Ask(route, strings.TrimSpace(value)); code != http.StatusNoContent {
			r.Fatalf("%s = %d %s", route, code, text)
		}
	}
	if len(optional) > 0 {
		// A row whose secret is not there at the start gives up after some seconds, and no secret that comes
		// later has it try again, so the operator starts the kernel again once he has put them.
		if code := r.p.Stop(30 * time.Second); code != 0 {
			r.Fatalf("the kernel ends with %d", code)
		}
		again, err := r.p.Again(r.Context())
		r.check(err)
		r.p = again
		r.until("every row of the optional bundles is ACTIVE", 2*time.Minute, active(nil))
	}
	login, err := r.db.BootstrapRole(driver.PrincipalReaderLogin)
	r.check(err)
	at, err := url.Parse(r.db.DSN)
	r.check(err)
	at.User = url.User(login)
	r.readerDSN = at.String()
	r.reader, err = pgx.Connect(r.Context(), r.readerDSN)
	r.check(err)
	r.Cleanup(func() { _ = r.reader.Close(context.Background()) })
}

// run runs aiopsctl of the release on the home of the site as the person. With no address it calls the
// internal listener, which the home names.
func (r *replay) run(who, url string, args ...string) (string, error) {
	cmd := exec.CommandContext(r.Context(), command(r.TB, "aiopsctl"), args...)
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+r.p.Home, "AIOPS_API_TOKEN="+r.people.Token("default", who))
	if url != "" {
		cmd.Env = append(cmd.Env, "AIOPS_API_URL="+url)
	}
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("aiopsctl %s: %w: %s", strings.Join(args, " "), err, said.String())
	}
	return out.String(), nil
}

func (r *replay) ctl(_ *testing.T, who string, args ...string) (string, error) {
	return r.run(who, r.api, args...)
}

func (r *replay) ask(_ *testing.T, who, route, body string) (int, string) {
	r.Helper()
	return r.people.At(r.p, "default", who).Ask(route, body)
}

func (r *replay) within(d time.Duration) time.Duration { return d }

func (r *replay) broken(what string) string {
	if what == host {
		return "host:agent/" + r.hostID
	}
	l := r.play.Workload.Labels
	ref, err := entity.New(entity.Workload, l["cluster"], l["namespace"], l["workload_kind"], l["workload"])
	r.check(err)
	return ref.String()
}

// deploys has the pipeline tell of its deployment, and waits until the ledger has it.
func (r *replay) deploys(t *testing.T) {
	t.Helper()
	token := r.sender(t, "pipeline")
	r.delivers(t, r.m.Rows[Deployments], token, []byte(r.fill(r.play.Workload.Change, nil)))
	r.until("the deployment is in the ledger", time.Minute, func() bool {
		rows, _ := r.shows(t, "SELECT id FROM change_hub.change_view WHERE source <> 'platform'")
		return len(rows) == 1
	})
}

// sender makes the token of a sender on the host of the site.
func (r *replay) sender(t *testing.T, name string) string {
	t.Helper()
	out, err := r.run(admin, "", "ingest-token", "create", "--name", name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// delivers sends a payload to the route of a row, and returns how long the answer took.
func (r *replay) delivers(t *testing.T, row, token string, body []byte) time.Duration {
	t.Helper()
	q, err := http.NewRequestWithContext(t.Context(), http.MethodPost, r.api+"/v1/ingest/"+row, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	q.Header.Set("Authorization", "Bearer "+token)
	began := time.Now()
	res, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	said, _ := io.ReadAll(res.Body)
	took := time.Since(began)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("a payload for %s is answered %d %s", row, res.StatusCode, said)
	}
	return took
}

// router is the receiver of the platform in the configuration that stack-provisioning gave the alert router of
// the tenant. A profile that gives none leaves it to the operator, who makes a token.
func (r *replay) router(t *testing.T) (token string, most int) {
	t.Helper()
	text := r.stores.router()
	if text == "" {
		if r.profile != "dev" {
			t.Fatal("the alert router of the tenant has no configuration")
		}
		return r.sender(t, "alert-router"), 0
	}
	var cfg struct {
		Route     struct{ Receiver string }
		Receivers []struct {
			Name  string
			Hooks []struct {
				URL  string
				Most int `yaml:"max_alerts"`
				HTTP struct {
					Authorization struct{ Credentials string }
				} `yaml:"http_config"`
			} `yaml:"webhook_configs"`
		}
	}
	if err := yaml.Unmarshal([]byte(text), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, x := range cfg.Receivers {
		if x.Name == cfg.Route.Receiver && len(x.Hooks) == 1 {
			if want := r.api + "/v1/ingest/" + r.m.Rows[Alerts]; x.Hooks[0].URL != want {
				t.Errorf("the alert router posts to %s, want %s", x.Hooks[0].URL, want)
			}
			return x.Hooks[0].HTTP.Authorization.Credentials, x.Hooks[0].Most
		}
	}
	t.Fatalf("the alert router has no receiver of the platform:\n%s", text)
	return "", 0
}

// rule is an alerting rule of a rule file of the release.
type rule struct {
	Alert               string
	Labels, Annotations map[string]string
}

// rules are those of the release by rule_id.
func rules(t *testing.T) map[string]rule {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(repo(), "dist", "bundles", "aiops-stack", "rules", "*.yaml"))
	out := map[string]rule{}
	for _, f := range files {
		var doc struct{ Groups []struct{ Rules []rule } }
		b, err := os.ReadFile(f)
		if err := errors.Join(err, yaml.Unmarshal(b, &doc)); err != nil {
			t.Fatal(err)
		}
		for _, g := range doc.Groups {
			for _, x := range g.Rules {
				out[x.Labels["rule_id"]] = x
			}
		}
	}
	return out
}

// fires is an alert as the ruler makes it of a rule of the release for the labels of its series. A query in an
// annotation finds nothing, since no series stand behind it.
func fires(t *testing.T, id string, series map[string]string, since time.Time) map[string]any {
	t.Helper()
	x, ok := rules(t)[id]
	if !ok {
		t.Fatalf("the release has no rule %s", id)
	}
	labels, annotations := map[string]string{"alertname": x.Alert}, map[string]string{}
	for _, of := range []map[string]string{series, x.Labels} {
		for k, v := range of {
			labels[k] = v
		}
	}
	for k, v := range x.Annotations {
		tmpl, err := template.New(k).Funcs(template.FuncMap{"query": func(string) []any { return nil }, "first": func([]any) any { return nil }, "label": func(string, any) string { return "" },
			"humanizePercentage": func(v float64) string { return fmt.Sprintf("%.4g%%", 100*v) }}).
			Parse("{{$labels := .Labels}}{{$value := .Value}}" + v)
		if err != nil {
			t.Fatalf("the annotation %s of %s: %v", k, id, err)
		}
		var b strings.Builder
		if err := tmpl.Execute(&b, map[string]any{"Labels": series, "Value": 0.1}); err != nil {
			t.Fatalf("the annotation %s of %s: %v", k, id, err)
		}
		annotations[k] = b.String()
	}
	return map[string]any{"status": "firing", "labels": labels, "annotations": annotations, "startsAt": since.UTC().Format(time.RFC3339Nano), "endsAt": "0001-01-01T00:00:00Z",
		"fingerprint": id, "generatorURL": "http://ruler.example/" + id}
}

// TestEachRuleFires: the stand-in for the ruler makes an alert of each rule of the release.
func TestEachRuleFires(t *testing.T) {
	all := rules(t)
	for id := range all {
		if a := fires(t, id, map[string]string{"cluster": "prod"}, time.Now()); a["annotations"].(map[string]string)["summary"] == "" {
			t.Errorf("the alert of %s has no summary: %v", id, a)
		}
	}
	if len(all) < 10 {
		t.Errorf("the release has %d rules", len(all))
	}
}

// tells has the alert router post the alerts of a group, and keeps how long that took.
func (r *replay) tells(t *testing.T, what, status string, alerts []map[string]any) {
	t.Helper()
	token, most := r.router(t)
	cut := 0
	if most > 0 && len(alerts) > most {
		alerts, cut = alerts[:most], len(alerts)-most
	}
	body, err := json.Marshal(map[string]any{"version": "4", "groupKey": "{}:{" + what + "}", "truncatedAlerts": cut, "status": status, "receiver": "aiops", "alerts": alerts})
	if err != nil {
		t.Fatal(err)
	}
	took := r.delivers(t, r.m.Rows[Alerts], token, body)
	r.posts = append(r.posts, post{r.broken(what), time.Now(), took})
}

// burst is what fires on what breaks, in two groups.
func (r *replay) burst(t *testing.T, what string) (first, then []map[string]any) {
	t.Helper()
	series, a, b := r.play.Workload.Labels, r.play.Workload.First, r.play.Workload.Then
	if what == host {
		series, a, b = map[string]string{"fleet_collector_id": r.hostID}, r.play.Host.First, r.play.Host.Then
	}
	for _, id := range a {
		first = append(first, fires(t, id, series, r.since))
	}
	for _, id := range b {
		then = append(then, fires(t, id, series, r.since))
	}
	return first, then
}

// breaks has the rules fire on what breaks: a group that opens the incident, the rest of the burst, and that
// group once more, as the alert router sends it again.
func (r *replay) breaks(t *testing.T, what string) {
	t.Helper()
	if what == host {
		r.declares(t, r.broken(host), r.play.Host.Criticality)
	}
	r.since = time.Now()
	first, then := r.burst(t, what)
	r.tells(t, what, "firing", first)
	r.tells(t, what, "firing", then)
	r.tells(t, what, "firing", then)
	x, on := &leg{T: t, estate: r}, r.broken(what)
	r.until("the whole burst is in one incident", time.Minute, func() bool {
		all := x.on(t, on)
		return len(all) == 1 && all[0].Total == len(first)+len(then)
	})
}

// measured pairs the two groups of the burst with the lines by which their alerts came into the incident.
func (r *replay) measured(t *testing.T, incident string) map[string][]time.Duration {
	t.Helper()
	x := &leg{T: t, estate: r}
	var lines []time.Time
	for _, e := range x.timeline(t, incident) {
		if e.Kind == incidents.TopicOpened || e.Kind == incidents.TopicJoined {
			lines = append(lines, e.At)
		}
	}
	out, on := map[string][]time.Duration{}, x.incident(t, incident).Key.String()
	posts := slices.DeleteFunc(slices.Clone(r.posts), func(p post) bool { return p.on != on })
	for _, p := range posts {
		out["webhook ack"] = append(out["webhook ack"], p.took)
	}
	if len(lines) < 2 || len(posts) < 2 {
		t.Fatalf("%d groups came into the incident by %d lines", len(posts), len(lines))
	}
	// The line may be there before the answer of the request is.
	out["ack to incident"] = []time.Duration{max(lines[0].Sub(posts[0].acked), 0), max(lines[len(lines)-1].Sub(posts[1].acked), 0)}
	return out
}

// declares says how much the entity matters, in the map of the tenant.
func (r *replay) declares(t *testing.T, on, word string) {
	t.Helper()
	shown, err := r.run(admin, "", "label-map", "show", "--kind", "criticality")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal([]byte(shown), &m); err != nil {
		t.Fatal(err)
	}
	m["words"] = map[string]string{on: word}
	b, err := yaml.Marshal(m)
	file := filepath.Join(t.TempDir(), "criticality.yaml")
	if err := errors.Join(err, os.WriteFile(file, b, 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(admin, "", "label-map", "apply", "-f", file); err != nil {
		t.Fatal(err)
	}
}

// heals has the same alerts end.
func (r *replay) heals(t *testing.T, what string) {
	t.Helper()
	first, then := r.burst(t, what)
	all := slices.Concat(first, then)
	for _, a := range all {
		a["status"], a["endsAt"] = "resolved", time.Now().UTC().Format(time.RFC3339Nano)
	}
	r.tells(t, what, "resolved", all)
}

func (r *replay) told(_ *testing.T, incident string) ([]notice, bool) {
	return r.inbox.of(incident), true
}
func (r *replay) marked(_ *testing.T, incident string) ([]string, bool) {
	return r.graphs.of(incident), true
}

func (r *replay) written(*testing.T) (writes, read int, seen bool) {
	for _, q := range r.cluster.Requests() {
		if q.Method != http.MethodGet && !strings.Contains(q.Path, "/"+kubetest.Namespace+"/") {
			writes, read = writes+1, 0
		} else if q.Method == http.MethodGet {
			read++
		}
	}
	return writes, read, true
}

func (r *replay) shows(t *testing.T, query string) ([]string, bool) {
	t.Helper()
	return shown(t, r.reader, query), true
}

// shown are the rows of a query as text.
func shown(t *testing.T, as *pgx.Conn, query string) (out []string) {
	t.Helper()
	rows, err := as.Query(t.Context(), query)
	if err != nil {
		t.Fatalf("%v: %s", err, query)
	}
	defer rows.Close()
	for rows.Next() {
		v, err := rows.Values()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%v", v))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%v: %s", err, query)
	}
	return out
}

// thinks is how long the recorded model takes for an answer. One that takes no time at all, as no model does, ends
// an analysis before the notice of its incident has left.
const thinks = 2 * time.Second

// recorded has the model answer from the cassettes: a conversation is that of the cassette whose entity its
// first message names, and its turn is the number of answers that it has already.
func (r *replay) recorded() {
	r.Helper()
	tapes := map[string]*llmproviders.Cassette{}
	for _, what := range []string{workload, host} {
		f, err := os.Open(filepath.Join(r.m.At(r.m.Recordings), what+llmproviders.CassetteSuffix))
		r.check(err)
		tapes[what], err = llmproviders.ReadCassette(f)
		r.check(err, f.Close())
	}
	r.model.Answer(func(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
		time.Sleep(thinks)
		first, turn := opening(q), 0
		for _, m := range q.Messages {
			if m.Role == llmproviders.Assistant {
				turn++
			}
		}
		if r.pager == nil && slices.ContainsFunc(q.Tools, func(o llmproviders.ToolSpec) bool { return strings.Contains(o.Name, "oncall") }) {
			r.Error("a run is offered a tool that says who is on call, and nobody is")
		}
		what := workload
		if strings.Contains(first, "fleet_collector_id="+r.hostID) {
			what = host
		}
		if turn >= len(tapes[what].Interactions) {
			r.Errorf("the run on the %s asks the model for the turn %d, which is not recorded", what, turn+1)
			return llmproviders.Message{Text: "{}"}
		}
		with := struct{ Host, Change, Runbook string }{Host: r.hostID}
		if ids := changes.CandidateIDs(first); len(ids) > 0 {
			with.Change = ids[0]
		}
		if _, rest, ok := strings.Cut(first, "\nhost runbook: "); ok {
			with.Runbook, _, _ = strings.Cut(rest, ", ")
		}
		m := tapes[what].Interactions[turn].Completion.Response.Message
		m.Text, m.ToolCalls = r.fill(m.Text, with), slices.Clone(m.ToolCalls)
		for i := range m.ToolCalls {
			m.ToolCalls[i].Arguments = r.fill(m.ToolCalls[i].Arguments, with)
		}
		return m
	})
}

// opening is the first message of a run in a request.
func opening(q *llmproviders.CompletionRequest) string {
	for _, m := range q.Messages {
		if m.Role == llmproviders.User {
			return m.Text
		}
	}
	return ""
}

func (r *replay) first(_ *testing.T, on string) (string, bool) {
	ref, _ := entity.Parse(on)
	parts := ref.Parts()
	for _, q := range r.model.Asked() {
		if text := opening(q); strings.Contains(text, "="+parts[len(parts)-1]) {
			return text, true
		}
	}
	return "", true
}

// lines answers a query of the logs store from the recordings.
func (r *replay) lines(query string) (out []stream) {
	with := struct{ Host string }{r.hostID}
	for _, l := range r.play.Logs {
		if slices.ContainsFunc(l.With, func(w string) bool { return !strings.Contains(query, r.fill(w, with)) }) {
			continue
		}
		s := stream{labels: map[string]string{}}
		for k, v := range l.Labels {
			s.labels[k] = r.fill(v, with)
		}
		for _, x := range l.Lines {
			at, err := time.Parse(time.RFC3339, r.fill(x.At, with))
			r.check(err)
			s.lines = append(s.lines, [2]string{fmt.Sprint(at.UnixNano()), r.fill(x.Text, with)})
		}
		out = append(out, s)
	}
	return out
}

// scans has the job of the cluster push what the first scanner reports there, and an operator the file of the
// second one, with the command of the agent chart.
func (r *replay) scans(t *testing.T) {
	t.Helper()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(r.sender(t, "scanners")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, s := range r.m.Scanners {
		args := []string{"findings", "push", "--url=" + r.api + "/v1/ingest/" + r.m.Rows[Findings], "--cluster=" + r.play.Workload.Labels["cluster"],
			"--scanner=" + s.Name, "--format=" + s.Format, "--token-file=" + token}
		if s.Reports {
			b, err := os.ReadFile(r.m.At(s.File))
			var objects map[string]kubetest.Object
			if err := errors.Join(err, json.Unmarshal(b, &objects)); err != nil {
				t.Fatal(err)
			}
			r.chart.has(objects)
		} else {
			args = append(args, "--file="+r.m.At(s.File))
		}
		t.Logf("%s: %s", s.Name, r.job(t, "command-findings", args...))
	}
}

// job runs a job of the agent chart: aiopsctl in a pod, with the home that the chart mounts, the service
// account of the pod and the API server of the cluster.
func (r *replay) job(t *testing.T, row string, args ...string) string {
	t.Helper()
	home := t.TempDir()
	trusted.Write(t, home, r.signed) // as an image of the release trusts itself
	account := filepath.Join(home, "account")
	config, _ := json.Marshal(map[string]string{"apiUrl": r.chart.URL, "account": account, "caFile": filepath.Join(r.state, "tls", "ca.pem")})
	if err := errors.Join(write(filepath.Join(home, "profiles", "cli", "profile.yaml"), "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n"),
		write(filepath.Join(home, "profiles", "cli", "aiops.patch.yml"), "- {id: "+row+", config: "+string(config)+"}\n"),
		write(filepath.Join(account, "token"), chartToken), write(filepath.Join(account, "namespace"), "monitoring"), write(filepath.Join(account, "ca.crt"), r.chart.authority())); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), command(t, "aiopsctl"), args...)
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("aiopsctl %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// inbox takes the notices of notifier rows that post to a URL.
type inbox struct {
	*httptest.Server
	mu  sync.Mutex
	got map[string][]notice // by the incident
}

func newInbox(t testing.TB) *inbox {
	b := &inbox{got: map[string][]notice{}}
	b.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		at := time.Now()
		var n struct {
			Kind, IncidentKey, Title, Body string
		}
		if err := json.NewDecoder(q.Body).Decode(&n); err != nil {
			t.Errorf("a notice that nobody can read: %v", err)
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, incident, ok := strings.Cut(n.IncidentKey, "#"); ok { // <entity>#<id>, on a digest too
			b.got[incident] = append(b.got[incident], notice{n.Kind, n.Title, n.Body, at})
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *inbox) of(incident string) []notice {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.got[incident])
}

// graphs is the API of the annotations of the dashboard server.
type graphs struct {
	*httptest.Server
	mu   sync.Mutex
	kept []annotation
}

type annotation struct {
	ID   int      `json:"id"`
	Tags []string `json:"tags"`
	Text string   `json:"text"`
}

const dashboardToken = "of-the-service-account"

func newGraphs(t testing.TB) *graphs {
	g := &graphs{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		id, there := strings.CutPrefix(q.URL.Path, "/api/annotations")
		if !there || q.Header.Get("Authorization") != "Bearer "+dashboardToken {
			t.Errorf("the dashboard server is asked %s %s with another credential or for something else", q.Method, q.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if q.Method == http.MethodGet {
			found := []annotation{}
			for _, a := range g.kept {
				if !slices.ContainsFunc(q.URL.Query()["tags"], func(tag string) bool { return !slices.Contains(a.Tags, tag) }) {
					found = append(found, a)
				}
			}
			_ = json.NewEncoder(w).Encode(found)
			return
		}
		var a annotation
		if err := json.NewDecoder(q.Body).Decode(&a); err != nil {
			t.Errorf("an annotation that nobody can read: %v", err)
		}
		a.ID = len(g.kept) + 1
		if q.Method == http.MethodPut {
			_, _ = fmt.Sscan(strings.TrimPrefix(id, "/"), &a.ID)
			g.kept[a.ID-1] = a
		} else {
			g.kept = append(g.kept, a)
		}
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(func() { g.CloseClientConnections(); g.Close() })
	return g
}

func (g *graphs) of(incident string) (out []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, a := range g.kept {
		if strings.Contains(a.Text+strings.Join(a.Tags, " "), incident) {
			out = append(out, a.Text)
		}
	}
	return out
}
