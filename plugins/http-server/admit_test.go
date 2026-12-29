// SPDX-License-Identifier: Apache-2.0

package httpserver_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// steps records what a request passes, in order.
type steps struct {
	mu  sync.Mutex
	got []string
}

func (s *steps) add(format string, a ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, fmt.Sprintf(format, a...))
}

// take returns the steps since the last take.
func (s *steps) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := s.got
	s.got = nil
	return got
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

func ok(h nethttp.HandlerFunc) httpdef.Route {
	return httpdef.Route{Listener: httpdef.Public, Pattern: "/x", Permission: tenants.IncidentsAct, Handler: h}
}

// ask sends r and returns the status and the body.
func (s *site) ask(r *nethttp.Request) (int, string) {
	s.t.Helper()
	res := s.do(httpdef.Public, r)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func get(path string) *nethttp.Request { return httptest.NewRequest("GET", path, nil) }

// mounted waits for a plugin on the root.
func (s *site) mounted(p kernel.Plugin) *kernel.Fiber {
	s.t.Helper()
	f := s.root.Plugin(p, nil)
	if err := errors.Join(f.Await(s.t.Context()), s.root.Settle(s.t.Context())); err != nil {
		s.t.Fatal(err)
	}
	return f
}

// listener is a row that listens on http/request, with the id that the loader gives it.
func (s *site) listener(id string, says func(context.Context, httpdef.Admission) (httpdef.Verdict, error)) *kernel.Fiber {
	return s.mounted(kernel.Define(kernel.Plugin{ID: "aiops-test/" + id, Hooks: []kernel.HookUse{httpdef.Request.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			httpdef.Request.On(c, kernel.DefaultStage, says)
			return nil
		}}))
}

// The order is identity, the handle, the gate, the permission, the handler, and each step that
// refuses ends the request: no handler runs before a verifier said who it is from, and no
// tenant is named to anybody before that (ADR-066, the addition on P04).
func TestNoHandlerRunsBeforeIdentity(t *testing.T) {
	s := newSite(t, "")
	var st steps
	s.mounted(kernel.Define(kernel.Plugin{ID: "aiops-test/verifier", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return identities.Key.Of(c).Register(c, "watches", watches(func(ctx context.Context) { st.add("identity as %q", tenantOf(ctx)) }))
		}}))
	verdict := httpdef.Allow
	s.listener("gate", func(ctx context.Context, a httpdef.Admission) (httpdef.Verdict, error) {
		st.add("gate as %s: %s %s %s", tenantOf(ctx), a.Listener, a.Method, a.Pattern)
		return verdict, nil
	})
	s.active(httpserver.New())
	if err := s.user(nil, ok(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		st.add("handler as %s", tenantOf(r.Context()))
	})).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	checks := func() (n int) { // of the permission, which the fake counts
		for _, c := range s.tenants.Calls() {
			if c.Method == "Check" {
				n++
			}
		}
		return n
	}
	known, asked, handled := `identity as ""`, "gate as acme: public GET /x", "handler as acme"
	for _, c := range []struct {
		name    string
		request *nethttp.Request
		verdict httpdef.Verdict
		code    int
		steps   []string
		checked int
	}{
		{"no credential", get("/x"), httpdef.Allow, 401, []string{known}, 0},
		{"a credential that is refused", identitiesfake.AsExpired(get("/x")), httpdef.Allow, 401, []string{known}, 0},
		{"a claim of the platform", as(get("/x"), "platform", "carol"), httpdef.Allow, 401, []string{known}, 0},
		{"a caller that the gate denies", as(get("/x"), "acme", "carol"), httpdef.Deny, 403, []string{known, asked}, 0},
		{"a caller with no role", as(get("/x"), "acme", "bob"), httpdef.Allow, 403, []string{known, asked}, 1},
		{"a tenant that is not there", as(get("/x"), "nobody", "carol"), httpdef.Allow, 403, []string{known}, 0},
		{"an unknown path", as(get("/y"), "acme", "carol"), httpdef.Allow, 404, nil, 0},
		{"a caller who may", as(get("/x"), "acme", "carol"), httpdef.Allow, 200, []string{known, asked, handled}, 1},
	} {
		s.tenants.Bind("acme", "fake#carol", tenants.Operator)
		verdict = c.verdict
		before := checks()
		code, _ := s.ask(c.request)
		if got := st.take(); code != c.code || !slices.Equal(got, c.steps) {
			t.Errorf("%s = %d after %q; want %d after %q", c.name, code, got, c.code, c.steps)
		}
		if n := checks() - before; n != c.checked {
			t.Errorf("%s: %d checks of the permission; want %d", c.name, n, c.checked)
		}
	}
}

