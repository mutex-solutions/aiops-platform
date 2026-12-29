// SPDX-License-Identifier: Apache-2.0

package render

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
)

// binary returns the pinned proxy, the register entry gateway-proxy. The target gateway-suite
// of the Makefile fetches it by its SHA-256 and fails on a skip.
func binary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("AIOPS_GATEWAY_BIN")
	if bin == "" {
		t.Skip("AIOPS_GATEWAY_BIN is unset; make gateway-suite sets it to the pinned proxy")
	}
	return bin
}

// proxy is a running proxy on the files of dir.
type proxy struct {
	in     Input
	bin    string
	log    string
	client *http.Client
	cmd    *exec.Cmd
	done   chan struct{}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// certificate writes a certificate for the loopback address and its key.
func certificate(t *testing.T, dir string) (cert, key string, pool *x509.CertPool) {
	t.Helper()
	authority := conformance.NewAuthority(t)
	cert, key, pool = filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), x509.NewCertPool()
	putPair(t, cert, key, authority.Issue(t, "127.0.0.1", time.Hour))
	pool.AddCert(authority.Leaf)
	return cert, key, pool
}

func putPair(t *testing.T, cert, key string, pair tls.Certificate) {
	t.Helper()
	pkcs8, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	put(t, key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	put(t, cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
}

// put writes a file as the row does: a temporary file and a rename.
func put(t *testing.T, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(name+".tmp", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		t.Fatal(err)
	}
}

// launch starts the proxy on the files of in, which edit may change first, and waits until it
// serves them.
func launch(t *testing.T, in Input, edit func(*Input)) *proxy {
	t.Helper()
	p := prepare(t, in, edit)
	version := p.write(t, p.in).Version
	p.run(t)
	p.serves(t, version)
	return p
}

// prepare makes the directory and the bootstrap of a proxy that is not started.
func prepare(t *testing.T, in Input, edit func(*Input)) *proxy {
	t.Helper()
	bin := binary(t)
	dir := t.TempDir()
	cert, key, pool := certificate(t, t.TempDir())
	in.Dir, in.Node = dir, "gateway-test"
	in.Listeners.Public, in.Listeners.Internal, in.Listeners.Cert, in.Listeners.Key = freeAddr(t), freeAddr(t), cert, key
	if edit != nil {
		edit(&in)
	}
	p := &proxy{in: in, bin: bin, log: filepath.Join(t.TempDir(), "log"), done: make(chan struct{}),
		client: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}}
	f, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, BootstrapFile), f.Bootstrap)
	return p
}

func (p *proxy) run(t *testing.T) {
	t.Helper()
	out, err := os.Create(p.log)
	if err != nil {
		t.Fatal(err)
	}
	p.cmd = exec.Command(p.bin, append(Args(p.in.Dir), "--concurrency", "2", "--disable-hot-restart", "--log-level", "warning")...)
	p.cmd.Stdout, p.cmd.Stderr = out, out
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { defer close(p.done); _ = p.cmd.Wait(); out.Close() }()
	t.Cleanup(func() {
		p.client.CloseIdleConnections()
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
		if t.Failed() {
			t.Logf("the log of the proxy:\n%s", p.logged(t))
		}
	})
}

func (p *proxy) logged(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(p.log)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// write renders in and replaces the cluster and the listener file, the clusters first since the
// routes name them.
func (p *proxy) write(t *testing.T, in Input) Files {
	t.Helper()
	f, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(in.Dir, ClusterFile), f.Cluster)
	put(t, filepath.Join(in.Dir, ListenerFile), f.Listener)
	return f
}

// version is what /ready answers; empty while it does not.
func (p *proxy) version() string {
	resp, err := p.client.Get("https://" + p.in.Listeners.Internal + "/ready")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	return string(b)
}

// eventually fails unless ok turns true within ten seconds, the bound of 04 §4.1.
func (p *proxy) eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		select {
		case <-p.done:
			t.Fatalf("%s: the proxy ended", what)
		default:
		}
		if time.Now().After(end) {
			t.Fatalf("%s: not within ten seconds", what)
		}
	}
}

