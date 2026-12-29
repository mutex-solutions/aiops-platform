// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Config is what a case asks of the gateway, in the words of the definition.
type Config struct {
	Issuer, AdminIssuer string
	JWKS, AdminJWKS     []byte
	// Denylist holds the jti of each revoked token.
	Denylist []string
	// Upstreams maps each component of the table to the host:port that serves it.
	Upstreams map[string]string
	// EdgeAuthority is the PEM of the authority of the certificate that the component of the
	// Fleet and Auth routes shows. The other components speak plain HTTP.
	EdgeAuthority []byte
	// AuthRate is how many requests a second a replica lets through to a route of the auth
	// group that is guarded against a flood.
	AuthRate int
}

// Endpoint is a running gateway of one replica.
type Endpoint struct {
	// Public and Internal are the base URLs of the two listeners, both https.
	Public, Internal string
	// Client trusts the certificates of the two listeners.
	Client *http.Client
	// Apply replaces the configuration of the running gateway and returns once it is written.
	Apply func(Config)
}

// Start renders c with the provider under test and starts the gateway on it, with one
// replica. It returns once the gateway is ready and stops it when the test ends.
type Start func(t *testing.T, c Config) *Endpoint

// Table is the route table that the gateway is held to. The caller writes it from
// 04-c3-agent-fleet-gateway.md §4.1 and never reads it from the renderer: the paths are those
// of the upstreams, and a suite names none (ADR-054 decision 15).
type Table struct {
	Routes []Route
	// Outside are requests of no route, which reach no upstream whatever the token.
	Outside []Route
	// Steering are headers by which a peer that the proxy under test trusts has it retry for
	// the status 429, end a call after less than a second or learn that it is trusted. The
	// caller names them, as they are those of its proxy.
	Steering http.Header
}

// Kind is a group of the table by the rules that hold for it.
type Kind string

// Each kind has a route in every table.
const (
	Write Kind = "write" // 401 and 403 of the gateway are 503 with Retry-After
	Read  Kind = "read"  // a token of the scope admin may name several tenants
	Rules Kind = "rules"
	Fleet Kind = "fleet" // the token is forwarded
	Auth  Kind = "auth"  // no token and no tenant; a POST is guarded against a flood
	Admin Kind = "admin" // the internal listener, the admin issuer and the prefix /admin/<backend>
)

// Route is one request of the table.
type Route struct {
	Kind         Kind
	Method, Path string
	// Upstream is the component that answers, and Scope the scope that the token needs.
	Upstream, Scope string
	// Limit is the largest declared body, 0 when the gateway has none.
	Limit int64
}

const mib = 1 << 20

const (
	issuer, adminIssuer = "https://edge.example.net", "https://admin.example.net"
	tenant              = "tenant-a"
	header              = "X-Scope-OrgID"
	// landed bounds how long a replaced configuration takes to serve (04 §4.1).
	landed = 10 * time.Second
)

// call is one request as an upstream saw it.
type call struct {
	component string
	req       *http.Request
	body      int64
}

// site is the gateway with the upstreams behind it.
type site struct {
	*Endpoint
	table      Table
	cfg        Config
	key, admin *Signer
	revoked    string // the jti of a revoked token
	edge       *httptest.Server
	shown      tls.Certificate // of edge
	mu         sync.Mutex
	calls      []call
	answer     http.HandlerFunc // of every upstream; nil reads the body and answers 200
}