// A route of what a credential alone permits lets its holder in with no role, after the gate, and
// nobody else: not a person with every role, and not the holder on a route of a role.
func TestACredentialBringsItsPermission(t *testing.T) {
	s := newSite(t, "")
	s.mounted(kernel.Define(kernel.Plugin{ID: "aiops-test/verifier", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, "secret", bySecret{}) }}))
	verdict := httpdef.Allow
	s.listener("gate", func(context.Context, httpdef.Admission) (httpdef.Verdict, error) { return verdict, nil })
	s.active(httpserver.New())
	agents := says(httpdef.Public, "POST /agents")
	agents.Permission = tenants.AgentConnect
	for _, r := range []httpdef.Route{agents, ok(func(nethttp.ResponseWriter, *nethttp.Request) {})} {
		if err := s.user(nil, r).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin, tenants.Harness} {
		s.grant("acme", "carol", role)
	}
	post := func(path, secret string) *nethttp.Request {
		r := httptest.NewRequest("POST", path, nil)
		r.Header.Set("Authorization", secret)
		return r
	}
	for _, c := range []struct {
		name    string
		request *nethttp.Request
		verdict httpdef.Verdict
		code    int
	}{
		{"the holder", post("/agents", "Secret acme"), httpdef.Allow, 200},
		{"the holder that the gate denies", post("/agents", "Secret acme"), httpdef.Deny, 403},
		{"the holder of a tenant that is not there", post("/agents", "Secret nobody"), httpdef.Allow, 403},
		{"the holder on a route of a role", post("/x", "Secret acme"), httpdef.Allow, 403},
		{"a person with every role", as(post("/agents", ""), "acme", "carol"), httpdef.Allow, 403},
		{"nobody", post("/agents", ""), httpdef.Allow, 401},
	} {
		verdict = c.verdict
		if code, got := s.ask(c.request); code != c.code || code == 200 && got != "HTTP/1.1 acme" {
			t.Errorf("%s = %d %q; want %d", c.name, code, got, c.code)
		}
	}
}

// bySecret is a verifier of a credential that permits something by itself.
type bySecret struct{}

func (bySecret) Mine(_ context.Context, r *nethttp.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), "Secret ")
}

func (bySecret) Verify(_ context.Context, r *nethttp.Request) (identities.Claim, error) {
	return identities.Claim{Tenant: strings.TrimPrefix(r.Header.Get("Authorization"), "Secret "), Issuer: "secrets", Subject: "one", Permission: tenants.AgentConnect}, nil
}

// watches is a verifier of no credential that sees each request.
type watches func(context.Context)

func (w watches) Mine(ctx context.Context, _ *nethttp.Request) bool { w(ctx); return false }
func (watches) Verify(context.Context, *nethttp.Request) (identities.Claim, error) {
	return identities.Claim{}, identities.ErrNotMine
}

