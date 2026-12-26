// SPDX-License-Identifier: Apache-2.0

package authendpoints_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authendpoints "github.com/mutex-solutions/aiops-platform/plugins/auth-endpoints"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleetfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	edge   = "https://edge.example.com"
	seenAt = "198.51.100.7" // the address that the gateway sees
	pinned = "1.21.3"
)

// faulty is a token service of which some calls fail while the test says so.
type faulty struct {
	tokens.Tokens
	issue, check atomic.Bool
	sets         atomic.Int32 // the calls of JWKS
}

var errDown = errors.New("the database does not answer")

func (f *faulty) Issue(ctx context.Context, g tokens.Grant, a tokens.Agent) (string, error) {
	if f.issue.Load() {
		return "", errDown
	}
	return f.Tokens.Issue(ctx, g, a)
}

func (f *faulty) CheckClient(ctx context.Context, id, secret string) error {
	if f.check.Load() {
		return errDown
	}
	return f.Tokens.CheckClient(ctx, id, secret)
}

func (f *faulty) JWKS(ctx context.Context) ([]byte, error) {
	f.sets.Add(1)
	if f.check.Load() {
		return nil, errDown
	}
	return f.Tokens.JWKS(ctx)
}

// site is the row behind the fakes of http and identities, which let a request in as http-server
// does: by the verifier of the row and the permission that its credential brings.
type site struct {
	*testing.T
	root   *kernel.Root
	row    *kernel.Fiber
	http   *httpfake.Fake
	agents *fleetfake.Fake
	issuer *tokensfake.Fake
	clock  *clockfake.Clock
	fault  *faulty

	fleet  fleet.Fleet
	tokens tokens.Tokens
	ids    identities.Registry

	mu     sync.Mutex
	logged bytes.Buffer
}

func (s *site) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logged.Write(p)
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(s, &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	var fleetPlugin, httpPlugin, clockPlugin, tokensPlugin kernel.Plugin
	s.issuer, tokensPlugin = tokensfake.NewOnEdge()
	kerneltest.Mount(kerneltest.New(t), tokensPlugin, kernel.Define(kernel.Plugin{ID: "test/take", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.fault = &faulty{Tokens: tokens.Key.Of(c)}; return nil }}))
	s.tokens = s.fault.Tokens
	s.agents, fleetPlugin = fleetfake.New()
	s.http, httpPlugin = httpfake.New()
	s.clock, clockPlugin = clockfake.New()
	_, idsPlugin := identitiesfake.New()
	kerneltest.Mount(s.root, fleetPlugin, httpPlugin, clockPlugin, idsPlugin,
		kernel.Define(kernel.Plugin{ID: "test/tokens", Provides: []kernel.AnyKey{tokens.Key}, Apply: func(c *kernel.Context, _ any) error { return tokens.Key.Provide(c, s.fault) }}),
		kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(fleet.Key), kernel.Need(identities.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				s.fleet, s.ids = fleet.Key.Of(c), identities.Key.Of(c)
				return nil
			}}))
	s.http.Identify(func(r *http.Request) (context.Context, bool) {
		c, err := s.ids.Verify(r.Context(), r)
		return identities.With(tenantsfake.As(r.Context(), c.Tenant()), c), err == nil
	})
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		c, _ := identities.FromContext(ctx)
		return c.Permission() == p
	})
	s.row = s.root.Plugin(authendpoints.Plugin, map[string]any{"edgeUrl": edge})
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) advance(d time.Duration) {
	s.issuer.Advance(d)
	s.agents.Advance(d)
	s.clock.Advance(d)
}

// bootstrap makes a bootstrap token of the tenant with the uses.
func (s *site) bootstrap(tenant string, uses int, more ...func(*tokens.BootstrapSpec)) (id, raw string) {
	s.Helper()
	spec := tokens.BootstrapSpec{TTL: time.Hour, MaxUses: uses}
	for _, m := range more {
		m(&spec)
	}
	b, raw, err := s.tokens.CreateBootstrap(s.as(tenant), spec)
	if err != nil {
		s.Fatal(err)
	}
	return b.ID, raw
}

// auth is an Authorization header.
type auth string

func bearer(raw string) auth { return auth("Bearer " + raw) }

func basic(id, secret string) auth {
	r := httptest.NewRequest("GET", "/", nil)
	r.SetBasicAuth(id, secret)
	return auth(r.Header.Get("Authorization"))
}