// Proxy runs the suite of the HTTP behaviour on the gateway that start starts.
func Proxy(t *testing.T, table Table, start Start) {
	s := &site{table: table, key: NewSigner(t, "key-1"), admin: NewSigner(t, "admin-1"), revoked: "revoked-1"}
	s.cfg = Config{Issuer: issuer, AdminIssuer: adminIssuer, JWKS: JWKS(s.key), AdminJWKS: JWKS(s.admin),
		Denylist: []string{s.revoked, "revoked-2"}, Upstreams: map[string]string{}, AuthRate: 100000}
	if len(table.Steering) == 0 {
		t.Fatal("the table names no header that steers the proxy")
	}
	for _, k := range []Kind{Write, Read, Rules, Fleet, Auth, Admin} {
		if s.first(k).Path == "" {
			t.Fatalf("the table has no route of the kind %s", k)
		}
	}
	authority := NewAuthority(t)
	s.cfg.EdgeAuthority, s.shown = authority.PEM(), authority.Issue(t, "127.0.0.1", time.Hour)
	for _, r := range table.Routes {
		c := r.Upstream
		if s.cfg.Upstreams[c] != "" {
			continue
		}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serve(c, w, r) }))
		if r.Kind == Fleet || r.Kind == Auth {
			s.edge, srv.TLS = srv, &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
				s.mu.Lock()
				defer s.mu.Unlock()
				return &tls.Config{Certificates: []tls.Certificate{s.shown}}, nil
			}}
			srv.StartTLS()
		} else {
			srv.Start()
		}
		t.Cleanup(srv.Close)
		s.cfg.Upstreams[c] = srv.Listener.Addr().String()
	}
	s.Endpoint = start(t, s.cfg)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *site)
	}{
		{"each route reaches its component with the tenant of the token", routes},
		{"a token that does not verify is refused", unverified},
		{"a token of another scope is refused", scopes},
		{"a revoked token is refused", revoked},
		{"a pipe in orgid is refused but on a query of an admin", pipes},
		{"a token with no orgid is refused", noTenant},
		{"a client sends no tenant", clientTenant},
		{"a declared body over the limit is 413 behind the token", oversize},
		{"a body with no declared length passes", undeclared},
		{"a body streams through", streams},
		{"a refusal of an upstream and its Retry-After arrive unchanged", unchanged},
		{"the last forwarded address is the one that the gateway saw", forwarded},
		{"a client steers no retry and no timeout", steered},
		{"a path outside the table reaches no upstream", outside},
		{"each listener takes its own issuer and routes", listeners},
		{"a plain connection is refused", plain},
		{"a certificate of the edge that does not verify gets no request", impostors(authority)},
		{"a new key is taken within ten seconds and the old one still is", rotation},
		{"a flood of the auth routes is refused", flood},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, s) })
	}
}

func (s *site) serve(component string, w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	answer := s.answer
	s.mu.Unlock()
	if answer != nil {
		s.saw(call{component, r, 0}) // before the client has its answer
		answer(w, r)
		return
	}
	n, _ := io.Copy(io.Discard, r.Body)
	s.saw(call{component, r, n})
	fmt.Fprint(w, component)
}

func (s *site) saw(c call) { s.mu.Lock(); defer s.mu.Unlock(); s.calls = append(s.calls, c) }

// answers has every upstream answer with h until the test ends.
func (s *site) answers(t *testing.T, h http.HandlerFunc) {
	set := func(h http.HandlerFunc) { s.mu.Lock(); defer s.mu.Unlock(); s.answer = h }
	set(h)
	t.Cleanup(func() { set(nil) })
}

// claims are those of a token that r takes, and signer the key of its issuer.
func (s *site) claims(r Route) (Claims, *Signer) {
	if r.Kind == Admin {
		return TokenOf(adminIssuer, tenant, r.Scope), s.admin
	}
	return TokenOf(issuer, tenant, "other "+r.Scope), s.key
}

func (s *site) good(r Route) string {
	if r.Kind == Auth {
		return ""
	}
	c, k := s.claims(r)
	return k.Sign(c)
}

func (s *site) request(ctx context.Context, t *testing.T, r Route, token string, body io.Reader) *http.Request {
	t.Helper()
	base := s.Public
	if r.Kind == Admin {
		base = s.Internal
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, base+r.Path, body)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

// do sends req and returns the answer and the requests that reached an upstream by then.
func (s *site) do(t *testing.T, req *http.Request) (*http.Response, []call) {
	t.Helper()
	s.mu.Lock()
	s.calls = nil
	s.mu.Unlock()
	resp, err := s.Client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: the answer: %v", req.Method, req.URL.Path, err)
	}
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	s.mu.Lock()
	defer s.mu.Unlock()
	return resp, slices.Clone(s.calls)
}