// The tenant is the one of the credential, whatever the request says elsewhere, and requests of
// two tenants at once never swap theirs.
func TestAHandlerRunsUnderTheCallersTenant(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	for _, tenant := range []string{"acme", "globex"} {
		s.grant(tenant, "carol", tenants.Operator)
	}
	if err := s.user(nil, ok(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		c, _ := identities.FromContext(r.Context())
		limits, err := s.dir.Record(r.Context()) // a call for the tenant under the context of the request
		fmt.Fprint(w, tenantOf(r.Context()), " ", c.Tenant(), " ", c.Subject(), " ", c.Verified(), " ", limits.ID, " ", err)
	})).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for _, tenant := range []string{"acme", "globex"} {
		all.Go(func() {
			for range 50 {
				r := as(httptest.NewRequest("POST", "/x?tenant=default&orgid=default", strings.NewReader(`{"tenant":"default"}`)), tenant, "carol")
				r.Header.Set("X-Scope-OrgID", "default")
				want := tenant + " " + tenant + " fake#carol true " + tenant + " <nil>"
				if code, got := s.ask(r); code != 200 || got != want {
					t.Errorf("carol of %s = %d %q; want %q", tenant, code, got, want)
					return
				}
			}
		})
	}
	all.Wait()
}

// What cannot be told now is 503 with a time to come back, and never a handler.
func TestWhatCannotBeToldIs503(t *testing.T) {
	s := newSite(t, "")
	s.grant("acme", "carol", tenants.Operator)
	var ran atomic.Int32
	s.active(httpserver.New())
	if err := s.user(nil, ok(func(nethttp.ResponseWriter, *nethttp.Request) { ran.Add(1) })).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	unavailable := func(when string) {
		t.Helper()
		res := s.do(httpdef.Public, as(get("/x"), "acme", "carol"))
		res.Body.Close()
		if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" || ran.Load() != 0 {
			t.Errorf("%s = %d after %d handlers; want 503 with Retry-After and no handler", when, res.StatusCode, ran.Load())
		}
	}
	away := s.mounted(kernel.Define(kernel.Plugin{ID: "aiops-test/away", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, "away", unreachable{}) }}))
	unavailable("an issuer that is away")
	s.dispose(away)

	// A row that listens on the gate and is not ACTIVE denies, until an operator disables it.
	row := composition.Row{ID: "freeze", Plugin: "aiops-test/freeze", State: kernel.Failed, Hooks: []string{"http/request"}}
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{row}})
	unavailable("an expected listener that failed")
	s.comp.Commit(s.gen)
	broken := s.listener("broken", func(context.Context, httpdef.Admission) (httpdef.Verdict, error) {
		return httpdef.Allow, errors.New("broken")
	})
	unavailable("a listener that fails")
	s.dispose(broken)

	if code, _ := s.ask(as(get("/x"), "acme", "carol")); code != 200 || ran.Load() != 1 {
		t.Errorf("with everything back = %d after %d handlers; want 200 after 1", code, ran.Load())
	}
	ran.Store(0)
	s.tenants.Break()
	unavailable("a directory that cannot read")
}

// The site operator is let in before the tenant is made, and the rows of the process are asked for it as
// for any request: one that denies holds, and so does one that the generation expects and that is away.
func TestTheGateHoldsBeforeTheTenantIsMade(t *testing.T) {
	s := newSite(t, "")
	of := func(row string, p kernel.Plugin) {
		t.Helper()
		if err := errors.Join(s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(p, nil).Await(t.Context()), s.root.Settle(t.Context())); err != nil {
			t.Fatal(err)
		}
	}
	of(identities.SiteOperator, kernel.Define(kernel.Plugin{ID: "aiops-test/verifier", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, "operator", bySecret{}) }}))
	s.active(httpserver.New())
	if err := s.user(nil, httpdef.Route{Listener: httpdef.Internal, Pattern: "POST /plugins", Permission: tenants.ManagePlugins, Handler: nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {})}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	is := func(when string, want int) {
		t.Helper()
		for _, tenant := range []string{"acme", "nobody"} { // the directory holds the first
			r := httptest.NewRequest("POST", "/plugins", nil)
			r.Header.Set("Authorization", "Secret "+tenant)
			res := s.do(httpdef.Internal, r)
			res.Body.Close()
			if res.StatusCode != want {
				t.Errorf("%s, for the tenant %s = %d, want %d", when, tenant, res.StatusCode, want)
			}
		}
	}
	is("with no listener", 200)
	row := composition.Row{ID: "freeze", Plugin: "aiops-test/freeze", State: kernel.Failed, Hooks: []string{"http/request"}}
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{row}})
	is("with an expected listener that failed", 503)
	s.comp.Commit(s.gen)
	var asked atomic.Int32
	of("freeze", kernel.Define(kernel.Plugin{ID: "aiops-test/freeze", Hooks: []kernel.HookUse{httpdef.Request.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
		httpdef.Request.On(c, kernel.DefaultStage, func(context.Context, httpdef.Admission) (httpdef.Verdict, error) {
			asked.Add(1)
			return httpdef.Deny, nil
		})
		return nil
	}}))
	is("with a listener that denies", 403)
	if asked.Load() != 2 {
		t.Errorf("the listener was asked %d times, want twice", asked.Load())
	}
}