// do sends a request as the gateway forwards it, from seenAt unless the test says otherwise.
func (s *site) do(method, path string, a auth, kind, body string, more ...func(http.Header)) (*http.Response, string) {
	s.Helper()
	r := httptest.NewRequestWithContext(s.Context(), method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", kind)
	r.Header.Set("X-Forwarded-For", seenAt)
	if a != "" {
		r.Header.Set("Authorization", string(a))
	}
	for _, m := range more {
		m(r.Header)
	}
	res := s.http.Do(httpdef.Edge, r)
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.Fatal(err)
	}
	return res, string(b)
}

// host is what install.sh sends for one.
func host(name, machine string) string {
	return fmt.Sprintf(`{"hostname":%q,"machineId":%q,"os":"linux","arch":"amd64","distro":"ubuntu-24.04","kernel":"6.8.0-45-generic","kind":"host","attributes":{"env":"prod"}}`, name, machine)
}

type enrolled struct {
	AgentID, ClientSecret, EdgeURL string
	Package                        *struct{ Version, Format, URL, SHA256 string }
}

func (s *site) enrol(a auth, body string, more ...func(http.Header)) enrolled {
	s.Helper()
	res, text := s.do("POST", "/v1/enrol", a, "application/json", body, more...)
	var out enrolled
	if err := json.Unmarshal([]byte(text), &out); err != nil || res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Type") != "application/json" {
		s.Fatalf("the enrolment = %s %v %q, %v", res.Status, res.Header, text, err)
	}
	return out
}

// refused fails unless an enrolment is answered with the status.
func (s *site) refused(what string, status int, a auth, body string, more ...func(http.Header)) *http.Response {
	s.Helper()
	res, text := s.do("POST", "/v1/enrol", a, "application/json", body, more...)
	if res.StatusCode != status {
		s.Errorf("%s = %s %q, want %d", what, res.Status, text, status)
	}
	return res
}

func (s *site) count(tenant string) int {
	s.Helper()
	all, err := s.fleet.Agents(s.as(tenant), fleet.AgentQuery{})
	if err != nil {
		s.Fatal(err)
	}
	return len(all)
}

func (s *site) agent(tenant, id string) fleet.Agent {
	s.Helper()
	all, err := s.fleet.Agents(s.as(tenant), fleet.AgentQuery{ID: id})
	if err != nil || len(all) != 1 {
		s.Fatalf("the agent %s: %+v, %v", id, all, err)
	}
	return all[0]
}

// holds fails unless each of the secrets is one of the agent.
func (s *site) holds(id string, secrets ...string) {
	s.Helper()
	for i, secret := range secrets {
		if err := s.tokens.CheckClient(s.Context(), id, secret); err != nil {
			s.Errorf("the secret %d of %s: %v", i, id, err)
		}
	}
}

// TestEnrolKeepsTheIdOnOneMatch: a host that enrols again with a bootstrap token, reinstalled or a
// second machine with its machine id and name, keeps the agent id, gets a secret of its own beside
// the one that is there, and is reported where the first one still polls (ADR-025 decisions 9 to 11).
func TestEnrolKeepsTheIdOnOneMatch(t *testing.T) {
	s := newSite(t)
	token, raw := s.bootstrap("acme", 5, func(b *tokens.BootstrapSpec) { b.Attributes = map[string]string{"ring": "canary"} })
	first := s.enrol(bearer(raw), host("web-1", "m-1"))
	if tenant, ok := tokens.ParseClientID(first.AgentID); !ok || tenant != "acme" || first.EdgeURL != edge {
		t.Fatalf("the first enrolment = %+v", first)
	}
	a := s.agent("acme", first.AgentID)
	if a.Name != "web-1" || a.Facts.MachineID != "m-1" || a.Facts.Kernel != "6.8.0-45-generic" || len(a.RemoteAttributes) != 1 || a.RemoteAttributes["ring"] != "canary" {
		t.Errorf("the agent is %+v; want its facts, and the attributes of its token alone", a)
	}
	if _, err := s.fleet.Serve(s.as("acme"), fleet.ServeRequest{AgentID: first.AgentID}); err != nil {
		t.Fatal(err)
	}
	second := s.enrol(bearer(raw), host("web-1", "m-1"))
	if second.AgentID != first.AgentID || second.ClientSecret == first.ClientSecret || s.count("acme") != 1 {
		t.Errorf("the second enrolment of the host = %+v, the first was %+v", second, first)
	}
	s.holds(first.AgentID, first.ClientSecret, second.ClientSecret)
	told := slices.DeleteFunc(s.agents.Events("acme"), func(e fleetfake.Event) bool { return e.Topic != fleet.ReEnrolled })
	if len(told) != 1 || told[0].Object != first.AgentID || told[0].Detail["address"] != seenAt || told[0].Detail["token"] != token {
		t.Errorf("an enrolment of an agent that polls told %+v; want its address and the id of the token", told)
	}
	// The same machine id and name in another tenant is another host.
	_, other := s.bootstrap("globex", 1)
	if got := s.enrol(bearer(other), host("web-1", "m-1")); !strings.HasPrefix(got.AgentID, "globex.") || s.count("globex") != 1 || s.count("acme") != 1 {
		t.Errorf("the host of another tenant = %+v", got)
	}
}