// refused fails unless the gateway answers a request on r with token as it answers code: a
// write route gives 503 with Retry-After in its place, and nothing reaches an upstream.
func (s *site) refused(t *testing.T, r Route, token string, code int, why string) {
	t.Helper()
	s.refusedReq(t, r, s.request(t.Context(), t, r, token, nil), code, why)
}

func (s *site) refusedReq(t *testing.T, r Route, req *http.Request, code int, why string) {
	t.Helper()
	resp, calls := s.do(t, req)
	if r.Kind == Write {
		code = http.StatusServiceUnavailable
		if resp.Header.Get("Retry-After") == "" {
			t.Errorf("%s %s with %s: no Retry-After", r.Method, r.Path, why)
		}
	}
	if resp.StatusCode != code || len(calls) != 0 {
		t.Errorf("%s %s with %s: %d with %d calls of an upstream, want %d with none", r.Method, r.Path, why, resp.StatusCode, len(calls), code)
	}
}

// passes fails unless the request reaches the component of r alone and is answered 200.
func (s *site) passes(t *testing.T, r Route, req *http.Request, why string) *call {
	t.Helper()
	resp, calls := s.do(t, req)
	if resp.StatusCode != http.StatusOK || len(calls) != 1 || calls[0].component != r.Upstream {
		var got []string
		for _, c := range calls {
			got = append(got, c.component)
		}
		t.Errorf("%s %s %s: %d from %q, want 200 from %s", r.Method, r.Path, why, resp.StatusCode, got, r.Upstream)
		return nil
	}
	return &calls[0]
}

// guarded are the routes that take a token.
func (s *site) guarded() []Route {
	return slices.DeleteFunc(slices.Clone(s.table.Routes), func(r Route) bool { return r.Kind == Auth })
}

// first is the first route of the kind k.
func (s *site) first(k Kind) (r Route) {
	if i := slices.IndexFunc(s.table.Routes, func(r Route) bool { return r.Kind == k }); i >= 0 {
		r = s.table.Routes[i]
	}
	return r
}

func routes(t *testing.T, s *site) {
	for _, r := range s.table.Routes {
		token := s.good(r)
		c := s.passes(t, r, s.request(t.Context(), t, r, token, nil), "with its token")
		if c == nil {
			continue
		}
		want, auth, path := []string{tenant}, "", r.Path
		if r.Kind == Auth {
			want = nil
		}
		if r.Kind == Fleet {
			auth = "Bearer " + token
		}
		if r.Kind == Admin { // it loses /admin/<backend>
			path = "/" + strings.SplitN(r.Path, "/", 4)[3]
		}
		if got := c.req.Header.Values(header); !slices.Equal(got, want) {
			t.Errorf("%s: %s = %q at the upstream, want %q", r.Path, header, got, want)
		}
		if got := c.req.Header.Get("Authorization"); got != auth {
			t.Errorf("%s: a token of %d bytes at the upstream, want %d", r.Path, len(got), len(auth))
		}
		if got := c.req.URL.RequestURI(); got != path || c.req.Method != r.Method {
			t.Errorf("%s %s arrives as %s %s, want %s", r.Method, r.Path, c.req.Method, got, path)
		}
	}
}

