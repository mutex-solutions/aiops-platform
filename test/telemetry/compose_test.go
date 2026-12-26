// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// machineNet is the network of the virtual machine, a documentation range, and toHost the address
// at which its emulated router reaches the loopback interface of this host.
const (
	machineNet = "198.51.100.0/24"
	toHost     = "198.51.100.2"
)

// overlay is what this site has beside dev.yaml: the kernel finds the issuer of its operators on
// this host and trusts it, as a site trusts its identity provider, and the dashboards reach the
// gateway through a recorder on this host, which writes down each path.
const overlay = `services:
  kernel:
    environment: {SSL_CERT_FILE: "${AIOPS_STATE}/refs/operators-ca"}
    extra_hosts: ["operators.test:host-gateway"]
  dashboard-ui:
    extra_hosts: ["gateway:host-gateway"]
`

// composed is a site that runs as the dev compose of deploy/compose.
type composed struct {
	*testing.T
	home, state, logs string
	compose           []string // docker compose with its files
	o                 *harness.Operators
	client            *http.Client
	reader            string // the service token of the dashboards
	seen              *recording
}

// TestS7Exit is the part of the exit of S7 that needs containers and a virtual machine (ADR-068, X1
// to X4 and X7): the dev compose starts, a machine of a pinned image runs install.sh, its
// telemetry is read back from the four stores through the query routes, and the pages of the
// dashboards are opened.
func TestS7Exit(t *testing.T) {
	image := os.Getenv("AIOPS_MACHINE_IMAGE")
	if image == "" {
		t.Skip("AIOPS_MACHINE_IMAGE is unset; make s7-exit-compose sets it to the pinned image of the machine")
	}
	s := newComposed(t)
	t.Run("X1 every row is ACTIVE or names what it waits for", s.rows)
	if !t.Run("the first tenant", s.firstTenant) {
		return
	}
	s.reader = s.ctl(t, "service-token", "create", "--name", "dashboards", "--scope", "metrics:read", "--scope", "logs:read", "--scope", "traces:read", "--scope", "profiles:read")
	features := filepath.Join(s.logs, "exit.yaml")
	exitenv.Write(t, features, "apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: exit}\nfeatures:\n  hostMetrics: {enabled: true}\n"+
		"  hostLogs: {enabled: true, journal: true, files: [\"/var/log/app/*.log\"]}\n  otlpReceiver: {enabled: true}\n  ebpfTraces: {enabled: true}\n  ebpfProfiles: {enabled: true}\n")
	s.ctl(t, "agent", "features", "apply", "-f", features)
	m := s.machine(image, s.ctl(t, "agent", "token", "create"))
	if t.Run("X2 a machine is in agent list within two minutes", m.install) {
		t.Run("X3 and X4 the four signals are read back with their stamps", m.readBack)
	}
	t.Run("X7 the dashboards show an incident, and their calls are those of the closed list", s.dashboards)
}

func (s *composed) must(errs ...error) {
	s.Helper()
	if err := errors.Join(errs...); err != nil {
		s.Fatal(err)
	}
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %s: %v\n%s%s", name, args[0], err, tail(out.String(), 4000), tail(errOut.String(), 8000))
	}
	return strings.TrimSpace(out.String())
}

