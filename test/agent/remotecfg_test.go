// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	collectorv1 "github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1"
	"github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1/collectorv1connect"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	fleetrow "github.com/mutex-solutions/aiops-platform/plugins/fleet"
	fleetagentapi "github.com/mutex-solutions/aiops-platform/plugins/fleet-agentapi"
	fleetcomposer "github.com/mutex-solutions/aiops-platform/plugins/fleet-composer"
	ebpfprofiles "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-profiles"
	ebpftraces "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-traces"
	hostlogs "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-logs"
	hostmetrics "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-metrics"
	otlpreceiver "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-otlp-receiver"
	selfmonitoring "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-self-monitoring"
	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// edge is fleet-agentapi on http-server and on fleet, over the schema of fleet on PostgreSQL, the
// composer and the six templates of agent-base. In front of it stands what an agent needs of the
// gateway and of auth-endpoints: one address with a token endpoint, the fleet routes, whose
// requests it keeps, and stores that take whatever comes.
type edge struct {
	*testing.T
	fleet  fleet.Fleet
	tokens tokens.Tokens
	direct string       // the address of the edge listener
	url    string       // that of the stand-in
	behind http.Handler // what the stand-in passes the calls to: the row
	down   atomic.Bool

	mu    sync.Mutex
	calls []call
	// instead answers a call in place of the row, where it returns true.
	instead func(w http.ResponseWriter, c call) bool
}

// call is one request of an agent.
type call struct {
	name string // GetConfig, RegisterCollector or UnregisterCollector
	at   time.Time
	poll *collectorv1.GetConfigRequest // of a GetConfig
	code int                           // the answer
	head http.Header                   // of the request, whose bytes are body
	body []byte
	got  *collectorv1.GetConfigResponse // the answer to a GetConfig that is no error
}

// state is what a poll says of the configuration, "" for nothing.
func (c call) state() string {
	if c.poll.GetRemoteConfigStatus() == nil {
		return ""
	}
	return strings.TrimPrefix(c.poll.GetRemoteConfigStatus().GetStatus().String(), "RemoteConfigStatuses_")
}

// tells says whether the call only delivers what changed: the agent does not read its answer.
func (c call) tells() bool {
	return c.poll.GetRemoteConfigStatus() != nil || c.poll.GetEffectiveConfig() != nil
}

type outage struct {
	sql.DB
	down *atomic.Bool
}

func (o outage) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if o.down.Load() {
		return errors.New("kernel-db: the database does not answer")
	}
	return o.DB.InTx(ctx, fn)
}

func newEdge(t *testing.T) *edge {
	t.Helper()
	e := &edge{T: t}
	var log buffer
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(&log, nil) }))
	var db sql.DB
	kerneltest.Mount(kerneltest.New(t), sqlfake.For(t, fleetrow.Plugin).Plugin, kernel.Define(kernel.Plugin{ID: "test/take", Inject: []kernel.Dep{kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error { db = sql.Key.Of(c); return nil }}))
	launcher, launchPlugin := launchfake.New()
	launcher.Flags = map[string]string{"role": "edge"}
	launcher.TableFn = func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: fleetagentapi.ID}, true
	}
	_, compositionPlugin := compositionfake.New()
	_, tenantsPlugin := tenantsfake.NewWithComposition()
	_, identitiesPlugin := identitiesfake.New()
	_, auditPlugin := auditfake.New()
	_, eventsPlugin := eventsfake.New()
	service, tokensPlugin := tokensfake.NewOnEdge()
	service.Ready(tokens.Edge)
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/sql", Provides: []kernel.AnyKey{sql.Key},
		Apply: func(c *kernel.Context, _ any) error { return sql.Key.Provide(c, outage{db, &e.down}) }}),
		launchPlugin, compositionPlugin, tenantsPlugin, identitiesPlugin, auditPlugin, eventsPlugin, tokensPlugin, clock.Plugin,
		fleetcomposer.Plugin, hostmetrics.Plugin, hostlogs.Plugin, selfmonitoring.Plugin, otlpreceiver.Plugin, ebpftraces.Plugin, ebpfprofiles.Plugin)
	const port = "127.0.0.1:0"
	server := root.Plugin(httpserver.New(), map[string]any{"listen": map[string]any{"public": port, "internal": port, "edge": port}})
	inventory := root.Plugin(fleetrow.Plugin, nil)
	row := root.Plugin(fleetagentapi.Plugin, nil)
	reader := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(fleet.Key), kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			e.fleet, e.tokens = fleet.Key.Of(c), tokens.Key.Of(c)
			return nil
		}}), nil)
	if err := errors.Join(server.Await(t.Context()), inventory.Await(t.Context()), row.Await(t.Context()), reader.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`msg="http listener open".* listener=edge addr=(\S+)`).FindStringSubmatch(log.String())
	if m == nil {
		t.Fatalf("no listener of the edge is open:\n%s", log.String())
	}
	e.direct = m[1]
	front := httptest.NewServer(e.gateway())
	t.Cleanup(front.Close)
	e.url = front.URL
	return e
}