// A request whose credential nobody could check is of anybody, so it puts no warning into the log.
// One of a caller that is known does, where the directory cannot be read.
func TestAStrangerWritesNoWarning(t *testing.T) {
	s := newSite(t, "")
	s.grant("acme", "carol", tenants.Operator)
	s.active(httpserver.New())
	if err := s.user(nil, ok(func(nethttp.ResponseWriter, *nethttp.Request) {})).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	warned := func() int { s.mu.Lock(); defer s.mu.Unlock(); return s.warns }
	away := s.mounted(kernel.Define(kernel.Plugin{ID: "aiops-test/away", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, "away", unreachable{}) }}))
	for range 3 {
		if code, _ := s.ask(get("/x")); code != 503 {
			t.Errorf("a credential that cannot be checked = %d, want 503", code)
		}
	}
	if n := warned(); n != 0 {
		t.Errorf("a stranger wrote %d warnings", n)
	}
	s.dispose(away)
	s.tenants.Break()
	if code, _ := s.ask(as(get("/x"), "acme", "carol")); code != 503 || warned() != 1 {
		t.Errorf("a caller with the directory away = %d with %d warnings, want 503 with one", code, warned())
	}
}

type unreachable struct{}

func (unreachable) Mine(context.Context, *nethttp.Request) bool { return true }
func (unreachable) Verify(context.Context, *nethttp.Request) (identities.Claim, error) {
	return identities.Claim{}, identities.ErrUnavailable
}

// directory is a tenant-directory of its own fiber: the tenant acme, in which everybody has
// every permission and no row is off.
type directory struct {
	tenants.Tenants
	c    *kernel.Context
	comp composition.Reader
}

func (directory) Enabled(context.Context, string) bool { return true }
func (d directory) Audience(ctx context.Context) ([]kernel.Audience, error) {
	h, _ := tenants.FromContext(ctx)
	return tenants.AudienceFor(d.c, d.comp, h)
}
func (directory) Check(context.Context, string, tenants.Permission) error { return nil }
func (directory) Roles(context.Context, string) ([]tenants.Role, error)   { return nil, nil }

// The row runs without tenant-directory, so a restart of that one, which a restart of the
// database brings, closes no listener. Nobody is let in meanwhile.
func TestTheListenersOutliveTheDirectory(t *testing.T) {
	s := launched(t, "")
	mint := kernel.Define(kernel.Plugin{ID: "aiops-test/mint", Provides: []kernel.AnyKey{tenants.MintKey},
		Apply: func(c *kernel.Context, _ any) error { return tenants.ProvideMint(c) }})
	dir := kernel.Define(kernel.Plugin{ID: "aiops-test/directory", Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey}, Inject: []kernel.Dep{kernel.Need(composition.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			d := directory{c: c, comp: composition.Key.Of(c)}
			return errors.Join(tenants.Key.Provide(c, d), tenants.AuthzKey.Provide(c, d))
		}})
	s.mounted(mint)
	s.active(httpserver.New())
	var ran atomic.Int32
	if err := s.user(nil, ok(func(nethttp.ResponseWriter, *nethttp.Request) { ran.Add(1) })).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	at := s.addr(httpdef.Public)
	answers := func(when string, known, unknown int, handlers int32) {
		t.Helper()
		if code, _ := s.ask(as(get("/x"), "acme", "carol")); code != known {
			t.Errorf("%s: a caller = %d; want %d", when, code, known)
		}
		if code, _ := s.ask(get("/x")); code != unknown {
			t.Errorf("%s: a stranger = %d; want %d", when, code, unknown)
		}
		if n := ran.Swap(0); n != handlers || s.addr(httpdef.Public) != at {
			t.Errorf("%s: %d handlers ran and the listener is at %s; want %d at %s", when, n, s.addr(httpdef.Public), handlers, at)
		}
	}
	answers("before the directory", 503, 401, 0)
	for range 2 {
		f := s.mounted(dir)
		answers("with the directory", 200, 401, 1)
		s.dispose(f)
		answers("without it", 503, 401, 0)
	}
}