func unverified(t *testing.T, s *site) {
	stranger := NewSigner(t, s.key.Kid)
	for _, r := range s.guarded() {
		c, k := s.claims(r)
		other := map[*Signer]*Signer{s.key: s.admin, s.admin: s.key}[k]
		good := k.Sign(c)
		unsigned := b64([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + strings.Split(good, ".")[1] + "."
		for why, token := range map[string]string{
			"no token":                      "",
			"an expired token":              k.Sign(c.With(Claims{"exp": time.Now().Add(-time.Hour).Unix()})),
			"a token that never expires":    k.Sign(c.With(Claims{"exp": nil})),
			"a wrongly signed token":        stranger.Sign(c),
			"the key of the other listener": other.Sign(c),
			"another issuer":                k.Sign(c.With(Claims{"iss": "https://other.example.net"})),
			"an unsigned token":             unsigned,
			"no JWT":                        "opaque",
		} {
			s.refused(t, r, token, http.StatusUnauthorized, why)
		}
		// The table names no status for a token that is good for somebody else.
		if resp, calls := s.do(t, s.request(t.Context(), t, r, k.Sign(c.With(Claims{"aud": "kernel"})), nil)); len(calls) != 0 || resp.StatusCode < 400 {
			t.Errorf("%s with another audience: %d with %d calls of an upstream", r.Path, resp.StatusCode, len(calls))
		}
		req := s.request(t.Context(), t, r, "", nil)
		q := req.URL.Query()
		q.Set("access_token", good)
		req.URL.RawQuery = q.Encode()
		s.refusedReq(t, r, req, http.StatusUnauthorized, "a token in the query string")
	}
}

func scopes(t *testing.T, s *site) {
	all := map[string]bool{"xmetrics:write": true, "metrics:writer": true}
	for _, r := range s.guarded() {
		all[r.Scope] = true
	}
	for _, r := range s.guarded() {
		c, k := s.claims(r)
		rest := maps.Clone(all)
		delete(rest, r.Scope)
		s.refused(t, r, k.Sign(c.With(Claims{"scope": strings.Join(slices.Sorted(maps.Keys(rest)), " ")})), http.StatusForbidden, "every other scope")
		s.refused(t, r, k.Sign(c.With(Claims{"scope": nil})), http.StatusForbidden, "no scope")
	}
}

func revoked(t *testing.T, s *site) {
	for _, r := range s.guarded() {
		if r.Kind != Admin {
			c, k := s.claims(r)
			s.refused(t, r, k.Sign(c.With(Claims{"jti": s.revoked})), http.StatusForbidden, "a revoked token")
		}
	}
}

func pipes(t *testing.T, s *site) {
	const two = tenant + "|tenant-b"
	for _, r := range s.guarded() {
		c, k := s.claims(r)
		s.refused(t, r, k.Sign(c.With(Claims{"orgid": two})), http.StatusForbidden, "two tenants")
		admin := s.request(t.Context(), t, r, k.Sign(c.With(Claims{"orgid": two, "scope": r.Scope + " admin"})), nil)
		if r.Kind != Read {
			s.refusedReq(t, r, admin, http.StatusForbidden, "two tenants of an admin")
		} else if c := s.passes(t, r, admin, "with two tenants of an admin"); c != nil && c.req.Header.Get(header) != two {
			t.Errorf("%s: %s = %q, want %q", r.Path, header, c.req.Header.Get(header), two)
		}
	}
}

// A path of the whole cell needs no tenant; every other Route does.
func noTenant(t *testing.T, s *site) {
	for _, r := range s.guarded() {
		c, k := s.claims(r)
		if r.Kind != Admin {
			s.refused(t, r, k.Sign(c.With(Claims{"orgid": nil})), http.StatusForbidden, "no orgid")
			s.refused(t, r, k.Sign(c.With(Claims{"orgid": ""})), http.StatusForbidden, "an empty orgid")
			continue
		}
		req := s.request(t.Context(), t, r, k.Sign(c.With(Claims{"orgid": nil})), nil)
		req.Header.Set(header, "tenant-b")
		if c := s.passes(t, r, req, "with no orgid"); c != nil && len(c.req.Header.Values(header)) != 0 {
			t.Errorf("%s: %s = %q of the client at the upstream", r.Path, header, c.req.Header.Values(header))
		}
	}
}

func clientTenant(t *testing.T, s *site) {
	for _, r := range s.table.Routes {
		for _, sent := range [][]string{{"tenant-b"}, {"tenant-b", "tenant-c"}, {tenant, "tenant-b"}, {"tenant-b|tenant-c"}, {""}} {
			req := s.request(t.Context(), t, r, s.good(r), nil)
			req.Header[header] = sent
			req.Header["x-scope-orgid"] = sent[:1]
			var want []string
			if r.Kind != Auth {
				want = []string{tenant}
			}
			if c := s.passes(t, r, req, "with a tenant of the client"); c != nil && !slices.Equal(c.req.Header.Values(header), want) {
				t.Errorf("%s: %s = %q at the upstream for %q of the client, want %q", r.Path, header, c.req.Header.Values(header), sent, want)
			}
		}
	}
}

// zeros is a body of n bytes, or of no end.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func sized(req *http.Request, n int64) *http.Request {
	req.Body, req.ContentLength = io.NopCloser(io.LimitReader(zeros{}, n)), n
	return req
}

func oversize(t *testing.T, s *site) {
	for _, r := range s.table.Routes {
		if r.Limit == 0 {
			continue
		}
		resp, calls := s.do(t, sized(s.request(t.Context(), t, r, s.good(r), nil), r.Limit+1))
		if resp.StatusCode != http.StatusRequestEntityTooLarge || len(calls) != 0 {
			t.Errorf("%s with one byte too many: %d with %d calls, want 413 with none", r.Path, resp.StatusCode, len(calls))
		}
		if r.Limit <= 8*mib { // the largest body that passes, where it costs little
			if c := s.passes(t, r, sized(s.request(t.Context(), t, r, s.good(r), nil), r.Limit), "with a body of its limit"); c != nil && c.body != r.Limit {
				t.Errorf("%s: %d bytes at the upstream, want %d", r.Path, c.body, r.Limit)
			}
		}
		if r.Kind != Auth {
			c, k := s.claims(r)
			s.refusedReq(t, r, sized(s.request(t.Context(), t, r, "", nil), r.Limit+1), http.StatusUnauthorized, "a body too large and no token")
			s.refusedReq(t, r, sized(s.request(t.Context(), t, r, k.Sign(c.With(Claims{"scope": "other"})), nil), r.Limit+1), http.StatusForbidden, "a body too large and another scope")
		}
	}
}

func undeclared(t *testing.T, s *site) {
	r := s.first(Write)
	for _, o := range s.table.Routes { // the one with the least limit
		if o.Kind == Write && o.Limit < r.Limit {
			r = o
		}
	}
	req := sized(s.request(t.Context(), t, r, s.good(r), nil), r.Limit+mib)
	req.ContentLength = -1
	if c := s.passes(t, r, req, "with a body of no declared length"); c != nil && c.body != r.Limit+mib {
		t.Errorf("%d bytes at the upstream, want %d", c.body, r.Limit+mib)
	}
}

// The client holds back the second half of a body until the upstream has read the first, so a
// gateway that waits for a whole body before it forwards never answers.
func streams(t *testing.T, s *site) {
	const half = 8 * mib
	r := s.first(Write)
	read := make(chan struct{})
	s.answers(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.CopyN(io.Discard, r.Body, half); err != nil {
			t.Errorf("the first half: %v", err)
		}
		close(read)
		if n, err := io.Copy(io.Discard, r.Body); err != nil || n != half {
			t.Errorf("the second half: %d bytes, %v", n, err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pr, pw := io.Pipe()
	go func() {
		_, err := io.CopyN(pw, zeros{}, half)
		select {
		case <-read:
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err == nil {
			_, err = io.CopyN(pw, zeros{}, half)
		}
		pw.CloseWithError(err)
	}()
	req := s.request(ctx, t, r, s.good(r), pr)
	req.ContentLength = 2 * half
	s.passes(t, r, req, "with a body in two halves")
}

// A 403 of an upstream is none of the gateway's, so a write route does not map it.
func unchanged(t *testing.T, s *site) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		s.answers(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "17")
			w.WriteHeader(code)
			fmt.Fprint(w, "refused")
		})
		for _, r := range s.table.Routes {
			resp, calls := s.do(t, s.request(t.Context(), t, r, s.good(r), nil))
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != code || resp.Header.Get("Retry-After") != "17" || string(body) != "refused" || len(calls) != 1 {
				t.Errorf("%s: %d, Retry-After %q, %q after %d calls; want the %d of the upstream", r.Path, resp.StatusCode, resp.Header.Get("Retry-After"), body, len(calls), code)
			}
		}
	}
}

func forwarded(t *testing.T, s *site) {
	r := s.first(Auth)
	for _, sent := range [][]string{nil, {"203.0.113.9"}, {"203.0.113.9, 198.51.100.7"}, {"203.0.113.9", "198.51.100.7"}} {
		req := s.request(t.Context(), t, r, "", nil)
		req.Header["X-Forwarded-For"] = sent
		c := s.passes(t, r, req, "with a forwarded address of the client")
		if c == nil {
			continue
		}
		entries := strings.Split(strings.Join(c.req.Header.Values("X-Forwarded-For"), ","), ",")
		last := strings.TrimSpace(entries[len(entries)-1])
		if net.ParseIP(last) == nil || strings.Contains(strings.Join(sent, ","), last) {
			t.Errorf("X-Forwarded-For %q arrives as %q: its last entry is not the address of the client", sent, entries)
		}
	}
}

// The test is a client with a loopback address, which a proxy may take for one of its own
// site. One request is one call, or a client would get past the flood guard.
func steered(t *testing.T, s *site) {
	for _, wait := range []time.Duration{0, time.Second} { // a retry is seen on the first, a timeout on the other
		s.answers(t, func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(wait)
			w.WriteHeader(http.StatusTooManyRequests)
		})
		for _, r := range []Route{s.first(Auth), s.first(Write), s.first(Admin)} {
			req := s.request(t.Context(), t, r, s.good(r), nil)
			maps.Copy(req.Header, s.table.Steering)
			resp, calls := s.do(t, req)
			if resp.StatusCode != http.StatusTooManyRequests || len(calls) != 1 {
				t.Errorf("%s with the headers that steer the proxy: %d after %d calls, want the 429 of the upstream after one", r.Path, resp.StatusCode, len(calls))
				continue
			}
			for name := range s.table.Steering {
				if calls[0].req.Header.Get(name) != "" {
					t.Errorf("%s: the header %s arrives at the upstream", r.Path, name)
				}
			}
		}
	}
}