func (p *proxy) serves(t *testing.T, version string) {
	t.Helper()
	p.eventually(t, "the version "+version, func() bool { p.client.CloseIdleConnections(); return p.version() == version })
}

// input is the render of what the suite asks for.
func input(c conformance.Config, authority string) Input {
	return Input{Routes: Table(), JWKS: c.JWKS, AdminJWKS: c.AdminJWKS, Issuer: c.Issuer, AdminIssuer: c.AdminIssuer,
		Denylist: c.Denylist, Upstreams: c.Upstreams, EdgeAuthority: authority, CacheSize: 1000, AuthRate: c.AuthRate}
}

// The suite of the definition runs on the pinned proxy with the files that Render writes.
func TestGatewaySuite(t *testing.T) {
	binary(t)
	conformance.Proxy(t, contract(), func(t *testing.T, c conformance.Config) *conformance.Endpoint {
		authority := filepath.Join(t.TempDir(), "edge-ca.pem")
		put(t, authority, c.EdgeAuthority)
		p := launch(t, input(c, authority), nil)
		return &conformance.Endpoint{Public: "https://" + p.in.Listeners.Public, Internal: "https://" + p.in.Listeners.Internal, Client: p.client,
			Apply: func(c conformance.Config) {
				in := input(c, authority)
				in.Dir, in.Node, in.Listeners = p.in.Dir, p.in.Node, p.in.Listeners
				p.write(t, in)
			}}
	})
}

// fixture is the input of one token issuer with an upstream that answers 200.
func fixture(t *testing.T) (Input, *conformance.Signer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entries := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		fmt.Fprint(w, strings.TrimSpace(entries[len(entries)-1]))
	}))
	t.Cleanup(srv.Close)
	key, addr := conformance.NewSigner(t, "key-1"), srv.Listener.Addr().String()
	authority := conformance.NewAuthority(t)
	edge, _ := kernelEdge(t, "127.0.0.1", authority.Issue(t, "127.0.0.1", time.Hour), srv.Config.Handler)
	ca := filepath.Join(t.TempDir(), "edge-ca.pem")
	put(t, ca, authority.PEM())
	return Input{Routes: Table(), Issuer: "https://edge.example.net", AdminIssuer: "https://admin.example.net",
		JWKS: conformance.JWKS(key), AdminJWKS: conformance.JWKS(conformance.NewSigner(t, "admin-1")),
		Upstreams:     map[string]string{"metrics-store": addr, "logs-store": addr, "traces-store": addr, "profiles-store": addr, Edge: edge},
		EdgeAuthority: ca,
		CacheSize:     1000, AuthRate: 1000}, key
}

// kernelEdge starts a server on the address host that shows pair, which show replaces for the
// connections that come after it, and returns its address.
func kernelEdge(t *testing.T, host string, pair tls.Certificate, h http.Handler) (addr string, show func(tls.Certificate)) {
	t.Helper()
	var shown atomic.Pointer[tls.Certificate]
	shown.Store(&pair)
	srv := httptest.NewUnstartedServer(h)
	srv.Listener.Close()
	var err error
	if srv.Listener, err = net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
		t.Fatal(err)
	}
	srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return &tls.Config{Certificates: []tls.Certificate{*shown.Load()}}, nil
	}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), func(c tls.Certificate) { shown.Store(&c); srv.CloseClientConnections() }
}

// enrol sends a request that goes to Edge and returns its status.
func (p *proxy) enrol(t *testing.T) int {
	t.Helper()
	resp, err := p.client.Post("https://"+p.in.Listeners.Public+"/v1/enrol", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// query sends one query of the public listener with a token of key and returns the status and
// whether the connection stays open.
func (p *proxy) query(t *testing.T, key *conformance.Signer) (int, bool) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+p.in.Listeners.Public+"/prometheus/api/v1/labels", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key.Sign(conformance.TokenOf(p.in.Issuer, "tenant-a", "metrics:read")))
	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, !resp.Close
}