// gateway is the stand-in. The path of a call reaches the edge listener as the agent sent it, and
// so does its token.
func (e *edge) gateway() http.Handler {
	e.behind = httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: e.direct})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if err := r.ParseForm(); err != nil || !ok {
			id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
		}
		token, err := e.tokens.Token(r.Context(), id, secret, strings.Fields(r.PostForm.Get("scope")))
		if err != nil {
			http.Error(w, "invalid_client", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":900}`, token)
	})
	mux.HandleFunc("POST /fleet/collector.v1.CollectorService/{call}", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return // the agent left
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		c := call{name: r.PathValue("call"), at: time.Now(), head: r.Header.Clone(), body: body}
		if c.name == "GetConfig" {
			c.poll = &collectorv1.GetConfigRequest{}
			if err := proto.Unmarshal(body, c.poll); err != nil {
				e.Errorf("a poll is no message: %v", err)
			}
		}
		out := httptest.NewRecorder()
		if e.instead == nil || !e.instead(out, c) {
			e.behind.ServeHTTP(out, r)
		}
		if c.code = out.Code; c.name == "GetConfig" && c.code == http.StatusOK {
			c.got = &collectorv1.GetConfigResponse{}
			if err := proto.Unmarshal(plain(e, out.Header(), out.Body.Bytes()), c.got); err != nil {
				e.Errorf("the answer to a poll is no message: %v", err)
			}
		}
		e.mu.Lock()
		e.calls = append(e.calls, c)
		e.mu.Unlock()
		for name, values := range out.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(out.Code)
		_, _ = w.Write(out.Body.Bytes())
	})
	mux.HandleFunc("/", func(http.ResponseWriter, *http.Request) {}) // the stores
	return mux
}

// plain is body as it was before the server compressed it.
func plain(t testing.TB, h http.Header, body []byte) []byte {
	if h.Get("Content-Encoding") != "gzip" {
		return body
	}
	z, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Errorf("the answer is no gzip: %v", err)
		return nil
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Errorf("the answer is no gzip: %v", err)
	}
	return b
}

// made returns the calls so far, those of the name alone where one is given.
func (e *edge) made(name string) []call {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(e.calls), func(c call) bool { return name != "" && c.name != name })
}

func (e *edge) acme() context.Context { return tenantsfake.As(e.Context(), "acme") }

// host is an agent of acme that is enrolled.
type host struct {
	*edge
	id, secret string
	storage    string // of the agent, where it keeps the last configuration
}

func (e *edge) enrol(name string) host {
	e.Helper()
	got, err := e.fleet.Enrol(e.acme(), fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: "m-" + name})
	if err != nil {
		e.Fatal(err)
	}
	_, raw, err := e.tokens.CreateBootstrap(e.acme(), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	if err != nil {
		e.Fatal(err)
	}
	grant, err := e.tokens.CheckBootstrap(e.Context(), raw, netip.MustParseAddr("192.0.2.1"))
	if err != nil {
		e.Fatal(err)
	}
	secret, err := e.tokens.Issue(e.Context(), grant, tokens.Agent{ID: got.AgentID, Kind: tokens.Host})
	if err != nil {
		e.Fatal(err)
	}
	return host{e, got.AgentID, secret, e.TempDir()}
}