// tree mounts a row in the tree of the tenant, as tenant-trees mounts the copy of a row of
// tenant scope, and registers the route for it.
func (s *site) tree(tenant string, r httpdef.Route) *kernel.Fiber {
	s.t.Helper()
	c, err := s.roots.Tree(handle(s.t.Context(), tenant))
	if err != nil {
		s.t.Fatal(err)
	}
	return c.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/scoped", Inject: []kernel.Dep{kernel.Need(httpdef.Key)},
		Apply: func(c *kernel.Context, _ any) error { return httpdef.Key.Of(c).Handle(c, r) }}), nil)
}

// A route that the copy of a row in a tenant's tree registers serves that tenant alone, two
// trees may have one pattern, and its owner is declared while the generation holds the row.
func TestARouteOfATreeServesItsTenantAlone(t *testing.T) {
	s := newSite(t, "")
	s.active(httpserver.New())
	for _, tenant := range []string{"acme", "globex", "default"} {
		s.grant(tenant, "carol", tenants.Operator)
	}
	says := func(pattern, what string) httpdef.Route {
		return httpdef.Route{Listener: httpdef.Public, Pattern: pattern, Permission: tenants.IncidentsView,
			Handler: nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) { fmt.Fprint(w, what, " as ", tenantOf(r.Context())) })}
	}
	if err := s.user(nil, says("GET /hooks/{source}", "process")).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	trees := map[string]*kernel.Fiber{}
	for _, tenant := range []string{"acme", "globex"} {
		trees[tenant] = s.tree(tenant, says("GET /hooks/own", tenant))
		if err := trees[tenant].Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	asks := func(when, tenant, path string, code int, body string) {
		t.Helper()
		if got, b := s.ask(as(get(path), tenant, "carol")); got != code || code == 200 && b != body {
			t.Errorf("%s: %s of %s = %d %q; want %d %q", when, path, tenant, got, b, code, body)
		}
	}
	for _, tenant := range []string{"acme", "globex"} {
		asks("two trees", tenant, "/hooks/own", 200, tenant+" as "+tenant)
		asks("two trees", tenant, "/hooks/other", 200, "process as "+tenant)
	}
	asks("two trees", "default", "/hooks/own", 200, "process as default")

	// A pattern that a route of the process has is taken for a tree, and the other way round.
	if err := s.tree("acme", says("GET /hooks/{name}", "acme")).Await(t.Context()); !errors.Is(err, httpdef.ErrRoute) {
		t.Errorf("a tree takes a pattern of the process: %v; want ErrRoute", err)
	}
	if err := s.user(nil, says("GET /hooks/own", "process")).Await(t.Context()); !errors.Is(err, httpdef.ErrRoute) {
		t.Errorf("the process takes a pattern of a tree: %v; want ErrRoute", err)
	}

	alone := says("GET /alone", "acme")
	f := s.tree("acme", alone)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	asks("a path of one tree", "acme", "/alone", 200, "acme as acme")
	asks("a path of one tree", "globex", "/alone", 404, "")
	if code, _ := s.ask(get("/alone")); code != 401 {
		t.Errorf("a stranger at a path of one tree = %d; want 401", code)
	}
	s.dispose(f)
	scoped := composition.Row{ID: "scoped", Plugin: httpserver.ID, Scoped: true} // the plugin that the table of the site names
	commit := func(r composition.Row, copies ...composition.Row) {
		s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{r}})
		s.comp.Mount(composition.ScopeProcess, copies)
	}
	commit(scoped)
	asks("a copy that restarts", "acme", "/alone", 503, "")
	asks("a copy that restarts, which is said before anybody is asked who he is", "globex", "/alone", 503, "")
	asks("a copy that is there beside it", "globex", "/hooks/own", 200, "globex as globex")
	off := scoped
	off.Scoped = false
	commit(off)
	asks("a row that is disabled", "acme", "/alone", 404, "")
	commit(scoped)
	asks("a row that is enabled again", "acme", "/alone", 503, "")

	// The withdrawn route of a tree hides a route of the process until the copy is up without it.
	s.dispose(trees["acme"])
	asks("a copy that restarts", "acme", "/hooks/own", 503, "")
	asks("a copy that restarts", "globex", "/hooks/own", 200, "globex as globex")
	commit(scoped, composition.Row{ID: "@acme/scoped", Plugin: httpserver.ID, State: kernel.Active})
	asks("a copy that is up without the route", "acme", "/hooks/own", 200, "process as acme")
	commit(scoped, composition.Row{ID: "@globex/scoped", Plugin: httpserver.ID, State: kernel.Active})
	asks("the copy of another tenant is up", "acme", "/hooks/own", 503, "")
}