// stat reads a counter of the admin interface.
func (p *proxy) stat(t *testing.T, name string) int {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/stats?filter=^%s$", p.in.Admin, regexp.QuoteMeta(name)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	_, value, _ := strings.Cut(strings.TrimSpace(string(b)), ": ")
	n, err := strconv.Atoi(value)
	if err != nil {
		t.Fatalf("the stat %s is %q", name, b)
	}
	return n
}

// A person sees a page at /, with no token, and nothing at any other path of no route.
func TestTheProxyShowsThePage(t *testing.T) {
	in, _ := fixture(t)
	in.Release = "0.2.0"
	p := launch(t, in, nil)
	for call, want := range map[string]int{"GET /": 200, "GET /?a=b": 200, "HEAD /": 200, "POST /": 404, "GET /index.html": 404, "GET /ui/": 404} {
		method, path, _ := strings.Cut(call, " ")
		req, err := http.NewRequestWithContext(t.Context(), method, "https://"+p.in.Listeners.Public+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := p.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != want {
			t.Errorf("%s: %d, %v, want %d", call, resp.StatusCode, err, want)
		}
		if kind := resp.Header.Get("Content-Type"); want == 200 && kind != "text/html; charset=utf-8" || strings.Contains(string(b), "Version 0.2.0") != (want == 200 && method == "GET") {
			t.Errorf("%s: %q as %q", call, b, kind)
		}
	}
}

func withAdmin(t *testing.T) func(*Input) {
	return func(in *Input) {
		_, port, _ := net.SplitHostPort(freeAddr(t))
		in.Admin, _ = strconv.Atoi(port)
	}
}

// A replica with no listener file does not start, and one whose file is refused starts and is
// not ready until a good one lands.
func TestNotReadyWithoutAListener(t *testing.T) {
	in, key := fixture(t)
	none := prepare(t, in, nil)
	none.run(t)
	select {
	case <-none.done:
	case <-time.After(10 * time.Second):
		t.Error("the proxy runs with no listener file")
	}
	p := prepare(t, in, withAdmin(t))
	f := p.write(t, p.in)
	put(t, filepath.Join(p.in.Dir, ListenerFile), bytes.ReplaceAll(f.Listener, []byte(`"suppress_envoy_headers":true`), []byte(`"suppress_envoy_headers":7`)))
	p.run(t)
	p.eventually(t, "the start of the proxy", func() bool {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/ready", p.in.Admin))
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	for range 25 {
		if v := p.version(); v != "" {
			t.Fatalf("/ready answers %q on a listener file that is refused", v)
		}
		time.Sleep(20 * time.Millisecond)
	}
	put(t, filepath.Join(p.in.Dir, ListenerFile), f.Listener)
	p.serves(t, f.Version)
	if code, _ := p.query(t, key); code != http.StatusOK {
		t.Errorf("a query on the ready proxy: %d", code)
	}
}

// The proxy says nothing of a file that it takes: no field is deprecated and none is refused.
func TestTheProxyTakesEveryFieldInSilence(t *testing.T) {
	in, _ := fixture(t)
	in.Denylist = []string{"a", "b"}
	p := launch(t, in, func(in *Input) { withAdmin(t)(in); in.Listeners.ProxyProtocol = true })
	for _, l := range strings.Split(p.logged(t), "\n") {
		// The overload manager bounds connections and heap; a deployment sizes it.
		if (strings.Contains(l, "[warning]") || strings.Contains(l, "[error]")) && !strings.Contains(l, "global_downstream_max_connections") {
			t.Error(l)
		}
	}
	for _, name := range []string{"listener_manager.lds.update_rejected", "cluster_manager.cds.update_rejected"} {
		if n := p.stat(t, name); n != 0 {
			t.Errorf("%s = %d", name, n)
		}
	}
}

// A refused file leaves the version, the listeners and the clusters as they were, and a refused
// public listener leaves the version too, or a key would sign that it does not know.
func TestABadListenerKeepsThePrevious(t *testing.T) {
	in, key := fixture(t)
	p := launch(t, in, withAdmin(t))
	good, err := Render(p.in)
	if err != nil {
		t.Fatal(err)
	}
	other := p.in
	other.Denylist = []string{"revoked"}
	next, err := Render(other)
	if err != nil {
		t.Fatal(err)
	}
	other.Listeners.Cert = filepath.Join(t.TempDir(), "no-such.crt")
	noCert, err := Render(other)
	if err != nil {
		t.Fatal(err)
	}
	other.Listeners.Cert, other.EdgeAuthority = p.in.Listeners.Cert, filepath.Join(t.TempDir(), "no-such-ca.pem")
	noAuthority, err := Render(other)
	if err != nil {
		t.Fatal(err)
	}
	broken := bytes.ReplaceAll(next.Listener, []byte(`"regex":"/loki/api/v1/label/[^/]+/values"`), []byte(`"regex":"("`))
	if bytes.Equal(broken, next.Listener) {
		t.Fatal("the render holds no such route")
	}
	for name, file := range map[string][]byte{
		"no JSON": []byte("{"), "an unknown field": bytes.ReplaceAll(next.Listener, []byte(`"require_expiration"`), []byte(`"requires_expiration"`)),
		"a certificate that is not there": noCert.Listener, "an authority that is not there": noAuthority.Listener, "a public route that is wrong": broken,
	} {
		// The first counts a file that is no listener, the second one that is no file of its form.
		refusals := func() int {
			return p.stat(t, "listener_manager.lds.update_rejected") + p.stat(t, "listener_manager.lds.update_failure")
		}
		before := refusals()
		put(t, filepath.Join(p.in.Dir, ListenerFile), file)
		p.eventually(t, "the refusal of "+name, func() bool { return refusals() > before })
		for range 10 {
			p.client.CloseIdleConnections()
			if v := p.version(); v != good.Version {
				t.Fatalf("%s: /ready answers %q, want the previous version", name, v)
			}
			if code, _ := p.query(t, key); code != http.StatusOK {
				t.Fatalf("%s: a query on the previous listener: %d", name, code)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	put(t, filepath.Join(p.in.Dir, ListenerFile), next.Listener)
	p.serves(t, next.Version)
}

// A render that comes while the authority of kernel-edge does not read is refused whole, whatever it
// changes, so /ready shows no version whose cluster the proxy did not take. The proxy keeps each
// filter chain whose bytes stay, so the chain that names the authority has to change with every render.
func TestABadAuthorityRefusesEveryRender(t *testing.T) {
	in, key := fixture(t)
	p := launch(t, in, withAdmin(t))
	good, err := Render(p.in)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := os.ReadFile(p.in.EdgeAuthority)
	if err != nil {
		t.Fatal(err)
	}
	put(t, p.in.EdgeAuthority, []byte("not a certificate"))
	for name, change := range map[string]func(*Input){
		"the denylist":               func(in *Input) { in.Denylist = []string{"revoked"} },
		"the keys of admins":         func(in *Input) { in.AdminJWKS = conformance.JWKS(conformance.NewSigner(t, "admin-next")) },
		"the address of kernel-edge": func(in *Input) { in.Upstreams = maps.Clone(in.Upstreams); in.Upstreams[Edge] = "127.0.0.1:9" },
		"the keys of agents":         func(in *Input) { in.JWKS = conformance.JWKS(key, conformance.NewSigner(t, "next")) },
	} {
		next := p.in
		change(&next)
		before := p.stat(t, "listener_manager.lds.update_rejected")
		clusters := p.stat(t, "cluster_manager.cds.update_rejected")
		p.write(t, next)
		p.eventually(t, "the refusal of the cluster", func() bool { return p.stat(t, "cluster_manager.cds.update_rejected") > clusters })
		for end := time.Now().Add(5 * time.Second); p.stat(t, "listener_manager.lds.update_rejected") == before && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		}
		p.client.CloseIdleConnections()
		if v := p.version(); v != good.Version {
			t.Errorf("a render that changes %s over an authority that does not read: /ready answers %q, want the version before, %q", name, v, good.Version)
		}
	}
	put(t, p.in.EdgeAuthority, authority)
	p.in.Denylist = []string{"revoked"}
	p.serves(t, p.write(t, p.in).Version)
}

// Once /ready answers with the render of a key, the public listener takes that key on a new
// connection. A connection that is idle through the replace may refuse one request, and closes
// with that answer.
func TestANewKeyWorksInsideTenSeconds(t *testing.T) {
	in, key := fixture(t)
	p := launch(t, in, nil)
	keys := []*conformance.Signer{key}
	for i := range 5 {
		if code, open := p.query(t, key); code != http.StatusOK || !open {
			t.Fatalf("a query before the rotation: %d, kept %t", code, open)
		}
		next := conformance.NewSigner(t, fmt.Sprintf("key-%d", i+2))
		keys = append(keys, next)
		p.in.JWKS = conformance.JWKS(keys...)
		version, internal := p.write(t, p.in).Version, *p
		tr := p.client.Transport.(*http.Transport).Clone()
		tr.DisableKeepAlives = true
		internal.client = &http.Client{Transport: tr}
		internal.eventually(t, "the version of the key", func() bool { return internal.version() == version })
		if _, open := p.query(t, next); open {
			t.Error("a connection from before the replace stays open after an answer")
		}
		if code, _ := p.query(t, next); code != http.StatusOK {
			t.Errorf("a token of the new key once the version is out: %d", code)
		}
		if code, _ := p.query(t, key); code != http.StatusOK {
			t.Errorf("a token of the old key: %d", code)
		}
	}
}

// Behind a load balancer the address is that of the PROXY header, and a connection without one
// is refused.
func TestTheClientAddressOfTheProxyProtocol(t *testing.T) {
	in, _ := fixture(t)
	p := launch(t, in, func(in *Input) { in.Listeners.ProxyProtocol = true })
	enrol := func(preface string) (string, error) {
		tr := p.client.Transport.(*http.Transport).Clone()
		tr.DisableKeepAlives = true
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err == nil {
				_, err = io.WriteString(c, preface)
			}
			return c, err
		}
		resp, err := (&http.Client{Transport: tr, Timeout: 20 * time.Second}).Post("https://"+p.in.Listeners.Public+"/v1/enrol", "application/json", nil)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}
	if got, err := enrol("PROXY TCP4 198.51.100.7 203.0.113.1 40000 443\r\n"); err != nil || got != "198.51.100.7" {
		t.Errorf("the address of the client = %q, %v; want that of the header", got, err)
	}
	if got, err := enrol(""); err == nil {
		t.Errorf("a connection without the header is answered %q", got)
	}
}

// The query clients speak HTTP/2, the writers of the agents HTTP/1.1, which the suite runs on.
func TestThePublicListenerSpeaksHTTP2(t *testing.T) {
	in, key := fixture(t)
	p := launch(t, in, nil)
	tr := p.client.Transport.(*http.Transport).Clone()
	tr.ForceAttemptHTTP2 = true
	p.client = &http.Client{Transport: tr, Timeout: 20 * time.Second}
	for token, want := range map[string]int{
		key.Sign(conformance.TokenOf(p.in.Issuer, "tenant-a", "metrics:read")): http.StatusOK,
		key.Sign(conformance.TokenOf(p.in.Issuer, "tenant-a", "logs:read")):    http.StatusForbidden,
		"": http.StatusUnauthorized,
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+p.in.Listeners.Public+"/prometheus/api/v1/labels", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := p.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.ProtoMajor != 2 || resp.StatusCode != want {
			t.Errorf("%s %d, want HTTP/2 and %d", resp.Proto, resp.StatusCode, want)
		}
	}
}

// Admin tokens cross the internal listener, so it speaks TLS as the public one does, and a
// plain connection is answered nothing (ADR-068 decision 18).
func TestTheInternalListenerTakesNoPlainConnection(t *testing.T) {
	in, _ := fixture(t)
	p := launch(t, in, nil) // which reads /ready over TLS
	for _, addr := range []string{p.in.Listeners.Internal, p.in.Listeners.Public} {
		if resp, err := p.client.Get("http://" + addr + "/ready"); err == nil {
			resp.Body.Close()
			t.Errorf("a plain connection to %s is answered %d", addr, resp.StatusCode)
		}
	}
	stranger := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()}}}
	if resp, err := stranger.Get("https://" + p.in.Listeners.Internal + "/ready"); err == nil {
		resp.Body.Close()
		t.Error("the internal listener shows the certificate of another authority")
	}
}

// Client secrets and bootstrap tokens cross the hop to kernel-edge, so the proxy sends none to
// a peer that shows no certificate (ADR-068 decision 18).
func TestAPlainKernelEdgeGetsNoRequest(t *testing.T) {
	in, _ := fixture(t)
	var calls atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(plain.Close)
	in.Upstreams[Edge] = plain.Listener.Addr().String()
	p := launch(t, in, nil)
	if code := p.enrol(t); code != http.StatusServiceUnavailable || calls.Load() != 0 {
		t.Errorf("an enrolment over a plain hop: %d after %d calls, want 503 after none", code, calls.Load())
	}
}

// In a deployment kernel-edge has a name: the proxy asks for it and takes a certificate of that
// name alone.
func TestTheNameOfKernelEdgeIsChecked(t *testing.T) {
	in, _ := fixture(t)
	authority, asked := conformance.NewAuthority(t), atomic.Value{}
	put(t, in.EdgeAuthority, authority.PEM())
	at, err := net.LookupHost("localhost")
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1"
	if slices.Contains(at, "::1") { // the proxy takes this one first
		host = "::1"
	}
	addr, show := kernelEdge(t, host, authority.Issue(t, "localhost", time.Hour), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked.Store(r.TLS.ServerName) }))
	_, port, _ := net.SplitHostPort(addr)
	in.Upstreams[Edge] = net.JoinHostPort("localhost", port)
	p := launch(t, in, nil)
	if code := p.enrol(t); code != http.StatusOK || asked.Load() != "localhost" {
		t.Errorf("an enrolment at the name of the certificate: %d, asked for %v", code, asked.Load())
	}
	for _, host := range []string{"kernel", "127.0.0.1"} {
		show(authority.Issue(t, host, time.Hour))
		if code := p.enrol(t); code != http.StatusServiceUnavailable {
			t.Errorf("an enrolment at localhost with a certificate of %s: %d, want 503", host, code)
		}
	}
}