// TestEnrolCreatesOnNoneTwoOrRevoked: every enrolment without exactly one active match is a new
// agent, and so is that of a third machine under one id. None is refused.
func TestEnrolCreatesOnNoneTwoOrRevoked(t *testing.T) {
	s := newSite(t)
	_, raw := s.bootstrap("acme", 50)
	seen := map[string]bool{}
	fresh := func(what, body string) enrolled {
		t.Helper()
		got := s.enrol(bearer(raw), body)
		if seen[got.AgentID] {
			t.Errorf("%s got the id of another agent, %s", what, got.AgentID)
		}
		seen[got.AgentID] = true
		s.holds(got.AgentID, got.ClientSecret)
		return got
	}
	first := fresh("a host", host("web-1", "m-1"))
	fresh("another name", host("web-2", "m-1"))
	fresh("another machine id", host("web-1", "m-2"))
	for range 2 {
		fresh("an empty machine id", host("web-1", ""))
		fresh("an empty name", host("", "m-1"))
	}

	second := s.enrol(bearer(raw), host("web-1", "m-1"))
	if second.AgentID != first.AgentID {
		t.Fatalf("the second machine got %s, want %s", second.AgentID, first.AgentID)
	}
	third := fresh("a third machine, while the second has not used its secret", host("web-1", "m-1"))
	s.holds(first.AgentID, first.ClientSecret, second.ClientSecret)
	fourth := fresh("a machine with two matches", host("web-1", "m-1"))

	for _, id := range []string{first.AgentID, third.AgentID, fourth.AgentID} {
		if err := errors.Join(s.fleet.Revoke(s.as("acme"), id), s.tokens.Revoke(s.as("acme"), id)); err != nil {
			t.Fatal(err)
		}
	}
	fresh("a host whose agent is revoked", host("web-1", "m-1"))

	const cluster = `{"kind":"cluster","clusterName":"prod","podCount":12,"os":"linux","arch":"amd64"}`
	one := fresh("a cluster", cluster)
	fresh("a cluster with the name of another", cluster)
	c, err := s.tokens.Client(s.as("acme"), one.AgentID)
	if err != nil || c.Kind != tokens.Cluster || c.Pods != 12 || one.Package != nil {
		t.Errorf("the client of a cluster is %+v, %v, and its package %+v; want 12 pods and none", c, err, one.Package)
	}
}

// TestAMatchThatDoesNotHoldChangesNothing: the third machine under one id gets an agent of its own, and
// an enrolment that auth refuses gets none. Neither touches the agent that runs: its attributes, which
// select what it runs, its facts and what is told of it are as they were (ADR-025 decision 11). A second
// machine, whose match holds, brings the attributes of its token.
func TestAMatchThatDoesNotHoldChangesNothing(t *testing.T) {
	s := newSite(t)
	of := func(env string) auth {
		_, raw := s.bootstrap("acme", 9, func(b *tokens.BootstrapSpec) { b.Attributes = map[string]string{"env": env} })
		return bearer(raw)
	}
	first := s.enrol(of("prod"), host("web-1", "m-1"))
	if second := s.enrol(of("stage"), host("web-1", "m-1")); second.AgentID != first.AgentID {
		t.Fatalf("the second machine got %s, want %s", second.AgentID, first.AgentID)
	}
	if a := s.agent("acme", first.AgentID); a.RemoteAttributes["env"] != "stage" {
		t.Errorf("a second machine leaves the attributes %v", a.RemoteAttributes)
	}
	if _, err := s.fleet.Serve(s.as("acme"), fleet.ServeRequest{AgentID: first.AgentID}); err != nil { // it polls
		t.Fatal(err)
	}
	other := strings.Replace(host("web-1", "m-1"), "6.8.0-45-generic", "6.9.0", 1)
	stays := func(what, id string, enrols func()) {
		t.Helper()
		look := func() string {
			a, told := s.agent("acme", id), slices.DeleteFunc(s.agents.Events("acme"), func(e fleetfake.Event) bool { return e.Object != id })
			return fmt.Sprint(a.Facts, a.RemoteAttributes, a.ServedHash, told)
		}
		before := look()
		if enrols(); look() != before {
			t.Errorf("%s changes the agent that runs from %s to %s", what, before, look())
		}
	}
	stays("a third machine", first.AgentID, func() {
		if third := s.enrol(of("dev"), other); third.AgentID == first.AgentID || s.agent("acme", third.AgentID).RemoteAttributes["env"] != "dev" {
			t.Errorf("the third machine got %+v", third)
		}
	})
	alone := s.enrol(of("prod"), host("web-2", "m-2")).AgentID
	stays("an enrolment that auth does not answer", alone, func() {
		s.fault.issue.Store(true)
		s.refused("an enrolment that auth does not answer", 503, of("dev"), strings.Replace(host("web-2", "m-2"), "6.8.0-45-generic", "6.9.0", 1))
	})
}