// newComposed builds the image of the server, prepares a state directory and starts the site.
func newComposed(t *testing.T) *composed {
	s := &composed{T: t, home: filepath.Join(t.TempDir(), "home"), logs: os.Getenv("AIOPS_EXIT_LOGS")}
	if s.logs == "" {
		s.logs = t.TempDir()
	}
	s.state = filepath.Join(filepath.Dir(s.home), "state")

	// The image is as the builder writes it, the one program on no base image, in a registry of
	// this host, since the compose file takes a digest alone.
	repoDir, err := filepath.Abs(repo)
	s.must(err)
	x := exitenv.NewExit(t, repoDir, "image")
	x.StartRegistry()
	context := filepath.Join(x.Root, "image")
	s.must(os.MkdirAll(context, 0o755))
	build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-tags=grpcnotrace", "-o", filepath.Join(context, "aiops"), "./cmd/aiops")
	build.Dir, build.Env = repoDir, append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build of the server: %v\n%s", err, out)
	}
	exitenv.Write(t, filepath.Join(context, "Dockerfile"), "FROM scratch\nCOPY aiops /aiops\nENTRYPOINT [\"/aiops\"]\n")
	ref := x.Reg + "/aiops/server:exit"
	run(t, "docker", "build", "--quiet", "--tag", ref, context)
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", ref).Run() })
	run(t, "docker", "push", "--quiet", ref)
	digest := run(t, "docker", "image", "inspect", "--format", "{{index .RepoDigests 0}}", ref)

	_, signed, _, err := dist.Load()
	s.must(err)
	trusted.Write(t, s.home, signed)
	exitenv.Write(t, filepath.Join(s.home, "profiles", "cli", "profile.yaml"), "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n")
	bootstrap := filepath.Join(filepath.Dir(s.home), "bootstrap.sql")
	exitenv.Write(t, bootstrap, driver.BootstrapSQL)
	run(t, "sh", compose+"/prepare.sh", "--home", s.home, "--state", s.state, "--bootstrap", bootstrap, "--image", digest, "--edge-host", toHost)

	// The identity provider of the operators.
	l, err := net.Listen("tcp", "0.0.0.0:0")
	s.must(err)
	base := fmt.Sprintf("https://operators.test:%d", l.Addr().(*net.TCPAddr).Port)
	operators, handler := harness.OperatorsAt(t, base)
	s.o = operators
	authority := conformance.NewAuthority(t)
	pair := authority.Issue(t, "operators.test", 24*time.Hour)
	issuer := &http.Server{Handler: handler, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}}}
	go func() { _ = issuer.ServeTLS(l, "", "") }()
	t.Cleanup(func() { _ = issuer.Close() })
	exitenv.Write(t, filepath.Join(s.state, "refs", "operators-ca"), string(authority.PEM()))
	patch := filepath.Join(s.state, "patch", "aiops.patch.yml")
	exitenv.Write(t, patch, exitenv.Read(t, patch)+fmt.Sprintf(`- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}]}}
- insert:
    - {id: operators, plugin: aiops/identity-oidc, roles: [api], config: {issuer: %q, audience: aiops, tenant: default}}
`, s.o.Subject("default", "ann"), base+"/default"))

	ca, err := os.ReadFile(filepath.Join(s.state, "tls", "ca.pem"))
	s.must(err)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	s.client = &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	s.record()

	extra := filepath.Join(filepath.Dir(s.home), "exit.yaml")
	exitenv.Write(t, extra, overlay)
	s.compose = []string{"compose", "--env-file", filepath.Join(s.state, ".env"), "-f", compose + "/dev.yaml", "-f", extra}
	t.Cleanup(func() {
		for _, service := range strings.Fields("kernel kernel-db object-store gateway metrics-store logs-store traces-store profiles-store dashboard-ui") {
			if out, err := exec.Command("docker", append(slices.Clone(s.compose), "logs", "--no-color", service)...).CombinedOutput(); err == nil && !exitenv.PrivateHeader(out) {
				_ = os.WriteFile(filepath.Join(s.logs, service+".log"), out, 0o644)
			}
		}
		_ = exec.Command("docker", append(slices.Clone(s.compose), "down", "--volumes", "--timeout", "20")...).Run()
	})
	run(t, "docker", append(slices.Clone(s.compose), "up", "--detach", "--quiet-pull")...)
	return s
}

// ctl runs aiopsctl of the release on this host as the operator ann, for t.
func (s *composed) ctl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := s.tries(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *composed) tries(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), command(t, "aiopsctl"), args...)
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+s.home, "AIOPS_API_URL=http://127.0.0.1:8080", "AIOPS_API_TOKEN="+s.o.Token("default", "ann"))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("aiopsctl %s: %w\n%s", strings.Join(args, " "), err, errOut.String())
	}
	return strings.TrimSpace(out.String()), nil
}

