// SPDX-License-Identifier: Apache-2.0

package gatewayrenderer_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gatewayrenderer "github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, with the fakes of the other definitions around it and a
// server over TLS in the place of each replica. TestGatewayRendererOnDSN of
// cmd/aiopsctl/smokeboot runs it beside the real rows of platformSql, jobs, events and durable.
func TestConformance(t *testing.T) { conformance.Run(t, MountGateway) }

// MountGateway is the mount that step 5 of plugin check looks up by its name.
func MountGateway(t *testing.T) *conformance.Env {
	s := newSite(t)
	return &conformance.Env{Root: s.root, Provider: s.row, SetKeys: s.issuer.set, Settle: s.settle, SetReplicas: s.serve}
}

// issuer is the token service of a test, whose keys have the ids that the test names. A call of
// any other method panics.
type issuer struct {
	tokens.Tokens
	t       testing.TB
	mu      sync.Mutex
	signers map[string]*conformance.Signer
	kids    []string
	admin   *conformance.Signer
	denied  []string
	fault   error
	read    func() // before each answer of Denylist, the last call of a snapshot
}

func (i *issuer) set(kids ...string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.kids = slices.Clone(kids)
	for _, kid := range kids {
		if i.signers[kid] == nil {
			i.signers[kid] = conformance.NewSigner(i.t, kid)
		}
	}
}

func (i *issuer) deny(jtis ...string) { i.mu.Lock(); defer i.mu.Unlock(); i.denied = jtis }
func (i *issuer) fail(err error)      { i.mu.Lock(); defer i.mu.Unlock(); i.fault = err }

func (*issuer) Issuers() (edge, admin string) { return "edge.example", "admin.example" }

func (i *issuer) JWKS(context.Context) ([]byte, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var all []*conformance.Signer
	for _, kid := range i.kids {
		all = append(all, i.signers[kid])
	}
	if len(all) == 0 {
		return []byte(`{"keys":[]}`), i.fault
	}
	return conformance.JWKS(all...), i.fault
}

func (i *issuer) AdminJWKS(context.Context) ([]byte, error) { return conformance.JWKS(i.admin), nil }

func (i *issuer) Denylist(context.Context) ([]string, error) {
	i.mu.Lock()
	read, denied := i.read, slices.Clone(i.denied)
	i.mu.Unlock()
	if read != nil {
		read()
	}
	return denied, nil
}

// replica is a gateway as the row sees it: /ready over TLS.
type replica struct {
	mu      sync.Mutex
	status  int
	version string
	pair    tls.Certificate
	addr    string
}

func (r *replica) set(fn func(*replica)) { r.mu.Lock(); defer r.mu.Unlock(); fn(r) }

func newReplica(t *testing.T, pair tls.Certificate) *replica {
	r := &replica{status: http.StatusOK, pair: pair}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if req.URL.Path != "/ready" || req.Method != http.MethodGet {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		w.WriteHeader(r.status)
		fmt.Fprint(w, r.version)
	}))
	srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return &tls.Config{Certificates: []tls.Certificate{r.pair}}, nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	r.addr = srv.Listener.Addr().String()
	return r
}

// down is an address on which nothing listens.
const down = "127.0.0.1:1"

// site is the row with fakes around it.
type site struct {
	*testing.T
	root      *kernel.Root
	row       *kernel.Fiber
	reader    *kernel.Fiber
	dir       string
	authority *conformance.Authority
	issuer    *issuer
	clock     *clockfake.Clock
	jobs      *jobsfake.Fake
	events    *eventsfake.Fake
	metrics   *metricsfake.Fake
	dialer    *dialerfake.Fake
	config    map[string]any
	names     []string // of the replicas in the row
	replicas  []*replica
	v         gateway.Gateway
	emit      func(topic string) error
}