func outside(t *testing.T, s *site) {
	scopes := []string{"admin"}
	for _, r := range s.guarded() {
		scopes = append(scopes, r.Scope)
	}
	token := s.key.Sign(TokenOf(issuer, tenant, strings.Join(scopes, " ")))
	for _, r := range append(slices.Clone(s.table.Outside), Route{Method: "GET", Path: "/"}, Route{Method: "GET", Path: "/no-such-path"}, Route{Method: "GET", Path: s.first(Write).Path}) {
		resp, calls := s.do(t, s.request(t.Context(), t, r, token, nil))
		// At / a provider may show a page of its own.
		if page := r.Method == http.MethodGet && r.Path == "/" && resp.StatusCode == http.StatusOK; len(calls) != 0 || !page && (resp.StatusCode < 400 || resp.StatusCode > 499) {
			t.Errorf("%s %s: %d with %d calls of an upstream, want a 4xx with none", r.Method, r.Path, resp.StatusCode, len(calls))
		}
	}
}

func listeners(t *testing.T, s *site) {
	for _, r := range s.table.Routes {
		req := s.request(t.Context(), t, r, s.good(r), nil)
		base := s.Internal
		if r.Kind == Admin {
			base = s.Public
		}
		at, err := http.NewRequestWithContext(t.Context(), r.Method, base+r.Path, nil)
		if err != nil {
			t.Fatal(err)
		}
		at.Header = req.Header
		resp, calls := s.do(t, at)
		if len(calls) != 0 || resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s on the other listener: %d with %d calls, want 404", r.Method, r.Path, resp.StatusCode, len(calls))
		}
	}
	admin := s.admin.Sign(TokenOf(adminIssuer, tenant, "admin metrics:read metrics:write"))
	s.refused(t, s.first(Read), admin, http.StatusUnauthorized, "a token of the admin issuer")
	s.refused(t, s.first(Write), admin, http.StatusUnauthorized, "a token of the admin issuer")
	s.refused(t, s.first(Admin), s.key.Sign(TokenOf(issuer, tenant, "admin")), http.StatusUnauthorized, "a token of the edge issuer")
}