// rows reads the status that the kernel writes into its home until it is ready.
func (s *composed) rows(t *testing.T) {
	var st serve.Status
	for end := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		b, err := os.ReadFile(filepath.Join(runfile.Dir(s.home), serve.StatusFile))
		if err == nil && json.Unmarshal(b, &st) == nil && st.Ready && len(st.Rows) >= 40 { // as the case on the host has it
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the kernel is not ready with its rows within five minutes: %v, %+v", err, st)
		}
	}
	active := 0
	for _, r := range st.Rows {
		switch {
		case r.State == "ACTIVE":
			active++
		case len(r.WaitsFor) == 0:
			t.Errorf("the row %s is %s and names nothing that it waits for", r.ID, r.State)
		default:
			t.Logf("the row %s is %s and waits for %v", r.ID, r.State, r.WaitsFor)
		}
	}
	t.Logf("%d of %d rows are ACTIVE", active, len(st.Rows))
	// The gateway ends and starts again until the kernel has rendered its files.
	eventually(t, "nine services that run", func() error {
		states := strings.Fields(run(t, "docker", append(slices.Clone(s.compose), "ps", "--all", "--format", "{{.Service}}={{.State}}")...))
		if n := slices.DeleteFunc(slices.Clone(states), func(v string) bool { return !strings.HasSuffix(v, "=running") }); len(n) != 9 {
			return fmt.Errorf("the containers are %v", states)
		}
		return nil
	})
}

func (s *composed) sql(t *testing.T, query string) string {
	t.Helper()
	return run(t, "docker", append(slices.Clone(s.compose), "exec", "-T", "kernel-db", "psql", "-h", "/var/run/postgresql", "-U", "postgres", "-d", "aiops", "-Atc", query)...)
}

func (s *composed) firstTenant(t *testing.T) {
	began := time.Now()
	for end := began.Add(firstTenant); ; time.Sleep(2 * time.Second) {
		if s.sql(t, "SELECT count(*) FROM pg_tables WHERE schemaname = 'tenant_lifecycle' AND tablename = 'lifecycle_step'") == "1" {
			if got := s.sql(t, saga); got == "default done" {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatalf("the tenant default is not made within %s: %s", firstTenant, s.sql(t, "SELECT concat_ws(' ', status, attempts, error) FROM tenant_lifecycle.lifecycle_step"))
		}
	}
	t.Logf("the tenant default is made at attempt %s, %s after the site was up; the first key was published at %s", s.sql(t, "SELECT attempts FROM tenant_lifecycle.lifecycle_step"),
		time.Since(began).Round(time.Second), s.sql(t, "SELECT min(published_at) FROM auth.signing_key"))
}

// read makes a call on a query route behind the gateway, a GET with values or a POST of JSON, and
// decodes the answer into v. It keeps the text in the logs of the exit under name.
func (s *composed) read(t *testing.T, name, path string, values url.Values, body any, v any) error {
	t.Helper()
	method, sent := http.MethodGet, io.Reader(nil)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		method, sent = http.MethodPost, bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "https://127.0.0.1:8443"+path+"?"+values.Encode(), sent)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Scope-OrgID", "another") // which the gateway drops, or nothing would be found
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(s.logs, "read-"+name+".json"), b, 0o644)
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %d %s", path, res.StatusCode, tail(string(b), 500))
	}
	return json.Unmarshal(b, v)
}

// ofKernel stands before the path of a query that a page has the dashboard server make in the database of the kernel.
const ofKernel = "kernel:"

// recording is what the dashboard server asked the gateway, and the kernel by its database.
type recording struct {
	sync.Mutex
	calls map[string]int // "METHOD /path status" to how often it came
}

func (r *recording) add(method, path string, status int) {
	r.Lock()
	defer r.Unlock()
	r.calls[fmt.Sprintf("%s %s %d", method, path, status)]++
}

// since returns how often each call came beyond what before has.
func (r *recording) since(before map[string]int) map[string]int {
	r.Lock()
	defer r.Unlock()
	out := map[string]int{}
	for call, n := range r.calls {
		if n > before[call] {
			out[call] = n - before[call]
		}
	}
	return out
}