// TestARerunAfterACrashCompletesTheSameAgent: where the enrolment ends between the transaction of
// the fleet and that of auth, no use is spent and the agent has no secret; the next run of the
// installer gets that agent (ADR-068 decision 5).
func TestARerunAfterACrashCompletesTheSameAgent(t *testing.T) {
	s := newSite(t)
	_, raw := s.bootstrap("acme", 1)
	s.fault.issue.Store(true)
	res := s.refused("an enrolment that is cut off", 503, bearer(raw), host("web-1", "m-1"))
	if res.Header.Get("Retry-After") == "" {
		t.Error("a 503 with no Retry-After")
	}
	all, err := s.fleet.Agents(s.as("acme"), fleet.AgentQuery{})
	if err != nil || len(all) != 1 {
		t.Fatalf("the cut-off enrolment left %+v, %v; want one agent", all, err)
	}
	if _, err := s.tokens.Client(s.as("acme"), all[0].ID); !errors.Is(err, tokens.ErrNotFound) {
		t.Fatalf("the client of the cut-off enrolment: %v; want none", err)
	}
	s.fault.issue.Store(false)
	got := s.enrol(bearer(raw), host("web-1", "m-1")) // the token has one use, which is there still
	if got.AgentID != all[0].ID || s.count("acme") != 1 {
		t.Errorf("the rerun got %s and %d agents, want the agent %s", got.AgentID, s.count("acme"), all[0].ID)
	}
	s.holds(got.AgentID, got.ClientSecret)
	s.refused("a run behind the last use", 409, bearer(raw), host("web-2", "m-2"))
}

// TestAClientSentForwardedForIsIgnored: the address of an enrolment is the last entry of
// X-Forwarded-For, which the gateway appended, and no entry before it.
func TestAClientSentForwardedForIsIgnored(t *testing.T) {
	s := newSite(t)
	_, raw := s.bootstrap("acme", 9, func(b *tokens.BootstrapSpec) { b.CIDR = netip.MustParsePrefix("192.0.2.0/24") })
	forwarded := func(values ...string) func(http.Header) { return func(h http.Header) { h["X-Forwarded-For"] = values } }
	for i, c := range []struct {
		values []string
		status int
	}{
		{[]string{"192.0.2.9"}, 200},
		{[]string{"198.51.100.7, 192.0.2.9"}, 200},
		{[]string{"198.51.100.7", "203.0.113.1 ,  192.0.2.9"}, 200},
		{[]string{"::ffff:192.0.2.9"}, 200},
		{[]string{"192.0.2.9, 198.51.100.7"}, 403},
		{[]string{"192.0.2.9", "198.51.100.7"}, 403},
		{[]string{"192.0.2.9,"}, 403},
		{[]string{"192.0.2.9, unknown"}, 403},
		{nil, 403},
	} {
		s.refused(fmt.Sprintf("X-Forwarded-For %q", c.values), c.status, bearer(raw), host(fmt.Sprint("web-", i), fmt.Sprint("m-", i)), forwarded(c.values...))
	}
	if n := s.count("acme"); n != 4 {
		t.Errorf("%d agents, want 4: a refused enrolment creates none", n)
	}
}