// The probe asks for no identity and says ready or not. The worker role serves nothing else, and
// a role without a worker does not have it.
func TestTheProbeSaysReadyOrNot(t *testing.T) {
	for role, served := range map[string]bool{"worker": true, "all": true, "": true, "api": false} {
		t.Run("role "+role, func(t *testing.T) {
			s := newSite(t, role)
			s.active(httpserver.New())
			if err := s.user(nil, on(httpdef.Internal, "GET /{page}")).Await(t.Context()); (err != nil) != (role == "worker") {
				t.Errorf("a route of a row = %v", err)
			}
			probe := func(method string) (int, string) {
				res := s.do(httpdef.Internal, httptest.NewRequest(method, "/healthz", nil))
				defer res.Body.Close()
				b, _ := io.ReadAll(res.Body)
				return res.StatusCode, string(b)
			}
			if !served {
				if code, _ := probe("GET"); code != 401 {
					t.Errorf("the probe path in a role with no worker = %d; want 401, as any route", code)
				}
				return
			}
			for ready, want := range map[bool]string{true: "200 ready\n", false: "503 not ready\n"} {
				if s.launcher.Drop(); ready {
					s.launcher.Set()
				}
				code, body := probe("GET")
				if got := fmt.Sprint(code, " ", body); got != want {
					t.Errorf("ready %t: GET /healthz = %q; want %q", ready, got, want)
				}
				if head, body := probe("HEAD"); head != code || body != "" {
					t.Errorf("ready %t: HEAD /healthz = %d %q", ready, head, body)
				}
			}
			s.launcher.Drop()
			if code, _ := probe("POST"); code == 200 {
				t.Errorf("POST /healthz = %d; want no answer of the probe", code)
			}
			for _, l := range []httpdef.Listener{httpdef.Public, httpdef.Edge} {
				if s.addr(l) != "" {
					s.status(l, "/healthz", 404)
				}
			}
			if role == "worker" {
				s.status(httpdef.Internal, "/", 404)
				return
			}
			if err := s.user(nil, on(httpdef.Internal, "GET /healthz")).Await(t.Context()); !errors.Is(err, httpdef.ErrRoute) {
				t.Errorf("a route at the path of the probe = %v; want ErrRoute", err)
			}
		})
	}
}

// view is a live view: it sends a line and lasts until its context ends.
func view(began chan<- struct{}, ended chan<- error) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, r *nethttp.Request) {
		rc := nethttp.NewResponseController(w)
		if err := errors.Join(rc.SetReadDeadline(time.Time{}), rc.SetWriteDeadline(time.Time{})); err != nil {
			ended <- err
			return
		}
		_, _ = io.WriteString(w, "data: hello\n\n")
		if err := rc.Flush(); err != nil {
			ended <- err
			return
		}
		began <- struct{}{}
		<-r.Context().Done()
		ended <- nil
	}
}