// newSite mounts the row with two replicas, which are down, and comes to rest with no key and
// no render.
func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), dir: t.TempDir(), authority: conformance.NewAuthority(t), names: []string{"127.0.0.1:8441", "127.0.0.1:8442"},
		issuer: &issuer{t: t, signers: map[string]*conformance.Signer{}, admin: conformance.NewSigner(t, "admin-1")}}
	s.config = map[string]any{"dir": s.dir, "replicas": []any{s.names[0], s.names[1]}, "ca": string(s.authority.PEM())}
	var clocks, queue, outbox, meters, dials kernel.Plugin
	s.jobs, queue = jobsfake.New()
	s.clock, clocks = clockfake.NewAt(s.jobs.Now())
	s.events, outbox = eventsfake.New()
	s.metrics, meters = metricsfake.New()
	s.dialer, dials = dialerfake.New()
	for _, name := range s.names {
		s.replicas = append(s.replicas, newReplica(t, s.authority.Issue(t, "127.0.0.1", time.Hour)))
		s.dialer.Route(name, down)
	}
	kerneltest.Mount(s.root, sqlfake.For(t, gatewayrenderer.Plugin).Plugin, clocks, queue, outbox, meters, dials,
		kernel.Define(kernel.Plugin{ID: "aiops-test/issuer", Provides: []kernel.AnyKey{tokens.Key},
			Apply: func(c *kernel.Context, _ any) error { return tokens.Key.Provide(c, s.issuer) }}),
		kernel.Define(kernel.Plugin{ID: "aiops-test/emits", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.PlatformKey)},
			Apply: func(c *kernel.Context, _ any) error {
				ev, cell := events.Key.Of(c), sql.PlatformKey.Of(c)
				s.emit = func(topic string) error {
					return cell.PlatformTx(t.Context(), func(tx sql.Tx) error { return ev.EmitTx(tx, events.Event{Topic: topic, Payload: []byte("{}")}) })
				}
				return nil
			}}))
	s.mount()
	return s
}

func (s *site) mount() {
	s.Helper()
	s.row = s.root.Plugin(gatewayrenderer.Plugin, s.config)
	if err := errors.Join(s.row.Await(s.Context()), s.root.Settle(s.Context())); err != nil { // the child that binds its metrics too, or a count of a busy moment is lost
		s.Fatal(err)
	}
	s.reader = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(gateway.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.v = gateway.Key.Of(c); return nil }}), nil)
	if err := s.reader.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.rest()
	s.settle()
}

// again mounts the row once more, with replicas in the place of the two of the site.
func (s *site) again(replicas ...any) {
	s.Helper()
	for _, f := range []*kernel.Fiber{s.reader, s.row} {
		if err := f.Dispose(s.Context()); err != nil {
			s.Fatal(err)
		}
		_ = f.Await(s.Context()) // Dispose does not wait
	}
	s.config["replicas"] = replicas
	s.mount()
}

// rest waits until the row has looked and waits for its next look.
func (s *site) rest() {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); s.clock.Pending() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.Fatal("the row does not come to rest in 20 s")
		}
	}
}