// record serves the gateway to the dashboards at the address that the compose networks have for
// this host, with the certificate of the site, and writes down each call.
func (s *composed) record() {
	s.seen = &recording{calls: map[string]int{}}
	bridge := run(s.T, "docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}")
	pair, err := tls.LoadX509KeyPair(filepath.Join(s.state, "tls", "cert.pem"), filepath.Join(s.state, "tls", "key.pem"))
	s.must(err)
	l, err := net.Listen("tcp", net.JoinHostPort(bridge, "8443")) // the compose file publishes the gateway on the loopback address alone
	s.must(err)
	gateway, _ := url.Parse("https://127.0.0.1:8443")
	proxy := httputil.NewSingleHostReverseProxy(gateway)
	proxy.Transport = s.client.Transport
	proxy.ModifyResponse = func(r *http.Response) error {
		s.seen.add(r.Request.Method, r.Request.URL.Path, r.StatusCode)
		return nil
	}
	server := &http.Server{Handler: proxy, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}}}
	go func() { _ = server.ServeTLS(l, "", "") }()
	s.Cleanup(func() { _ = server.Close() })
}

// dashboards opens each provisioned dashboard, the explore view of each data source and its health
// check, and holds what the server asked against the closed list (ADR-053 decision 7).
func (s *composed) dashboards(t *testing.T) {
	exitenv.Write(t, filepath.Join(s.state, "dashboard-ui", "service-token"), s.reader)
	run(t, "docker", append(slices.Clone(s.compose), "restart", "dashboard-ui")...)

	// The browser is one that is logged in: the password goes on at a proxy of this host.
	password := strings.TrimSpace(exitenv.Read(t, filepath.Join(s.state, "dashboard-ui", "admin-password")))
	target, _ := url.Parse("http://127.0.0.1:3000")
	front := http.Server{Handler: &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host // which the server holds the Origin of a call against
		r.Out.SetBasicAuth("admin", password)
	}, ModifyResponse: func(r *http.Response) error { // the server asks the database of the kernel itself, and no gateway sees that
		if u := r.Request.URL; u.Path == "/api/ds/query" && u.Query().Get("ds_type") == "grafana-postgresql-datasource" {
			s.seen.add(r.Request.Method, ofKernel+u.Path, r.StatusCode)
		}
		return nil
	}}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = front.Serve(l) }()
	t.Cleanup(func() { _ = front.Close() })
	ui := "http://" + l.Addr().String()
	get := func(path string, v any) (int, error) {
		res, err := http.Get(ui + path)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err == nil && v != nil {
			err = json.Unmarshal(b, v)
		}
		return res.StatusCode, err
	}
	for end := time.Now().Add(3 * time.Minute); ; time.Sleep(time.Second) {
		if code, err := get("/api/health", nil); err == nil && code == http.StatusOK {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the dashboard server does not answer within three minutes")
		}
	}

	s.marks(t, ui)
	pages := map[string]string{}
	var boards []struct{ UID, URL string }
	if _, err := get("/api/search?type=dash-db", &boards); err != nil || len(boards) != 5 {
		t.Fatalf("the provisioned dashboards are %v, %v, want the five of aiops-dashboards", boards, err)
	}
	for _, b := range boards {
		pages["dashboard-"+b.UID] = b.URL + "?from=now-1h&to=now"
	}
	for uid, source := range map[string]struct {
		kind  string
		query map[string]any
	}{
		"metrics":  {"prometheus", map[string]any{"expr": "up", "range": true, "instant": true, "exemplar": true}},
		"logs":     {"loki", map[string]any{"expr": `{fleet_collector_id=~".+"}`, "queryType": "range"}},
		"traces":   {"tempo", map[string]any{"queryType": "traceql", "query": "{}", "limit": 20}},
		"kernel":   {"grafana-postgresql-datasource", map[string]any{"rawSql": "SELECT id, title, state FROM casefile.incident_view", "format": "table", "rawQuery": true, "editorMode": "code"}},
		"profiles": {"grafana-pyroscope-datasource", map[string]any{"queryType": "both", "profileTypeId": "process_cpu:cpu:nanoseconds:cpu:nanoseconds", "labelSelector": "{}", "groupBy": []string{}}},
	} {
		of := map[string]string{"type": source.kind, "uid": uid}
		source.query["refId"], source.query["datasource"] = "A", of
		b, err := json.Marshal(map[string]any{"exit": map[string]any{"datasource": uid, "queries": []any{source.query}, "range": map[string]string{"from": "now-1h", "to": "now"}}})
		if err != nil {
			t.Fatal(err)
		}
		pages["explore-"+uid] = "/explore?schemaVersion=1&orgId=1&panes=" + url.QueryEscape(string(b))
		var health struct{ Status, Message string }
		if code, err := get("/api/datasources/uid/"+uid+"/health", &health); err != nil || code != http.StatusOK || health.Status != "OK" {
			t.Errorf("the health check of the data source %s: %d %+v, %v", uid, code, health, err)
		}
		var plugin struct{ Info struct{ Version string } }
		if _, err := get("/api/plugins/"+source.kind+"/settings", &plugin); err != nil || plugin.Info.Version == "" {
			t.Errorf("no version of the plugin %s: %v", source.kind, err)
		}
		t.Logf("the plugin %s of the image is at %s", source.kind, plugin.Info.Version)
	}
	browser, err := exec.LookPath("chromium")
	if err != nil {
		t.Fatal("no browser: the pages of the dashboards make their calls themselves")
	}
	t.Logf("the pages are opened in %s, which the runner has", run(t, browser, "--version"))
	made := map[string]map[string]int{} // the calls for each page, and before them those of the health checks
	made["the health checks"] = s.seen.since(nil)
	for name, path := range pages {
		before := s.seen.since(nil)
		cmd := exec.CommandContext(t.Context(), browser, "--headless=new", "--no-sandbox", "--disable-gpu", "--window-size=1600,2400", "--virtual-time-budget=60000",
			"--user-data-dir="+filepath.Join(t.TempDir(), "browser"), "--screenshot="+filepath.Join(s.logs, name+".png"), ui+path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("the page %s: %v\n%s", name, err, tail(string(out), 2000))
		}
		// The server may still be asking for the page as the browser leaves.
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if made[name] = s.seen.since(before); queried(name, made[name]) || time.Now().After(end) {
				break
			}
		}
	}

	s.seen.Lock()
	defer s.seen.Unlock()
	b, _ := json.MarshalIndent(s.seen.calls, "", "  ")
	_ = os.WriteFile(filepath.Join(s.logs, "calls-of-the-dashboards.json"), b, 0o644)
	problems, unused := judged(made, closedList(t))
	for _, p := range problems {
		t.Error(p)
	}
	for _, r := range unused {
		if r.source {
			t.Logf("no page that was opened called %s, which the list has for a data source", r.text)
		}
	}
}