// A live view sends as it goes, and holds neither the restart of the row that owns it, nor that
// of http-server, past the 5 s of a restart; it ends when its client leaves too.
func TestALiveViewHoldsNoRestart(t *testing.T) {
	for _, who := range []string{"the client", "the owner", "the server"} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			s := newSite(t, "")
			s.grant("acme", "carol", tenants.Operator)
			server := s.active(httpserver.New())
			began, ended := make(chan struct{}, 1), make(chan error, 1)
			owner := s.user(nil, ok(view(began, ended)))
			if err := owner.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			// A POST whose body the handler does not read: net/http does not see its client leave.
			method := map[string]string{"the client": "GET"}[who]
			if method == "" {
				method = "POST"
			}
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			res := s.do(httpdef.Public, as(httptest.NewRequest(method, "/x", strings.NewReader(map[string]string{"POST": "body"}[method])).WithContext(ctx), "acme", "carol"))
			defer res.Body.Close()
			line := make([]byte, len("data: hello"))
			if _, err := io.ReadFull(res.Body, line); err != nil || string(line) != "data: hello" {
				t.Fatalf("the first line = %q, %v", line, err)
			}
			<-began
			start := time.Now()
			switch who {
			case "the client":
				leave()
			case "the owner":
				s.dispose(owner)
			case "the server":
				s.dispose(server)
			}
			select {
			case err := <-ended:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the view goes on")
			}
			if d := time.Since(start); d > 4500*time.Millisecond {
				t.Errorf("the view ended after %s; want less than the 5 s of a restart", d)
			}
		})
	}
}

// The server learns of a connection that ends from what it reads there, and it reads nothing
// while a handler leaves a body that is still on its way. The restart ends that handler too,
// since the row of the route unloads with the server.
func TestAHandlerThatReadsNothingHoldsNoRestart(t *testing.T) {
	t.Parallel()
	s := newSite(t, "")
	s.grant("acme", "carol", tenants.Operator)
	server := s.active(httpserver.New())
	began := make(chan struct{})
	if err := s.user(nil, ok(func(_ nethttp.ResponseWriter, r *nethttp.Request) {
		close(began)
		<-r.Context().Done()
	})).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", s.addr(httpdef.Public))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	credential := as(get("/x"), "acme", "carol").Header.Get("Authorization")
	fmt.Fprintf(c, "POST /x HTTP/1.1\r\nHost: x\r\nAuthorization: %s\r\nContent-Length: 10\r\n\r\n12", credential)
	select {
	case <-began:
	case <-time.After(10 * time.Second):
		t.Fatal("the handler does not run")
	}
	start := time.Now()
	s.dispose(server)
	if d := time.Since(start); d > 4500*time.Millisecond {
		t.Errorf("the unload took %s; want less than the 5 s of a restart", d)
	}
}

// A call that is under way when its owner begins to unload ends as any other.
func TestACallUnderWayEndsWell(t *testing.T) {
	s := newSite(t, "")
	s.grant("acme", "carol", tenants.Operator)
	s.active(httpserver.New())
	began, end := make(chan struct{}), make(chan struct{})
	owner := s.user(nil, ok(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		close(began)
		<-end
		if r.Context().Err() == nil {
			_, _ = io.WriteString(w, "whole")
		}
	}))
	if err := owner.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	answered := make(chan string, 1)
	go func() {
		code, body := s.ask(as(get("/x"), "acme", "carol"))
		answered <- fmt.Sprint(code, " ", body)
	}()
	select {
	case <-began:
	case got := <-answered:
		t.Fatalf("the call = %q before its handler ended", got)
	}
	disposed := make(chan struct{})
	go func() { defer close(disposed); s.dispose(owner) }()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-disposed:
		t.Error("the owner unloaded under a call")
	default:
	}
	close(end)
	if got := <-answered; got != "200 whole" {
		t.Errorf("the call = %q; want 200 whole", got)
	}
	<-disposed
}