func (s *site) settle() {
	s.Helper()
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// minute lets one minute pass, in which the row looks once, and runs what it asked for.
func (s *site) minute() {
	s.Helper()
	s.jobs.Advance(time.Minute)
	s.clock.Advance(time.Minute)
	s.rest()
	s.settle()
}

func (s *site) serve(versions ...string) {
	for i, name := range s.names {
		if i >= len(versions) {
			s.dialer.Route(name, down)
			continue
		}
		s.replicas[i].set(func(r *replica) { r.version = versions[i] })
		s.dialer.Route(name, s.replicas[i].addr)
	}
}

func (s *site) render() {
	s.Helper()
	if err := s.v.Render(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) version(kid string) string {
	s.Helper()
	version, _, err := s.v.Version(s.Context(), kid)
	if err != nil {
		s.Fatal(err)
	}
	return version
}

func (s *site) published(version string) bool {
	s.Helper()
	ok, err := s.v.Published(s.Context(), version)
	if err != nil {
		s.Fatal(err)
	}
	return ok
}

func (s *site) file(name string) string {
	s.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		s.Fatal(err)
	}
	return string(b)
}

// carries says whether the listener file holds text.
func (s *site) carries(text string) bool {
	s.Helper()
	return strings.Contains(s.file("lds.json"), text)
}

func (s *site) gauge(name string) float64 {
	s.Helper()
	for _, m := range s.metrics.Series() {
		if m.Name == name {
			return m.Value
		}
	}
	s.Fatalf("no series %s", name)
	return 0
}

const unserved = "aiops_gateway_render_unserved_seconds"

func TestTwoRequestsRenderOnce(t *testing.T) {
	s := newSite(t)
	before := len(s.jobs.Held())
	s.issuer.set("k1")
	s.render()
	if err := s.v.Render(tenantsfake.As(t.Context(), "acme")); err != nil { // the render is of the cell, whoever asks
		t.Fatal(err)
	}
	s.settle()
	if h := s.jobs.Held()[before:]; len(h) != 1 || h[0].Attempts != 1 || h[0].Tenant != "" {
		t.Errorf("two requests left %+v; want one job of the platform with one attempt", h)
	}
	one := s.version("k1")
	if one == "" || !s.carries(one) {
		t.Errorf("the listener file does not hold the version %q", one)
	}
	files := map[string]os.FileInfo{}
	for _, name := range []string{"bootstrap.json", "lds.json", "cds.json"} {
		files[name], _ = os.Stat(filepath.Join(s.dir, name))
	}
	s.render()
	s.settle()
	for name, was := range files {
		if is, err := os.Stat(filepath.Join(s.dir, name)); err != nil || !os.SameFile(was, is) {
			t.Errorf("a render of the same snapshot replaces %s: %v", name, err)
		}
	}
	if left, _ := os.ReadDir(s.dir); len(left) != len(files) {
		t.Errorf("the directory holds %v", left)
	}
}

// A request that comes while the job runs is of a snapshot that the job may have read already.
// It is neither lost nor made beside that job, whose older snapshot could then land last.
func TestAnOlderSnapshotNeverLandsLater(t *testing.T) {
	s := newSite(t)
	s.issuer.set("k1")
	s.render()
	reads, goes := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	s.issuer.mu.Lock()
	s.issuer.read = func() {
		if first.CompareAndSwap(false, true) {
			close(reads)
			<-goes
		}
	}
	s.issuer.mu.Unlock()
	worked := make(chan error)
	work := func() { _, err := s.jobs.RunDue(t.Context()); worked <- err }
	go work()
	<-reads // the first job has read k1 alone
	s.issuer.set("k1", "k2")
	s.issuer.deny("jti-1")
	s.render()
	go work() // a second worker
	if err := <-worked; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "lds.json")); err == nil {
		t.Error("a second job rendered beside the first")
	}
	close(goes)
	if err := <-worked; err != nil {
		t.Fatal(err)
	}
	s.settle()
	one, two := s.version("k1"), s.version("k2")
	if one == "" || two == "" || one == two || !s.carries(two) || !s.carries("jti-1") {
		t.Errorf("k1 came with %q and k2 with %q, and the listener file holds the older one", one, two)
	}
	if s.serve(two, two); !s.published(one) || !s.published(two) {
		t.Error("the renders are not in the order of their snapshots")
	}
}

func TestPublishedNeedsEveryReplica(t *testing.T) {
	s := newSite(t)
	s.issuer.set("k1")
	s.render()
	s.settle()
	one := s.version("k1")
	expect := func(want bool, when string) {
		t.Helper()
		if s.published(one) != want {
			t.Errorf("published is %t with %s", !want, when)
		}
	}
	expect(false, "no replica")
	s.serve(one)
	expect(true, "the one that is ready on it")
	s.serve(one, "")
	expect(false, "one that names no version")
	s.serve(one, one)
	expect(true, "both on it")
	second := s.replicas[1]
	second.set(func(r *replica) { r.status = http.StatusServiceUnavailable })
	expect(false, "one that answers 503, whose keys nobody knows")
	second.set(func(r *replica) { r.status = http.StatusOK })
	other := conformance.NewAuthority(t)
	for name, pair := range map[string]tls.Certificate{
		"another authority": other.Issue(t, "127.0.0.1", time.Hour), "another host": s.authority.Issue(t, "gateway.example", time.Hour),
		"an end that has passed": s.authority.Issue(t, "127.0.0.1", -time.Hour),
	} {
		second.set(func(r *replica) { r.pair = pair })
		expect(false, "one whose certificate has "+name)
	}
	second.set(func(r *replica) { r.pair = s.authority.Issue(t, "127.0.0.1", time.Hour) })
	expect(true, "both on it again")
	s.dialer.Refuse(s.names[1])
	expect(false, "one that the dialer refuses")
	if open := s.dialer.Inventory(); len(open) != 0 {
		t.Errorf("the read-back leaves %v open", open)
	}
}