// plain asks each listener for its routes with no TLS.
func plain(t *testing.T, s *site) {
	for _, r := range []Route{s.first(Read), s.first(Auth), s.first(Admin)} {
		req := s.request(t.Context(), t, r, s.good(r), nil)
		if req.URL.Scheme != "https" {
			t.Fatalf("the base URL of %s is %s", r.Path, req.URL)
		}
		req.URL.Scheme = "http"
		s.mu.Lock()
		s.calls = nil
		s.mu.Unlock()
		if resp, err := s.Client.Do(req); err == nil {
			if resp.Body.Close(); resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%s over a plain connection: %d", r.Path, resp.StatusCode)
			}
		}
		s.mu.Lock()
		if len(s.calls) != 0 {
			t.Errorf("%s over a plain connection reaches %s", r.Path, s.calls[0].component)
		}
		s.mu.Unlock()
	}
}

// impostors has the edge show certificates that a gateway takes from nobody, on connections
// that begin with them, and none at all.
func impostors(authority *Authority) func(*testing.T, *site) {
	return func(t *testing.T, s *site) {
		show := func(c tls.Certificate) {
			s.mu.Lock()
			s.shown = c
			s.mu.Unlock()
			s.edge.CloseClientConnections()
		}
		good := s.shown
		for why, c := range map[string]tls.Certificate{
			"of another authority": NewAuthority(t).Issue(t, "127.0.0.1", time.Hour),
			"that has ended":       authority.Issue(t, "127.0.0.1", -time.Minute),
			"of another host":      authority.Issue(t, "192.0.2.1", time.Hour),
			"that is none":         {},
		} {
			show(c)
			for _, r := range []Route{s.first(Fleet), s.first(Auth)} {
				if resp, calls := s.do(t, s.request(t.Context(), t, r, s.good(r), nil)); len(calls) != 0 || resp.StatusCode < 500 {
					t.Errorf("%s with a certificate %s: %d after %d calls, want a 5xx after none", r.Path, why, resp.StatusCode, len(calls))
				}
			}
		}
		show(good)
		s.passes(t, s.first(Fleet), s.request(t.Context(), t, s.first(Fleet), s.good(s.first(Fleet)), nil), "with its certificate again")
	}
}