// TestTheRefusalsOfEnrol are the answers that install.sh tells apart. Nothing is written for any.
func TestTheRefusalsOfEnrol(t *testing.T) {
	s := newSite(t)
	_, raw := s.bootstrap("acme", 9)
	_, spent := s.bootstrap("acme", 1)
	s.enrol(bearer(spent), host("web-0", "m-0"))
	_, short := s.bootstrap("acme", 1, func(b *tokens.BootstrapSpec) { b.TTL = time.Minute })
	s.advance(2 * time.Minute)
	_, off := s.bootstrap("initech", 1)
	s.issuer.Suspend("initech")
	good := host("web-1", "m-1")
	for _, c := range []struct {
		name   string
		status int
		auth   auth
		body   string
	}{
		{"no credential", 401, "", good},
		{"another kind of credential", 401, "Digest x", good},
		{"a malformed token", 401, bearer(raw[:len(raw)-1]), good},
		{"an unknown token", 401, bearer(tokens.BootstrapToken("acme", tokens.NewSecret())), good},
		{"a token of another tenant", 401, bearer(strings.Replace(raw, "acme", "globex", 1)), good},
		{"an expired token", 401, bearer(short), good},
		{"a suspended tenant", 401, bearer(off), good},
		{"a client nobody knows", 401, basic(tokens.NewClientID("acme"), tokens.NewSecret()), good},
		{"a user that is no client id", 401, basic("ann", tokens.NewSecret()), good},
		{"a token with no use left", 409, bearer(spent), good},
		{"no JSON", 400, bearer(raw), "hostname=web-1"},
		{"no kind", 400, bearer(raw), `{"hostname":"web-1","os":"linux","arch":"amd64"}`},
		{"a cluster with no name", 400, bearer(raw), `{"kind":"cluster","podCount":3}`},
		{"a cluster of too many pods", 400, bearer(raw), `{"kind":"cluster","clusterName":"prod","podCount":1000001}`},
		{"a host with pods", 400, bearer(raw), strings.Replace(good, `"kind"`, `"podCount":3,"kind"`, 1)},
		{"a system with no package", 400, bearer(raw), strings.Replace(good, "linux", "windows", 1)},
		{"an architecture with no package", 400, bearer(raw), strings.Replace(good, "amd64", "riscv64", 1)},
		{"a body over the limit", 413, bearer(raw), `{"hostname":"` + strings.Repeat("x", 64<<10) + `"}`},
	} {
		res := s.refused(c.name, c.status, c.auth, c.body)
		if res.StatusCode == 401 && res.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: 401 with no WWW-Authenticate", c.name)
		}
	}
	if n := s.count("acme"); n != 1 {
		t.Errorf("the refused enrolments left %d agents beside the first", n-1)
	}
}

// TestAClientEnrolsAgain: with its secret an agent gets the next one under its id, which spends no
// token, and the old one goes on until the new one is used. While both are in use a third is
// refused with the time at which to come back (ADR-001 decision 5).
func TestAClientEnrolsAgain(t *testing.T) {
	s := newSite(t)
	s.issuer.Ready(tokens.Edge)
	_, raw := s.bootstrap("acme", 1)
	first := s.enrol(bearer(raw), host("web-1", "m-1"))
	next := s.enrol(basic(first.AgentID, first.ClientSecret), host("web-1", "m-1"))
	if next.AgentID != first.AgentID || next.ClientSecret == first.ClientSecret || next.Package == nil || next.EdgeURL != edge || s.count("acme") != 1 {
		t.Fatalf("the rotation = %+v behind %+v", next, first)
	}
	s.holds(first.AgentID, first.ClientSecret, next.ClientSecret)
	for _, secret := range []string{first.ClientSecret, next.ClientSecret} {
		if _, err := s.tokens.Token(t.Context(), first.AgentID, secret, []string{"fleet"}); err != nil {
			t.Fatal(err)
		}
	}
	res := s.refused("a rotation while both secrets are in use", 409, basic(first.AgentID, next.ClientSecret), host("web-1", "m-1"))
	if after := res.Header.Get("Retry-After"); !regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(after) {
		t.Errorf("the Retry-After of it is %q", after)
	}
	if err := s.tokens.Revoke(s.as("acme"), first.AgentID); err != nil {
		t.Fatal(err)
	}
	s.refused("a revoked agent", 401, basic(first.AgentID, next.ClientSecret), host("web-1", "m-1"))

	_, raw = s.bootstrap("acme", 1)
	cluster := s.enrol(bearer(raw), `{"kind":"cluster","clusterName":"prod","podCount":3}`)
	s.enrol(basic(cluster.AgentID, cluster.ClientSecret), `{"kind":"cluster","clusterName":"prod","podCount":8}`)
	if c, err := s.tokens.Client(s.as("acme"), cluster.AgentID); err != nil || c.Pods != 8 {
		t.Errorf("a cluster that enrols again with 8 pods is %+v, %v", c, err)
	}
}