// The event of auth reaches the listener file with no other call.
func TestARevokedTokenIsRendered(t *testing.T) {
	s := newSite(t)
	s.issuer.set("k1")
	s.render()
	s.settle()
	s.issuer.deny("jti-1")
	if err := s.emit(tokens.DenylistTopic); err != nil {
		t.Fatal(err)
	}
	if _, err := s.events.RunDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.settle()
	if !s.carries("jti-1") {
		t.Error("the listener file does not hold the revoked token")
	}
	if got, size := s.gauge("aiops_gateway_listener_bytes"), len(s.file("lds.json")); got != float64(size) {
		t.Errorf("the listener file has %d bytes and the gauge says %v", size, got)
	}
}

// Before the first rotation there is nothing to render and nothing to report. Once a listener
// file is there, an empty key set leaves the gateway with keys that were dropped, which is.
func TestAnEmptyKeySet(t *testing.T) {
	s := newSite(t)
	for range 6 {
		s.minute()
	}
	if left, _ := os.ReadDir(s.dir); len(left) != 0 || s.gauge(unserved) != 0 {
		t.Errorf("with no key the directory holds %v and the render is unserved for %v s", left, s.gauge(unserved))
	}
	s.issuer.set("k1")
	s.render()
	s.settle()
	s.serve(s.version("k1"))
	s.minute()
	if got := s.gauge(unserved); got != 0 {
		t.Fatalf("a served render is unserved for %v s", got)
	}
	s.issuer.set()
	s.render()
	s.settle()
	s.minute()
	s.minute()
	if got := s.gauge(unserved); got != 120 {
		t.Errorf("the gateway takes the tokens of a dropped key, and the render is unserved for %v s, want 120", got)
	}
}