func (h host) row() fleet.Agent {
	h.Helper()
	got, err := h.fleet.Agents(h.acme(), fleet.AgentQuery{ID: h.id})
	if err != nil || len(got) != 1 {
		h.Fatalf("Agents(%s) = %+v, %v", h.id, got, err)
	}
	return got[0]
}

func (h host) loaded() []fleet.Effective {
	h.Helper()
	got, err := h.fleet.EffectiveConfigs(h.acme(), h.id, 20)
	if err != nil {
		h.Fatal(err)
	}
	return got
}

// eventually waits until ok, and fails with what it waited for.
func (e *edge) eventually(within time.Duration, what string, ok func() bool) {
	e.Helper()
	for end := time.Now().Add(within); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			for _, c := range e.made("") {
				e.Logf("%s %s = %d: hash %.8s, state %s %s", c.at.Format("05.000"), c.name, c.code, c.poll.GetHash(), c.state(), c.poll.GetRemoteConfigStatus().GetErrorMessage())
			}
			e.Fatalf("%s: not within %s", what, within)
		}
	}
}

// form is one of those in which a client can make the calls.
type form struct {
	http *http.Client
	opts []connect.ClientOption
}

func forms(t *testing.T) map[string]form {
	h2c := &http.Transport{Protocols: new(http.Protocols)}
	h2c.Protocols.SetUnencryptedHTTP2(true)
	t.Cleanup(h2c.CloseIdleConnections)
	return map[string]form{
		"Connect":              {http.DefaultClient, nil},
		"Connect as JSON":      {http.DefaultClient, []connect.ClientOption{connect.WithProtoJSON()}},
		"Connect over HTTP/2":  {&http.Client{Transport: h2c}, []connect.ClientOption{connect.WithSendGzip()}},
		"gRPC over HTTP/2":     {&http.Client{Transport: h2c}, []connect.ClientOption{connect.WithGRPC()}},
		"gRPC-Web in HTTP/1.1": {http.DefaultClient, []connect.ClientOption{connect.WithGRPCWeb()}},
	}
}

func (f form) client(url, authorization string) collectorv1connect.CollectorServiceClient {
	return collectorv1connect.NewCollectorServiceClient(f.http, url, append(f.opts, connect.WithInterceptors(connect.UnaryInterceptorFunc(
		func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
				r.Header().Set("Authorization", authorization)
				return next(ctx, r)
			}
		})))...)
}

// Every form of the calls that an agent or a tool of an operator makes (gap-remotecfg section 1.4,
// obligation 1) goes through the edge listener of http-server to the row and to the inventory:
// Connect over HTTP/1.1, as the pinned agent speaks it, as JSON and over HTTP/2 in clear, and gRPC.
func TestTheCallsOfAnAgentOnTheEdge(t *testing.T) {
	e := newEdge(t)
	reports := map[string]string{"collector.os": "linux", "collector.version": "v1.21.3", "host.arch": "amd64", "host.kernel": "6.8.0", "host.btf": "true", "host.cgroup": "v2"}
	for name, c := range forms(t) {
		h := e.enrol(name)
		token, err := e.tokens.Token(t.Context(), h.id, h.secret, []string{"fleet"})
		if err != nil {
			t.Fatal(err)
		}
		client := c.client("http://"+e.direct+"/fleet", "Bearer "+token)
		poll := func(id, hash string) (*collectorv1.GetConfigResponse, error) {
			res, err := client.GetConfig(t.Context(), connect.NewRequest(&collectorv1.GetConfigRequest{Id: id, Hash: hash, LocalAttributes: reports}))
			if err != nil {
				return nil, err
			}
			return res.Msg, nil
		}
		first, err := poll(h.id, "")
		if err != nil || first.NotModified || !strings.Contains(first.Content, `declare "fleet_self_monitoring"`) {
			t.Errorf("%s: the first poll = %v, %v", name, first, err)
			continue
		}
		if again, err := poll(h.id, first.Hash); err != nil || !again.NotModified || again.Content != "" || again.Hash != first.Hash {
			t.Errorf("%s: a poll with the hash = %v, %v; want not_modified", name, again, err)
		}
		if _, err := poll(e.enrol("other-"+name).id, ""); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%s: a poll for another agent = %v; want permission_denied", name, err)
		}
		e.down.Store(true)
		if _, err := poll(h.id, first.Hash); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("%s: a poll in an outage of the database = %v; want unavailable", name, err)
		}
		_, err = client.RegisterCollector(t.Context(), connect.NewRequest(&collectorv1.RegisterCollectorRequest{Id: h.id, Name: "by " + name, LocalAttributes: reports}))
		e.down.Store(false)
		if err != nil {
			t.Errorf("%s: a registration in an outage of the database = %v", name, err)
		}
		e.eventually(20*time.Second, "the registration of the outage", func() bool { return h.row().Name == "by "+name })
	}
	res, err := http.Post("http://"+e.direct+"/fleet/collector.v1.CollectorService/GetConfig", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a call with no token = %d, want 401", res.StatusCode)
	}
}