// lands fails unless ok turns true within the bound of a replaced configuration. The client
// opens a connection for each try, as one that comes after the replace does.
func (s *site) lands(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(landed); ; time.Sleep(20 * time.Millisecond) {
		s.Client.CloseIdleConnections()
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s: not within %s", what, landed)
		}
	}
}

func rotation(t *testing.T, s *site) {
	next, r := NewSigner(t, "key-2"), s.first(Write)
	c, k := s.claims(r)
	s.refused(t, r, next.Sign(c), http.StatusUnauthorized, "a key before its render")
	s.cfg.JWKS = JWKS(next, s.key)
	s.Apply(s.cfg)
	s.lands(t, "a token of the new key", func() bool {
		resp, _ := s.do(t, s.request(t.Context(), t, r, next.Sign(c), nil))
		return resp.StatusCode == http.StatusOK
	})
	s.passes(t, r, s.request(t.Context(), t, r, k.Sign(c), nil), "with a token of the old key")
	s.cfg.JWKS = JWKS(next)
	s.Apply(s.cfg)
	s.lands(t, "the end of the old key", func() bool {
		resp, _ := s.do(t, s.request(t.Context(), t, r, k.Sign(c), nil))
		return resp.StatusCode == http.StatusServiceUnavailable
	})
	s.key = next
}

func flood(t *testing.T, s *site) {
	s.cfg.AuthRate = 5
	s.Apply(s.cfg)
	hit, write := s.first(Auth), s.first(Write)
	s.lands(t, "the flood guard", func() bool {
		for range 20 {
			resp, calls := s.do(t, s.request(t.Context(), t, hit, "", nil))
			if resp.StatusCode == http.StatusTooManyRequests && len(calls) == 0 {
				return true
			}
		}
		return false
	})
	// Each route has a rate of its own, and a GET and the data routes have none.
	for _, r := range s.table.Routes {
		if r.Kind == Auth && r.Path != hit.Path {
			s.passes(t, r, s.request(t.Context(), t, r, "", nil), "beside a flood")
		}
		for range 20 {
			if r.Kind == Auth && r.Method == http.MethodGet {
				s.passes(t, r, s.request(t.Context(), t, r, "", nil), "beside a flood")
			}
		}
	}
	for range 20 {
		s.passes(t, write, s.request(t.Context(), t, write, s.good(write), nil), "beside a flood")
	}
}