// A handler that panics is the 500 of nobody else: its connection ends and the next request is
// served.
func TestAHandlerThatPanics(t *testing.T) {
	s := newSite(t, "")
	s.grant("acme", "carol", tenants.Operator)
	s.active(httpserver.New())
	if err := s.user(nil, ok(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if r.URL.RawQuery == "panic" {
			panic("seeded")
		}
	})).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		req, err := nethttp.NewRequest("GET", "http://"+s.addr(httpdef.Public)+"/x?panic", nil)
		if err != nil {
			t.Fatal(err)
		}
		if res, err := (&nethttp.Transport{DisableKeepAlives: true}).RoundTrip(as(req, "acme", "carol")); err == nil {
			res.Body.Close()
			t.Errorf("a handler that panics = %d; want the end of the connection", res.StatusCode)
		}
	}
	if code, _ := s.ask(as(get("/x"), "acme", "carol")); code != 200 {
		t.Errorf("the next request = %d; want 200", code)
	}
}

// The restart in place of the row under a load of callers, whose handler runs: each request is
// answered by the handler within the 5 s of one operation, over its retries, and none twice by
// one try (ADR-064 decision 40, in the form of S5).
func TestARestartInPlaceKeepsAnsweringUnderLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("a load of some seconds")
	}
	free := func() string {
		l, err := net.Listen("tcp", anyPort)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	public := free()
	s := newSite(t, "")
	s.grant("acme", "carol", tenants.Operator)
	p := httpserver.New()
	mount := func() *kernel.Fiber {
		f := s.root.Plugin(p, listen(public, anyPort, anyPort))
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		return f
	}
	server := mount()
	s.keep(httpserver.ID, "", true)
	var ran, open atomic.Int64
	owner := s.user(nil, ok(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		open.Add(1)
		defer open.Add(-1)
		time.Sleep(5 * time.Millisecond)
		ran.Add(1)
		fmt.Fprint(w, tenantOf(r.Context()), " ", r.URL.RawQuery)
	}))
	if err := owner.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	client := &nethttp.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	codes, mu := map[string]int{}, sync.Mutex{}
	try := func(id string) bool {
		req, err := nethttp.NewRequest("GET", "http://"+public+"/x?"+id, nil)
		if err != nil {
			t.Error(err)
			return true
		}
		res, err := client.Do(as(req, "acme", "carol"))
		if err != nil {
			return false // the listener is closed, or the connection was cut
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			return false
		}
		mu.Lock()
		codes[res.Status]++
		mu.Unlock()
		switch res.StatusCode {
		case 200:
			if string(b) != "acme "+id {
				t.Errorf("the request %s was answered %q", id, b)
			}
			return true
		case 503:
			return false
		}
		t.Errorf("the request %s = %s; want 200, or 503 while a row restarts", id, res.Status)
		return true
	}
	stop, load, asked := make(chan struct{}), sync.WaitGroup{}, atomic.Int64{}
	for worker := range 3 { // the guard of the fake dispatcher admits four calls at once
		load.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				id, start := fmt.Sprint(worker, "-", i), time.Now()
				asked.Add(1)
				for !try(id) {
					if time.Since(start) > 5*time.Second {
						t.Errorf("the request %s had no answer of the handler in 5 s", id)
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		})
	}
	for range 3 {
		time.Sleep(300 * time.Millisecond)
		start := time.Now()
		s.dispose(server)
		if n := open.Load(); n != 0 {
			t.Errorf("%d handlers run after the unload of the server", n)
		}
		server = mount()
		if err := s.root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("the restart took %s; want 5 s at most", d)
		}
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	load.Wait()
	if codes["200 OK"] < int(asked.Load()) || ran.Load() < asked.Load() {
		t.Errorf("%d requests, answers %v and %d runs; want an answer of the handler for each", asked.Load(), codes, ran.Load())
	}
}