// configuration is the one that install.sh writes for a host, with the poll as short as the agent
// allows and the secret in a file of the test. The oracle asks each agent for the last two
// attributes, and the row takes them as any other.
func (h host) configuration() string {
	h.Helper()
	script, err := os.ReadFile(filepath.Join("..", "..", "agent", "install", "install.sh"))
	if err != nil {
		h.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)\$mark\n(remotecfg \{\n.*?\n\}\n)EOF\n`).FindSubmatch(script)
	if m == nil {
		h.Fatal("install.sh holds no remotecfg block")
	}
	text := string(m[1])
	secret := write(h.T, "client_secret", h.secret, 0o600)
	for old, with := range map[string]string{`poll_frequency = "1m"`: `poll_frequency = "10s"`, `"/etc/aiops-agent/client_secret"`: fmt.Sprintf("%q", secret), `$(printf %s "$attrs" | sed 's/^/    /')`: `    "env" = "prod", "cluster" = "lab", "role" = "singleton",`} {
		if strings.Count(text, old) != 1 {
			h.Fatalf("the block of install.sh holds %q %d times", old, strings.Count(text, old))
		}
		text = strings.Replace(text, old, with, 1)
	}
	return text
}

// agent is the pinned agent as it runs on a host.
type agent struct {
	host
	cmd  *exec.Cmd
	out  *buffer
	http string
	done chan error
}

func (h host) start(bin string) *agent {
	h.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		h.Fatal(err)
	}
	a := &agent{host: h, out: &buffer{}, http: free.Addr().String(), done: make(chan error, 1)}
	free.Close()
	a.cmd = exec.Command(bin, "run", "--disable-reporting", "--server.http.listen-addr="+a.http, "--storage.path="+h.storage, write(h.T, "config.alloy", h.configuration(), 0o600))
	a.cmd.Env = []string{"AIOPS_EDGE_URL=" + h.url, "AIOPS_AGENT_ID=" + h.id, "AIOPS_KERNEL=5.4.0-200-generic", "AIOPS_BTF=false", "AIOPS_DISTRO=ubuntu-20.04", "AIOPS_ARCH=amd64", "AIOPS_CGROUP=v1"}
	a.cmd.Stdout, a.cmd.Stderr = a.out, a.out
	if err := a.cmd.Start(); err != nil {
		h.Fatal(err)
	}
	go func() { a.done <- a.cmd.Wait() }()
	h.Cleanup(func() {
		a.stop()
		if h.Failed() {
			h.Logf("the agent %s wrote:\n%s", h.id, a.out.String())
		}
	})
	return a
}

// stop ends the agent as systemd does and waits for it.
func (a *agent) stop() {
	_ = a.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-a.done:
		a.done <- err
	case <-time.After(30 * time.Second):
		_ = a.cmd.Process.Kill()
		a.Errorf("the agent does not end")
	}
}

// metric returns the value of a series that the agent exports of its remote configuration.
func (a *agent) metric(series string) string {
	res, err := http.Get("http://" + a.http + "/metrics")
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(series) + ` (\S+)$`).FindSubmatch(b)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// quiet is a document for a machine that runs several agents and may have no journal of its own.
func quiet() map[string]map[string]any {
	return map[string]map[string]any{"hostLogs": {"enabled": false}, "ebpfTraces": {"enabled": false}, "otlpReceiver": {"enabled": false}}
}

func (h host) publish(features map[string]map[string]any) {
	h.Helper()
	if _, err := h.fleet.PutPipeline(h.acme(), fleet.Pipeline{Document: document(h.T, features)}, false); err != nil {
		h.Fatal(err)
	}
}

// pinned is the binary of the agent, which the target of the Makefile gives; there no case may skip.
func pinned(t *testing.T) string {
	bin := os.Getenv("AIOPS_AGENT_BIN")
	if bin == "" {
		t.Skip("AIOPS_AGENT_BIN is unset; make collector-validate sets it to the pinned agent")
	}
	if abs, err := filepath.Abs(bin); err == nil {
		bin = abs
	}
	return bin
}

// The pinned agent, with the configuration of the installer, polls the row: it asks for its
// configuration when it has registered, loads what the fleet composed, says so at once, is told that
// nothing changed at each poll behind that, takes the next revision, and says that it stops. The
// inventory has each of these, and the series that the watchdog and the sweeper read say the same.
func TestThePinnedAgentPolls(t *testing.T) {
	bin := pinned(t)
	t.Parallel()
	e := newEdge(t)
	h := e.enrol("web-1")
	h.publish(quiet())
	a := h.start(bin)
	applied := func(n int) func() bool {
		return func() bool {
			return h.row().Config == (fleet.ConfigStatus{State: fleet.ConfigApplied}) && len(h.loaded()) == n
		}
	}
	e.eventually(time.Minute, "the first configuration", applied(1))
	e.eventually(10*time.Second, "both registrations of a start", func() bool { return len(e.made("RegisterCollector")) == 2 })
	if got := e.made("")[0].name; got != "RegisterCollector" {
		t.Errorf("the first call of an agent is %s", got)
	}
	hostname, _ := os.Hostname()
	row := h.row()
	if row.Name != hostname || row.Version != "v1.21.3" || row.Inactive || row.LocalAttributes["env"] != "prod" || row.LocalAttributes["host.kernel"] != "5.4.0-200-generic" || row.LocalAttributes["collector.os"] != "linux" {
		t.Errorf("the inventory holds %+v", row)
	}
	first := string(h.loaded()[0].Body)
	if !strings.Contains(first, `declare "fleet_self_monitoring"`) || strings.Contains(first, `declare "fleet_host_logs"`) {
		t.Errorf("the agent loaded:\n%s", first)
	}
	e.eventually(30*time.Second, "a poll that changes nothing", func() bool {
		return a.metric("remotecfg_last_load_not_modified") == "1" && a.metric("remotecfg_last_load_successful") == "1"
	})
	if polls := e.made("GetConfig"); polls[len(polls)-1].poll.GetHash() != row.ServedHash {
		t.Errorf("the agent polls with the hash %q, and was served %q", polls[len(polls)-1].poll.GetHash(), row.ServedHash)
	}
	seen := h.row().LastSeen
	e.eventually(30*time.Second, "the next heartbeat", func() bool { return h.row().LastSeen.After(seen) })
	if got := a.metric("remotecfg_load_failures_total"); got != "0" {
		t.Errorf("the agent counts %q failures", got)
	}

	next := quiet()
	next["hostMetrics"] = map[string]any{"enabled": false}
	h.publish(next)
	e.eventually(time.Minute, "the next revision", applied(2))
	if second := string(h.loaded()[0].Body); second == first || strings.Contains(second, `declare "fleet_host_metrics"`) {
		t.Errorf("behind the next revision the agent loaded:\n%s", second)
	}
	a.stop()
	e.eventually(10*time.Second, "the call of an agent that stops", func() bool { return len(e.made("UnregisterCollector")) == 1 })
	if got := h.row(); got.ID != h.id || got.Revoked {
		t.Errorf("an agent that stopped is %+v; want it in the inventory", got)
	}
}

// An agent that starts while the database is down registers, and so polls on, and takes its first
// configuration once the database is back (04-c3-agent-fleet-gateway.md section 7).
func TestThePinnedAgentStartsInAnOutage(t *testing.T) {
	bin := pinned(t)
	t.Parallel()
	e := newEdge(t)
	h := e.enrol("web-1")
	h.publish(quiet())
	e.down.Store(true)
	h.start(bin)
	e.eventually(time.Minute, "the registrations and two polls in the outage", func() bool {
		return len(e.made("RegisterCollector")) == 2 && len(e.made("GetConfig")) >= 4 // each poll that fails tells it at once
	})
	for _, c := range e.made("") {
		if want := map[string]int{"GetConfig": 503, "RegisterCollector": 200}[c.name]; c.code != want {
			t.Errorf("%s in the outage = %d, want %d", c.name, c.code, want)
		}
	}
	e.down.Store(false)
	e.eventually(time.Minute, "the configuration behind the outage", func() bool {
		return h.row().Config.State == fleet.ConfigApplied && len(h.loaded()) == 1
	})
}

// refuses answers the call n of the name with 503.
func (e *edge) refuses(name string, n int32) {
	var asked atomic.Int32
	e.instead = func(w http.ResponseWriter, c call) bool {
		refuse := c.name == name && asked.Add(1) == n
		if refuse {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return refuse
	}
}

// The control of the case above, and the reason for the promise of the row. The agent registers
// twice at a start. Where the first call fails its process ends, also when it has a configuration
// from before; where the second does it runs and polls no more, although the edge answers again.
func TestThePinnedAgentWhoseFirstRegistrationFails(t *testing.T) {
	bin := pinned(t)
	t.Parallel()
	e := newEdge(t)
	e.refuses("RegisterCollector", 3) // the first of the second start
	h := e.enrol("web-1")
	h.publish(quiet())
	a := h.start(bin)
	e.eventually(time.Minute, "the configuration of the first start", func() bool { return len(h.loaded()) == 1 && len(e.made("RegisterCollector")) == 2 })
	a.stop()
	if kept, err := filepath.Glob(filepath.Join(h.storage, "remotecfg", "*")); err != nil || len(kept) == 0 {
		t.Fatalf("the agent keeps no configuration: %v", err)
	}
	a = h.start(bin)
	select {
	case err := <-a.done:
		if a.done <- err; err == nil {
			t.Error("the agent ends well")
		}
	case <-time.After(20 * time.Second):
		t.Error("the agent runs on")
	}
	if n := len(e.made("RegisterCollector")); n != 3 {
		t.Errorf("the agent registered %d times, want twice and once", n)
	}
}

func TestThePinnedAgentWhoseSecondRegistrationFails(t *testing.T) {
	bin := pinned(t)
	t.Parallel()
	e := newEdge(t)
	e.refuses("RegisterCollector", 2)
	h := e.enrol("web-1")
	h.publish(quiet())
	a := h.start(bin)
	e.eventually(time.Minute, "a registration that is refused", func() bool { return len(e.made("RegisterCollector")) == 2 })
	polls := len(e.made("GetConfig"))
	time.Sleep(25 * time.Second) // two polls of an agent that polls
	if n := len(e.made("GetConfig")) - polls; n != 0 {
		t.Errorf("the agent polls on: %d times", n)
	}
	if a.metric("remotecfg_load_attempts_total") != "1" {
		t.Error("the agent does not run on")
	}
}

// The table of gap-remotecfg section 1.3 as the pinned agent has it: what it says next for each
// answer of a server, which may depend on the ones before. TestResponseTable of
// plugins/fleet-agentapi holds the row to give these answers, and the inventory to keep what the
// agent says.
func TestThePinnedAgentOnEachAnswer(t *testing.T) {
	bin := pinned(t)
	t.Parallel()
	e := newEdge(t)
	h := e.enrol("web-1")
	h.publish(quiet())
	content := func() string { return string(h.loaded()[len(h.loaded())-1].Body) }
	gives := func(r *collectorv1.GetConfigResponse) func() *collectorv1.GetConfigResponse {
		return func() *collectorv1.GetConfigResponse { return r }
	}
	answers := []struct {
		name   string
		answer func() *collectorv1.GetConfigResponse // nil for that of the row, and one that returns nil is an error
		state  string                                // what the agent says of it at once, "" for nothing
		hash   string                                // of the poll behind it, "" where the row chose it
		loads  bool                                  // it says what it runs, too
	}{
		{"new content that loads", nil, "APPLIED", "", true},
		{"not modified", nil, "", "", false},
		{"the content that was received last", func() *collectorv1.GetConfigResponse {
			return &collectorv1.GetConfigResponse{Content: content(), Hash: "again"}
		}, "", "again", false},
		{"new content that does not load", gives(&collectorv1.GetConfigResponse{Content: "evil \"x\" { }\n", Hash: "bad"}), "FAILED", "bad", false},
		{"new content that fails in the same way", gives(&collectorv1.GetConfigResponse{Content: "evil \"x\" { }\n// and more\n", Hash: "worse"}), "", "worse", false},
		{"not modified behind a failure", gives(&collectorv1.GetConfigResponse{NotModified: true, Hash: "worse"}), "", "worse", false},
		{"the content that is loaded", func() *collectorv1.GetConfigResponse {
			return &collectorv1.GetConfigResponse{Content: content(), Hash: "back"}
		}, "APPLIED", "back", false},
		{"an error", gives(nil), "FAILED", "back", true},
		{"not modified behind an error", gives(&collectorv1.GetConfigResponse{NotModified: true, Hash: "back"}), "APPLIED", "back", false},
		{"no content", gives(&collectorv1.GetConfigResponse{}), "", "back", false},
		{"new content behind no content", nil, "", "", false},
	}
	// The agent polls every 10 s. A call right behind another one only delivers what changed: the
	// agent does not read its answer.
	polls, last := 0, time.Time{}
	var said [16][]call // by the answer that they are about; [0] is before any
	var next [16]string // the hash of the poll behind the answer
	var mu sync.Mutex
	e.instead = func(w http.ResponseWriter, c call) bool {
		mu.Lock()
		defer mu.Unlock()
		if c.name != "GetConfig" || polls > len(answers) {
			return false
		}
		said[polls] = append(said[polls], c)
		if delivers := c.at.Sub(last) < 5*time.Second; delivers {
			last = c.at
			return false
		}
		last = c.at
		next[polls] = c.poll.GetHash()
		if polls++; polls > len(answers) || answers[polls-1].answer == nil {
			return false
		}
		res := answers[polls-1].answer()
		if res == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		b, _ := proto.Marshal(res)
		w.Header().Set("Content-Type", "application/proto")
		_, _ = w.Write(b)
		return true
	}
	h.start(bin)
	e.eventually(3*time.Minute, "a poll behind each answer", func() bool { mu.Lock(); defer mu.Unlock(); return polls > len(answers) })
	mu.Lock()
	defer mu.Unlock()
	for i, want := range answers {
		var states []string
		loads := false
		for _, c := range said[i+1] {
			if c.state() != "" {
				states = append(states, c.state())
			}
			loads = loads || c.poll.GetEffectiveConfig() != nil
		}
		if got := strings.Join(states, " "); got != want.state || loads != want.loads {
			t.Errorf("%s: the agent says %q and what it runs: %t; want %q, %t", want.name, got, loads, want.state, want.loads)
		}
		if got := next[i+1]; want.hash != "" && got != want.hash {
			t.Errorf("%s: the next poll has the hash %q, want %q", want.name, got, want.hash)
		}
	}
}