// A renewed certificate of the listeners and a renewed authority of kernel-edge are read with
// the next listener file and with no restart, and a call that waits for kernel-edge meanwhile
// is answered (ADR-068 decision 19).
func TestTheNextListenerFileBringsRenewedCertificates(t *testing.T) {
	in, _ := fixture(t)
	began, release := make(chan struct{}, 1), make(chan struct{})
	before, after := conformance.NewAuthority(t), conformance.NewAuthority(t)
	put(t, in.EdgeAuthority, before.PEM())
	addr, show := kernelEdge(t, "127.0.0.1", before.Issue(t, "127.0.0.1", time.Hour), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			began <- struct{}{}
			<-release
		}
	}))
	in.Upstreams[Edge] = addr
	p := launch(t, in, nil)
	if code := p.enrol(t); code != http.StatusOK {
		t.Fatalf("an enrolment before the renewal: %d", code)
	}
	slow := make(chan string, 1)
	go func() {
		resp, err := p.client.Post("https://"+p.in.Listeners.Public+"/oauth2/token", "", nil)
		if err != nil {
			slow <- err.Error()
			return
		}
		resp.Body.Close()
		slow <- resp.Status
	}()
	<-began

	// The authority of a renewal takes both, as prepare.sh writes it.
	put(t, p.in.EdgeAuthority, append(after.PEM(), before.PEM()...))
	gateway, pool := conformance.NewAuthority(t), x509.NewCertPool()
	pool.AddCert(gateway.Leaf)
	putPair(t, p.in.Listeners.Cert, p.in.Listeners.Key, gateway.Issue(t, "127.0.0.1", time.Hour))
	old := p.client
	p.client = &http.Client{Timeout: old.Timeout, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	p.in.Denylist = []string{"revoked"}
	p.serves(t, p.write(t, p.in).Version) // on the renewed certificate of the internal listener
	if code := p.enrol(t); code != http.StatusOK {
		t.Errorf("an enrolment with the certificate of kernel-edge from before: %d", code)
	}
	close(release)
	if got := <-slow; got != "200 OK" {
		t.Errorf("the call that waited through the renewal: %s", got)
	}
	show(after.Issue(t, "127.0.0.1", time.Hour))
	if code := p.enrol(t); code != http.StatusOK {
		t.Errorf("an enrolment with the renewed certificate of kernel-edge: %d", code)
	}
}