// marks does what an operator does once, a service account of the dashboards whose token is a secret of the
// row annotator, and has an alert open an incident: the kernel marks it on the dashboards, and they read
// it from the view of the database (ADR-053 decisions 43 to 46).
func (s *composed) marks(t *testing.T, ui string) {
	t.Helper()
	call := func(client *http.Client, method, address, token string, body, out any) {
		t.Helper()
		b, ok := body.([]byte)
		if !ok {
			var err error
			if b, err = json.Marshal(body); err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(t.Context(), method, address, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		answer, err := io.ReadAll(res.Body)
		if err == nil && out != nil {
			err = json.Unmarshal(answer, out)
		}
		if err != nil || res.StatusCode/100 != 2 {
			t.Fatalf("%s %s: %d, %v", method, r.URL.Path, res.StatusCode, err)
		}
	}
	var account struct{ ID int64 }
	call(http.DefaultClient, http.MethodPost, ui+"/api/serviceaccounts", "", map[string]string{"name": "aiops-annotations", "role": "Editor"}, &account)
	var made struct{ Key string }
	call(http.DefaultClient, http.MethodPost, fmt.Sprintf("%s/api/serviceaccounts/%d/tokens", ui, account.ID), "", map[string]string{"name": "annotator"}, &made)
	base, internal, _ := harness.Internal(t, s.home)
	ann := s.o.Token("default", "ann")
	call(internal, http.MethodPut, base+"/v1/admin/secrets/aiops%2Fannotator/annotation-token", ann, []byte(made.Key), nil)
	var ingest struct{ Token string }
	call(internal, http.MethodPost, base+"/v1/admin/signals/tokens", ann, map[string]string{"name": "exit"}, &ingest)
	call(http.DefaultClient, http.MethodPost, "http://127.0.0.1:8080/v1/ingest/signal-ingest-alert-webhook", ingest.Token, map[string]any{"version": "4", "status": "firing", "groupKey": "exit", "truncatedAlerts": 0,
		"alerts": []any{map[string]any{"status": "firing", "labels": map[string]string{"alertname": "WorkloadDown", "cluster": "prod", "namespace": "shop", "workload_kind": "Deployment", "workload": "cart", "severity": "critical"},
			"annotations": map[string]string{"summary": "No replica of cart is ready"}, "startsAt": time.Now().UTC().Format(time.RFC3339), "endsAt": "0001-01-01T00:00:00Z", "fingerprint": "exit"}}}, nil)
	eventually(t, "the incident on the dashboards", func() error {
		var marked []struct{ Text string }
		call(http.DefaultClient, http.MethodGet, ui+"/api/annotations?tags=aiops&tags=incident&tags=cluster:prod", "", nil, &marked)
		if len(marked) != 1 || !strings.Contains(marked[0].Text, "Opened: P") {
			return fmt.Errorf("the annotations are %+v", marked)
		}
		var read struct {
			Results map[string]struct {
				Frames []struct{ Data struct{ Values [][]any } }
			}
		}
		call(http.DefaultClient, http.MethodPost, ui+"/api/ds/query", "", map[string]any{"from": "now-1h", "to": "now", "queries": []any{map[string]any{"refId": "A", "datasource": map[string]string{"uid": "kernel"},
			"rawSql": "SELECT title FROM casefile.incident_view", "format": "table"}}}, &read)
		if f := read.Results["A"].Frames; len(f) != 1 || len(f[0].Data.Values) != 1 || len(f[0].Data.Values[0]) != 1 {
			return fmt.Errorf("the view of the incidents has %+v", f)
		}
		return nil
	})
}

// queries are the calls by which a page reads its data source, by the end of its name.
var queries = map[string]*regexp.Regexp{
	"metrics":  regexp.MustCompile(` /prometheus/api/v1/query(_range)? 200$`),
	"logs":     regexp.MustCompile(` /loki/api/v1/query(_range)? 200$`),
	"traces":   regexp.MustCompile(` (/api/search|/api/metrics/query(_range)?) 200$`),
	"profiles": regexp.MustCompile(` /querier\.v1\.QuerierService/(SelectSeries|SelectMergeStacktraces) 200$`),
	"kernel":   regexp.MustCompile(` ` + ofKernel + `/api/ds/query 200$`),
}

// queried reports whether calls hold one by which the page reads its data source, any of them for a
// dashboard.
func queried(page string, calls map[string]int) bool {
	of, explores := strings.CutPrefix(page, "explore-")
	for uid, query := range queries {
		for call := range calls {
			if (!explores || uid == of) && query.MatchString(call) {
				return true
			}
		}
	}
	return false
}

// judged holds the calls that the dashboard server made for each page, "METHOD /path status" to how
// often, against the closed list, and returns what is wrong and the lines that nothing called. Each
// call has to be answered, and each page to have read its data source.
func judged(pages map[string]map[string]int, list []listed) (problems []string, unused []listed) {
	unused = slices.Clone(list)
	for _, name := range slices.Sorted(maps.Keys(pages)) {
		for call, n := range pages[name] {
			f := strings.Fields(call)
			is := func(r listed) bool { return r.path.MatchString(f[1]) && slices.Contains(r.methods, f[0]) }
			if f[1] != ofKernel+"/api/ds/query" && !slices.ContainsFunc(list, is) {
				problems = append(problems, fmt.Sprintf("%s called %s, which is not in the list of ADR-053 (%d times)", name, call, n))
			}
			if status, err := strconv.Atoi(f[2]); err != nil || status >= 400 {
				problems = append(problems, fmt.Sprintf("%s was answered %s (%d times)", name, call, n))
			}
			unused = slices.DeleteFunc(unused, is)
		}
		if (strings.HasPrefix(name, "explore-") || strings.HasPrefix(name, "dashboard-")) && !queried(name, pages[name]) {
			problems = append(problems, name+" made no query of its data source that was answered")
		}
	}
	return problems, unused
}

// TestThePagesOfTheDashboardsAreJudged: the case X7 passes only where each page made a query of its
// data source, each call is of the closed list, and each was answered. The case itself needs a browser
// and containers, and a login page or an error page would open too.
func TestThePagesOfTheDashboardsAreJudged(t *testing.T) {
	good := func() map[string]map[string]int {
		return map[string]map[string]int{"dashboard-hosts": {"POST /prometheus/api/v1/query_range 200": 9}, "explore-metrics": {"POST /prometheus/api/v1/query_range 200": 1, "GET /prometheus/api/v1/labels 200": 1},
			"explore-logs": {"GET /loki/api/v1/query_range 200": 1}, "explore-traces": {"GET /api/search 200": 1}, "explore-profiles": {"POST /querier.v1.QuerierService/SelectSeries 200": 3},
			"explore-kernel": {"POST kernel:/api/ds/query 200": 1}, "dashboard-incidents": {"POST kernel:/api/ds/query 200": 6}}
	}
	list := closedList(t)
	for name, c := range map[string]struct {
		change func(map[string]map[string]int)
		want   string // "" for none
	}{
		"every page as it should be": {func(map[string]map[string]int) {}, ""},
		"a page that called nothing": {func(p map[string]map[string]int) { p["explore-logs"] = nil }, "explore-logs made no query"},
		"a page that asked for labels alone": {func(p map[string]map[string]int) {
			p["explore-metrics"] = map[string]int{"GET /prometheus/api/v1/labels 200": 2}
		}, "explore-metrics made no query"},
		"a page of another data source": {func(p map[string]map[string]int) {
			p["explore-traces"] = map[string]int{"GET /loki/api/v1/query_range 200": 1}
		}, "explore-traces made no query"},
		"a dashboard with no query": {func(p map[string]map[string]int) { p["dashboard-hosts"] = map[string]int{} }, "dashboard-hosts made no query"},
		"a call that is not found":  {func(p map[string]map[string]int) { p["explore-logs"]["GET /loki/api/v1/query_range 404"] = 9 }, "answered GET /loki/api/v1/query_range 404"},
		"a call that is refused": {func(p map[string]map[string]int) {
			p["explore-profiles"]["POST /querier.v1.QuerierService/SelectSeries 403"] = 3
		}, "answered POST /querier.v1.QuerierService/SelectSeries 403"},
		"a gateway with no store":               {func(p map[string]map[string]int) { p["dashboard-hosts"]["POST /prometheus/api/v1/query_range 502"] = 9 }, "answered POST /prometheus/api/v1/query_range 502"},
		"a query of the kernel that is refused": {func(p map[string]map[string]int) { p["explore-kernel"]["POST kernel:/api/ds/query 400"] = 1 }, "answered POST kernel:/api/ds/query 400"},
		"another call of the kernel":            {func(p map[string]map[string]int) { p["explore-kernel"]["GET kernel:/api/admin 200"] = 1 }, "not in the list of ADR-053"},
		"a call outside the list":               {func(p map[string]map[string]int) { p["explore-logs"]["GET /loki/api/v1/index/volume 200"] = 1 }, "not in the list of ADR-053"},
	} {
		pages := good()
		c.change(pages)
		problems, _ := judged(pages, list)
		if c.want == "" && len(problems) != 0 || c.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], c.want)) {
			t.Errorf("%s: %q, want %q", name, problems, c.want)
		}
	}
}

// listed is a line of the closed list of ADR-053.
type listed struct {
	text    string
	path    *regexp.Regexp
	methods []string
	source  bool // a data source is among its callers
}

// closedList reads the table of ADR-053 decision 2.
func closedList(t testing.TB) (out []listed) {
	t.Helper()
	text := exitenv.Read(t, repo+"/docs/adr/ADR-053-read-tools-and-routes.md")
	for _, m := range regexp.MustCompile("(?m)^ *\\| `(/[^`]+)` \\| ([A-Z, ]+) \\| (.*) \\|$").FindAllStringSubmatch(text, -1) {
		pattern := strings.ReplaceAll(regexp.QuoteMeta(m[1]), `\*`, `[^/]+`)
		out = append(out, listed{m[1], regexp.MustCompile("^" + pattern + "$"), strings.Split(m[2], ", "), strings.Contains(m[3], "data source")})
	}
	if len(out) < 25 {
		t.Fatalf("the table of ADR-053 has %d lines", len(out))
	}
	return out
}