// TestThePackageIsTheOneOfTheRegister: each host gets the pinned package of its family and its
// architecture, whose sum is the one that the register entry has in its evidence, in values that
// install.sh takes.
func TestThePackageIsTheOneOfTheRegister(t *testing.T) {
	register, err := os.ReadFile(filepath.Join("..", "..", "tools", "upstream-components.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s := newSite(t)
	_, raw := s.bootstrap("acme", 50)
	for i, c := range []struct{ distro, arch, format string }{
		{"ubuntu-24.04", "amd64", "deb"}, {"debian-12", "arm64", "deb"}, {"unknown", "amd64", "deb"}, {"", "arm64", "deb"}, {"linuxmint-22", "amd64", "deb"},
		{"rocky-8.10", "amd64", "rpm"}, {"rhel-9.4", "arm64", "rpm"}, {"amzn-2023", "arm64", "rpm"}, {"opensuse-leap-15.6", "amd64", "rpm"}, {"ol-9.4", "amd64", "rpm"}, {"fedora-42", "amd64", "rpm"},
	} {
		body := strings.NewReplacer("ubuntu-24.04", c.distro, "amd64", c.arch).Replace(host(fmt.Sprint("h", i), fmt.Sprint("m", i)))
		p := s.enrol(bearer(raw), body).Package
		if p == nil {
			t.Fatalf("%s got no package", c.distro)
		}
		file := fmt.Sprintf("alloy-%s-1.%s.%s", pinned, c.arch, c.format)
		if p.Version != pinned || p.Format != c.format || p.URL != "https://github.com/grafana/alloy/releases/download/v"+pinned+"/"+file {
			t.Errorf("%s on %s got %+v, want %s", c.distro, c.arch, p, file)
		}
		if !strings.Contains(string(register), file+" sha256:"+p.SHA256+`"`) {
			t.Errorf("the register has no sum %s for %s", p.SHA256, file)
		}
	}
	_, entry, _ := strings.Cut(string(register), "\n  - id: agent\n")
	entry, _, _ = strings.Cut(entry, "\n  - id: ")
	if !strings.HasPrefix(entry, "    role: agent\n    names: [alloy]\n") || !strings.Contains(entry, "\n    pin: v"+pinned+"\n") {
		t.Errorf("the pin of the register entry agent is not v%s", pinned)
	}
}

const form = "application/x-www-form-urlencoded"

// TestTheTokenEndpoint is the client-credentials grant as the token clients of the agent ask for
// it, and its errors as RFC 6749 section 5.2 names them.
func TestTheTokenEndpoint(t *testing.T) {
	s := newSite(t)
	_, raw := s.bootstrap("acme", 2)
	a := s.enrol(bearer(raw), host("web-1", "m-1"))
	mine := basic(a.AgentID, a.ClientSecret)
	const grant = "grant_type=client_credentials&scope="
	res, text := s.do("POST", "/oauth2/token", mine, form, grant+"fleet")
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Errorf("a token request before the first key = %s %q, want 503 and when to come back", res.Status, text)
	}
	s.issuer.Ready(tokens.Edge)

	res, text = s.do("POST", "/oauth2/token", mine, form, grant+url.QueryEscape("metrics:write logs:write"))
	var got struct {
		Token   string `json:"access_token"`
		Type    string `json:"token_type"`
		Expires int    `json:"expires_in"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || res.StatusCode != 200 || got.Type != "Bearer" || got.Expires != 900 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the token = %s %v %q, %v", res.Status, res.Header, text, err)
	}
	claims, err := s.tokens.Verify(t.Context(), got.Token, tokens.Audience)
	if err != nil || claims.Type != tokens.AgentType || claims.Tenant != "acme" || claims.Subject != a.AgentID || !slices.Equal(claims.Scopes, []string{"metrics:write", "logs:write"}) {
		t.Errorf("the claims are %+v, %v", claims, err)
	}

	for _, c := range []struct {
		name, body, says string
		status           int
		auth             auth
	}{
		{"no grant type", "scope=fleet", "invalid_request", 400, mine},
		{"another grant type", "grant_type=password&scope=fleet", "unsupported_grant_type", 400, mine},
		{"two scopes fields", grant + "fleet&scope=logs:write", "invalid_request", 400, mine},
		{"no scope", "grant_type=client_credentials", "invalid_scope", 400, mine},
		{"a scope that no agent has", grant + "metrics:read", "invalid_scope", 400, mine},
		{"a second credential", grant + "fleet&client_secret=x", "invalid_request", 400, mine},
		{"the id of another client", grant + "fleet&client_id=acme.x", "invalid_request", 400, mine},
		{"a body that does not parse", "grant_type=%zz", "invalid_request", 400, mine},
		{"a body over the limit", grant + strings.Repeat("x", 64<<10), "invalid_request", 400, mine},
		{"a bootstrap token", grant + "fleet", "invalid_client", 401, bearer(raw)},
	} {
		res, text := s.do("POST", "/oauth2/token", c.auth, form, c.body)
		if res.StatusCode != c.status || strings.TrimSpace(text) != `{"error":"`+c.says+`"}` {
			t.Errorf("%s = %s %q, want %d %s", c.name, res.Status, text, c.status, c.says)
		}
	}
	for name, a := range map[string]auth{"no credential": "", "a wrong secret": basic(a.AgentID, tokens.NewSecret()), "an access token": bearer(got.Token)} {
		if res, text := s.do("POST", "/oauth2/token", a, form, grant+"fleet"); res.StatusCode != 401 || res.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s = %s %q, want 401", name, res.Status, text)
		}
	}
	if err := s.tokens.Revoke(s.as("acme"), a.AgentID); err != nil {
		t.Fatal(err)
	}
	if res, _ := s.do("POST", "/oauth2/token", mine, form, grant+"fleet"); res.StatusCode != 401 {
		t.Errorf("a revoked agent = %s, want 401", res.Status)
	}
}

// TestTheKeySetIsForEverybody: the public keys need no credential, and a flood of requests reads
// them from auth once in ten seconds.
func TestTheKeySetIsForEverybody(t *testing.T) {
	s := newSite(t)
	s.fault.check.Store(true)
	if res, _ := s.do("GET", "/.well-known/jwks.json", "", "", ""); res.StatusCode != 503 {
		t.Errorf("the keys while auth does not answer = %s, want 503", res.Status)
	}
	s.fault.check.Store(false)
	s.issuer.Ready(tokens.Edge)
	s.fault.sets.Store(0)
	want, err := s.tokens.JWKS(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if res, text := s.do("GET", "/.well-known/jwks.json", "", "", ""); res.StatusCode != 200 || text != string(want) || res.Header.Get("Content-Type") != "application/jwk-set+json" {
			t.Fatalf("the keys = %s %v %q, want %q", res.Status, res.Header, text, want)
		}
	}
	if n := s.fault.sets.Load(); n != 1 {
		t.Errorf("20 requests read the keys %d times", n)
	}
	s.issuer.Ready(tokens.Edge)
	s.advance(10 * time.Second)
	if _, text := s.do("GET", "/.well-known/jwks.json", "", "", ""); strings.Count(text, `"kid"`) != 2 {
		t.Errorf("ten seconds behind a second key the set is %q", text)
	}
}

// TestNobodyLearnsASecret: what the row logs, and what it answers to a refused request, holds no
// secret and no token.
func TestNobodyLearnsASecret(t *testing.T) {
	s := newSite(t)
	_, raw := s.bootstrap("acme", 2)
	a := s.enrol(bearer(raw), host("web-1", "m-1"))
	mine := basic(a.AgentID, a.ClientSecret)
	answers := ""
	s.fault.issue.Store(true)
	for _, c := range []struct {
		path string
		auth auth
	}{{"/v1/enrol", bearer(raw)}, {"/v1/enrol", bearer(strings.Replace(raw, "acme", "globex", 1))}, {"/oauth2/token", mine}, {"/oauth2/token", bearer(raw)}} {
		_, text := s.do("POST", c.path, c.auth, "application/json", host("web-2", "m-2"))
		answers += text
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.Contains(s.logged.String(), errDown.Error()) || strings.Contains(answers, errDown.Error()) {
		t.Errorf("why an enrolment failed is not in the log alone: %q; the log: %s", answers, s.logged.String())
	}
	for _, secret := range []string{raw[strings.LastIndex(raw, ".")+1:], a.ClientSecret, strings.TrimPrefix(string(mine), "Basic ")} {
		if strings.Contains(s.logged.String()+answers, secret) {
			t.Error("a secret is in the log or in an answer of a refusal")
		}
	}
}

// TestVerifier is the obligations half of the suite of identities on the verifier of the row.
func TestVerifier(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities is the mount that step 5 of plugin check looks up by its name.
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	f, p := tokensfake.NewOnEdge()
	_, fleetPlugin := fleetfake.New()
	_, httpPlugin := httpfake.New()
	_, clockPlugin := clockfake.New()
	root := kerneltest.New(t)
	var v tokens.Tokens
	kerneltest.Mount(root, p, fleetPlugin, httpPlugin, clockPlugin, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = tokens.Key.Of(c); return nil }}))
	with := func(a auth) *http.Request {
		r := httptest.NewRequest("POST", "/v1/enrol", nil)
		r.Header.Set("Authorization", string(a))
		r.Header.Set("X-Forwarded-For", seenAt)
		return r
	}
	creds := conformance.Credentials{Valid: map[string]conformance.Valid{}, Refused: map[string]*http.Request{}}
	tokenOf := func(tenant string, spec tokens.BootstrapSpec) (tokens.Bootstrap, string) {
		b, raw, err := v.CreateBootstrap(tenantsfake.As(t.Context(), tenant), spec)
		if err != nil {
			t.Fatal(err)
		}
		return b, raw
	}
	_, short := tokenOf("acme", tokens.BootstrapSpec{TTL: time.Second, MaxUses: 1})
	f.Advance(time.Minute)
	creds.Expired.Request = with(bearer(short))
	creds.Forged.Request = with(bearer(tokens.BootstrapToken("acme", tokens.NewSecret())))
	for _, tenant := range []string{"acme", "globex"} {
		b, raw := tokenOf(tenant, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
		creds.Valid["a bootstrap token of "+tenant] = conformance.Valid{Request: with(bearer(raw)),
			Claim: identities.Claim{Tenant: tenant, Issuer: "aiops-bootstrap", Subject: b.ID, Permission: tenants.AgentConnect}}
		_, away := tokenOf(tenant, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1, CIDR: netip.MustParsePrefix("192.0.2.0/24")})
		creds.Valid["a bootstrap token of "+tenant+" from another address"] = conformance.Valid{Request: with(bearer(away)),
			Claim: identities.Claim{Tenant: tenant, Issuer: "aiops-bootstrap", Subject: "of no use", Permission: tenants.AgentConnect}}
		id := tokens.NewClientID(tenant)
		_, grant := tokenOf(tenant, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
		g, err := v.CheckBootstrap(t.Context(), grant, netip.Addr{})
		if err != nil {
			t.Fatal(err)
		}
		secret, err := v.Issue(t.Context(), g, tokens.Agent{ID: id, Kind: tokens.Host})
		if err != nil {
			t.Fatal(err)
		}
		creds.Valid["an agent of "+tenant] = conformance.Valid{Request: with(basic(id, secret)),
			Claim: identities.Claim{Tenant: tenant, Issuer: "aiops-agent", Subject: id, Permission: tenants.AgentConnect}}
		creds.Refused["a wrong secret of "+tenant] = with(basic(id, tokens.NewSecret()))
	}
	return conformance.Contribution(root.Plugin(authendpoints.Plugin, map[string]any{"edgeUrl": edge}), creds), root
}

// TestAnOutageIsNoRefusal: while auth cannot judge a credential the verifier says so, on which
// http-server answers 503, and an agent comes back instead of taking its secret for a wrong one.
func TestAnOutageIsNoRefusal(t *testing.T) {
	s := newSite(t)
	s.fault.check.Store(true)
	r := httptest.NewRequest("POST", "/oauth2/token", nil)
	r.SetBasicAuth(tokens.NewClientID("acme"), tokens.NewSecret())
	if _, err := s.ids.Verify(t.Context(), r); !errors.Is(err, identities.ErrUnavailable) {
		t.Errorf("Verify in an outage = %v; want ErrUnavailable", err)
	}
}

func TestConfig(t *testing.T) {
	for address, ok := range map[string]bool{edge: true, edge + "/": true, "https://192.0.2.7:8443": true, "": false, "http://edge.example.com": false, "edge.example.com": false,
		"https://": false, "https://ann@edge.example.com": false, edge + "?x=1": false, edge + "#x": false, "https://edge.example.com/a b": false} {
		if _, err := authendpoints.Plugin.Decode(map[string]any{"edgeUrl": address}); (err == nil) != ok {
			t.Errorf("edgeUrl %q: %v", address, err)
		}
	}
	if _, err := authendpoints.Plugin.Decode(nil); err == nil {
		t.Error("a row with no edgeUrl is accepted")
	}
}