// The files that prepare.sh writes for the dev compose file serve both hops of the pinned proxy
// before and after a renewal: agents and the kernel, which trusted the authority of the site once,
// take the certificate of the listeners, and the proxy takes that of the kernel at its name there.
func TestTheProxyRunsOnTheCertificatesOfTheComposeSite(t *testing.T) {
	binary(t)
	dir := t.TempDir()
	home, state := filepath.Join(dir, "home"), filepath.Join(dir, "state")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "bootstrap.sql"), nil)
	put(t, filepath.Join(dir, "id"), []byte("#!/bin/sh\necho 1000\n")) // it refuses root
	if err := os.Chmod(filepath.Join(dir, "id"), 0o755); err != nil {
		t.Fatal(err)
	}
	prepareSite := func() {
		cmd := exec.Command("sh", "../../../../deploy/compose/prepare.sh", "--home", home, "--state", state, "--bootstrap", filepath.Join(dir, "bootstrap.sql"),
			"--image", "registry.example/site/aiops@sha256:"+strings.Repeat("ab", 32))
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
	}
	kernel := func() tls.Certificate {
		pair, err := tls.LoadX509KeyPair(filepath.Join(state, "refs/edge-cert"), filepath.Join(state, "refs/edge-key"))
		if err != nil {
			t.Fatal(err)
		}
		return pair
	}
	prepareSite()
	in, _ := fixture(t)
	addr, show := kernelEdge(t, "127.0.0.1", kernel(), http.NotFoundHandler())
	_, port, _ := net.SplitHostPort(addr)
	in.Upstreams[Edge] = net.JoinHostPort("kernel", port)
	p := prepare(t, in, func(in *Input) {
		in.Listeners.Cert, in.Listeners.Key, in.EdgeAuthority = filepath.Join(state, "tls/cert.pem"), filepath.Join(state, "tls/key.pem"), filepath.Join(state, "tls/edge-ca.pem")
	})
	authority, err := os.ReadFile(filepath.Join(state, "tls/ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	trusted := x509.NewCertPool()
	trusted.AppendCertsFromPEM(authority)
	// The name kernel is one of the compose network, so the address stands for it here.
	write := func() string {
		f, err := Render(p.in)
		if err != nil {
			t.Fatal(err)
		}
		here := bytes.Replace(f.Cluster, []byte(`"address":"kernel"`), []byte(`"address":"127.0.0.1"`), 1)
		if bytes.Equal(here, f.Cluster) {
			t.Fatal("the cluster file does not name the kernel")
		}
		put(t, filepath.Join(p.in.Dir, ClusterFile), here)
		put(t, filepath.Join(p.in.Dir, ListenerFile), f.Listener)
		// A client of its own for each version, on a connection of its own.
		p.client = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted}}}
		return f.Version
	}
	version := write()
	p.run(t)
	p.serves(t, version)
	if code := p.enrol(t); code != http.StatusNotFound {
		t.Errorf("an enrolment on the first certificates: %d, want the 404 of the kernel", code)
	}

	for _, f := range []string{"tls/cert.pem", "tls/edge-ca.pem"} { // each is made again
		if err := os.Remove(filepath.Join(state, f)); err != nil {
			t.Fatal(err)
		}
	}
	prepareSite()
	p.in.Denylist = []string{"revoked"}
	p.serves(t, write())
	for _, when := range []string{"before", "after"} {
		if code := p.enrol(t); code != http.StatusNotFound {
			t.Errorf("an enrolment %s the kernel shows its renewed certificate: %d, want its 404", when, code)
		}
		show(kernel())
	}
}