// What a replica does not serve is counted from the render on, and a file that is lost or that
// could not be written is there within a minute of when it can be.
func TestTheReadBackFindsWhatDidNotLand(t *testing.T) {
	s := newSite(t)
	s.issuer.set("k1")
	s.render()
	s.settle()
	one := s.version("k1")
	s.serve(one, one)
	s.minute()
	s.issuer.set("k1", "k2")
	s.render()
	s.settle()
	two := s.version("k2")
	s.serve(two, one)
	for i := range 6 {
		s.minute()
		if got := s.gauge(unserved); got != float64(60*(i+1)) {
			t.Fatalf("after %d minutes the render is unserved for %v s", i+1, got)
		}
	}
	s.serve(two, two)
	if s.minute(); s.gauge(unserved) != 0 {
		t.Errorf("a served render is unserved for %v s", s.gauge(unserved))
	}

	aside := s.dir + ".aside"
	if err := os.Rename(s.dir, aside); err != nil {
		t.Fatal(err)
	}
	s.issuer.set("k1", "k2", "k3")
	s.render()
	s.settle()
	if v := s.version("k3"); v != "" {
		t.Errorf("k3 has the version %q of a render that was not written", v)
	}
	if s.minute(); s.gauge(unserved) != 60 {
		t.Errorf("a render that was not written is unserved for %v s", s.gauge(unserved))
	}
	if err := os.Mkdir(s.dir, 0o700); err != nil { // the volume comes back empty
		t.Fatal(err)
	}
	s.minute()
	three := s.version("k3")
	if three == "" || !s.carries(three) {
		t.Error("the render does not land once its directory is there")
	}
	s.serve(three, three)
	s.minute()
	// A replica that lost its files does not come back by itself, and nobody asks for a render.
	for _, name := range []string{"bootstrap.json", "lds.json", "cds.json"} {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	s.serve()
	if s.minute(); !s.carries(three) {
		t.Error("lost files are not written again")
	}

	s.issuer.fail(errors.New("the database does not answer"))
	s.render()
	s.settle()
	if s.serve(three, three); !s.published(three) || s.version("k3") != three {
		t.Error("a render that fails takes the one before it back")
	}
	s.issuer.fail(nil)
	s.minute() // the row asks again
	if s.minute(); s.gauge(unserved) != 0 {
		t.Errorf("the render is unserved for %v s after the failure is over", s.gauge(unserved))
	}
}

// The files name what the compose file mounts and starts: the certificates of ADR-068 decision
// 18 and each service at its port.
func TestTheDefaultsAreThoseOfTheComposeFile(t *testing.T) {
	s := newSite(t)
	s.issuer.set("k1")
	s.render()
	s.settle()
	for _, text := range []string{`"certificate_chain":{"filename":"/etc/gateway-tls/cert.pem"}`, `"private_key":{"filename":"/etc/gateway-tls/key.pem"}`,
		`"trusted_ca":{"filename":"/etc/gateway-tls/edge-ca.pem"}`, `"address":"0.0.0.0","port_value":8443`, `"address":"0.0.0.0","port_value":8444`} {
		if !s.carries(text) {
			t.Errorf("the listener file does not hold %s", text)
		}
	}
	got := map[string]bool{}
	for _, m := range regexp.MustCompile(`"address":"([a-z-]+)","port_value":(\d+)`).FindAllStringSubmatch(s.file("cds.json"), -1) {
		got[m[1]+":"+m[2]] = true
	}
	want := map[string]bool{"kernel:8082": true, "traces-store:4318": true}
	for _, store := range []string{"metrics-store", "logs-store", "traces-store", "profiles-store"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "compose", "config", store+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`http_listen_port: (\d+)`).FindSubmatch(b)
		want[store+":"+string(m[1])] = true
		if store == "traces-store" && !bytes.Contains(b, []byte(`http: {endpoint: "0.0.0.0:4318"`)) {
			t.Error("the traces store takes OTLP on another port")
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("the clusters are %v, want %v", got, want)
	}
}

func TestTheRowRefuses(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"a relative directory":        {"dir": "gateway"},
		"a listener on a name":        {"listen": map[string]any{"internal": "gateway:8444"}},
		"no certificate":              {"tls": map[string]any{"cert": ""}},
		"no authority for the kernel": {"tls": map[string]any{"edgeAuthority": ""}},
		"a store with no address":     {"upstreams": map[string]any{"kernel-edge": "kernel:8082"}},
		"a store that nobody knows": {"upstreams": map[string]any{"kernel-edge": "kernel:8082", "metrics-store": "m:1", "logs-store": "l:1", "traces-store": "t:1",
			"profiles-store": "p:1", "metric-store.query": "q:1"}},
		"no replica":                  {"replicas": []any{}},
		"a replica with no port":      {"replicas": []any{"gateway"}},
		"an authority that is none":   {"ca": "/etc/gateway-tls/cert.pem"},
		"no cache":                    {"cacheSize": 0},
		"a ConfigMap of no namespace": {"configMap": map[string]any{"name": "gateway-files"}},
		"an API server in clear":      {"configMap": map[string]any{"name": "a", "namespace": "b", "server": "http://api"}},
	} {
		if _, err := gatewayrenderer.Plugin.Decode(cfg); err == nil {
			t.Errorf("the row takes %s", name)
		}
	}
	if _, err := gatewayrenderer.Plugin.Decode(nil); err != nil {
		t.Errorf("the row refuses its defaults: %v", err)
	}
}
