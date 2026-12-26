// SPDX-License-Identifier: Apache-2.0

package stackprovisioning_test

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	stackprovisioning "github.com/mutex-solutions/aiops-platform/plugins/stack-provisioning"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	gatewayfake "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	id   = "stack-provisioning" // of the row
	host = "gateway.example.com:8444"
	all  = "logs-store metrics-store profiles-store traces-store"
)

var names = strings.Fields(all)

// answer is what a store says.
type answer struct {
	status int
	body   string
	etag   string
}

// site is the row beside the fakes of what it injects, a deleter that asks for the steps of
// both sagas, and one server that stands for the gateway with the four stores behind it.
type site struct {
	testing.TB
	root    *kernel.Root
	durable *durablefake.Fake
	gateway *gatewayfake.Fake
	tokens  *tokensfake.Fake
	verify  tokens.Tokens
	purge   durable.Purge
	hooks   map[*kernel.Event[lifecycle.Step]]kernel.EventDispatcher[lifecycle.Step]
	row     *kernel.Fiber
	rows    *compositionfake.Reader
	pages   *kernel.Fiber // of the dispatcher of on-call providers
	clk     *clockfake.Clock
	router  map[string]any
	server  *httptest.Server

	mu      sync.Mutex
	answers map[string]answer // by "<method> <path>"
	bodies  map[string]string // the last of each call that had one
	calls   []string          // "<tenant> <method> <path and query>", with what If-Match says
}

// row is the row as the composition has it, with what the real leader reads of its manifest.
func (s *site) rowOf() durablefake.Row {
	var declared []string
	entries, err := plugin.DurableModule(stackprovisioning.Plugin)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range entries.Entries {
		if m, _ := e.(map[string]any); m["kind"] == "external" {
			declared = append(declared, m["name"].(string))
		}
	}
	return durablefake.Row{ID: id, Plugin: stackprovisioning.ID, External: declared}
}

func newSite(t testing.TB) *site { t.Helper(); return newSiteWith(t, true) }

func newSiteWith(t testing.TB, key bool, router ...map[string]any) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t), hooks: map[*kernel.Event[lifecycle.Step]]kernel.EventDispatcher[lifecycle.Step]{}, answers: map[string]answer{
		"GET /admin/logs/loki/api/v1/delete":                {status: 200, body: "[]"},
		"GET /admin/metrics/compactor/delete_tenant_status": {status: 200, body: `{"tenant_id":"x","blocks_deleted":false}`},
		"GET /admin/profiles/runtime_config":                {status: 404, body: "404 page not found\n"},
		"GET /admin/traces/api/overrides":                   {status: 404},
	}}
	if len(router) > 0 {
		s.router = router[0]
	}
	s.server = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.server.StartTLS()
	t.Cleanup(s.server.Close)
	var ps [9]kernel.Plugin
	s.rows, ps[7] = compositionfake.New()
	s.commits()
	table, launcher := launchfake.New()
	table.Modules = []launch.CatalogEntry{{ID: "test/paging", Provides: []string{"oncallProviders"}}}
	ps[8] = launcher
	_, ps[6] = tenantsfake.New()
	s.clk, ps[5] = clockfake.New()
	_, ps[4] = kvfake.New()
	s.durable, ps[0] = durablefake.New()
	s.gateway, ps[1] = gatewayfake.New()
	s.tokens, ps[2] = tokensfake.New()
	if key {
		s.tokens.Ready(tokens.Admins)
	}
	dialer, p := dialerfake.New()
	dialer.Route(host, s.server.Listener.Addr().String())
	ps[3] = p
	kerneltest.Mount(s.root, ps[:]...)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/sagas", Provides: []kernel.AnyKey{lifecycle.Key}, Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(durable.PurgeKey)},
		Apply: func(c *kernel.Context, _ any) error {
			for _, h := range []*kernel.Event[lifecycle.Step]{lifecycle.Create, lifecycle.Purge} {
				s.hooks[h] = h.Bind(c)
			}
			s.verify, s.purge = tokens.Key.Of(c), durable.PurgeKey.Of(c)
			return lifecycle.Key.Provide(c, nil)
		}}))
	s.mount()
	return s
}

// commits makes rows the committed composition.
func (s *site) commits(rows ...composition.Row) {
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
}

func (s *site) mount() {
	s.Helper()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.server.Certificate().Raw})
	s.row = s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(stackprovisioning.Plugin,
		map[string]any{"gateway": "https://" + host, "ca": string(ca), "timeout": "2s", "alertRouter": s.router})
	if err := s.row.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	if st, err := s.row.State(s.Context()); err != nil || st != kernel.Active {
		s.Fatalf("the row is %s, %v", st, err)
	}
	if err := s.durable.Compose(s.Context(), s.rowOf()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) remove() {
	s.Helper()
	if err := errors.Join(s.row.Dispose(s.Context()), s.row.Await(s.Context()), s.durable.Compose(s.Context())); err != nil {
		s.Fatal(err)
	}
}

// serve is the internal listener: it takes an administrator's token alone and reads the tenant
// from it. No call may name a tenant itself.
func (s *site) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, err := s.verify.Verify(r.Context(), raw, tokens.Audience)
	if err != nil || claims.Type != tokens.AdminType || r.Header.Get("X-Scope-OrgID") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	call := claims.Tenant + " " + r.Method + " " + r.URL.Path
	if b, err := io.ReadAll(r.Body); err == nil && len(b) > 0 {
		if s.bodies == nil {
			s.bodies = map[string]string{}
		}
		s.bodies[call] = string(b)
	}
	if q := r.URL.Query(); len(q) != 0 {
		call += " " + q.Get("query") + " since " + q.Get("start")
	}
	if m := r.Header.Get("If-Match"); m != "" {
		call += " if " + m
	}
	s.calls = append(s.calls, call)
	a, ok := s.answers[r.Method+" "+r.URL.Path]
	if !ok {
		a.status = http.StatusTeapot
	}
	if a.etag != "" {
		w.Header().Set("Etag", a.etag)
	}
	w.WriteHeader(a.status)
	_, _ = fmt.Fprint(w, a.body)
}

func (s *site) says(call string, a answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[call] = a
}

func (s *site) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	return out
}

// asks is one attempt of the saga of hook for tenant.
func (s *site) asks(hook *kernel.Event[lifecycle.Step], tenant string, undo bool) error {
	ctx, cancel := context.WithTimeout(tenantsfake.As(s.Context(), tenant), 20*time.Second)
	defer cancel()
	return lifecycle.Dispatch(ctx, s.hooks[hook], []kernel.Audience{kernel.Unscoped}, []string{id}, undo)
}

func (s *site) recorded(tenant string, want map[string]string) {
	s.Helper()
	if got := s.durable.External(stackprovisioning.ID, tenant); !maps.Equal(got, want) {
		s.Errorf("the registry holds %v for %s, want %v", got, tenant, want)
	}
}

func states(state string) map[string]string {
	out := map[string]string{}
	for _, n := range names {
		out[n] = state
	}
	return out
}

// The create step proves that each store answers on the internal listener, under a token of the
// administrators for the tenant, and records the namespace of each (ADR-068 decision 30).
// Nothing is written: the stores make a tenant at its first write.
func TestExternalNamespaceIsRecorded(t *testing.T) {
	s := newSite(t)
	if got := s.rowOf().External; !slices.Equal(got, names) {
		t.Fatalf("the row declares %q, want %q", got, names)
	}
	s.recorded("default", states("active")) // by the leader, before any step
	s.recorded("acme", nil)
	if err := s.asks(lifecycle.Create, "acme", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"acme GET /admin/logs/loki/api/v1/delete", "acme GET /admin/metrics/compactor/delete_tenant_status",
		"acme GET /admin/profiles/runtime_config", "acme GET /admin/traces/api/overrides"}
	if got := s.called(); !slices.Equal(got, want) {
		t.Errorf("the stores were asked %q, want %q", got, want)
	}
	s.recorded("acme", states("active"))
	if err := errors.Join(s.asks(lifecycle.Create, "acme", false), s.asks(lifecycle.Create, "acme", true)); err != nil {
		t.Errorf("the step again and its undo: %v", err)
	}
	s.recorded("acme", states("active")) // nothing says that nobody wrote meanwhile
	if s.gateway.Asked() {
		t.Error("a render was asked for while the gateway serves")
	}
}

// A store that does not answer fails the step, which names it, and records nothing. So does a
// gateway that refuses, which is asked for no other store and gets a render.
func TestCreateFailsUntilEachStoreAnswers(t *testing.T) {
	s := newSite(t)
	fails := func(what string, render bool, say ...string) {
		t.Helper()
		err := s.asks(lifecycle.Create, "acme", false)
		if err == nil {
			t.Fatalf("%s: the step passed", what)
		}
		for _, w := range say {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v; want %q in it", what, err, w)
			}
		}
		if strings.Contains(err.Error(), "eyJ") {
			t.Errorf("%s: the error holds a token: %v", what, err)
		}
		if got := s.gateway.Asked(); got != render {
			t.Errorf("%s: that a render was asked for is %t, want %t", what, got, render)
		}
		s.gateway.Settle()
		s.recorded("acme", nil)
	}
	const status, profiles = "GET /admin/metrics/compactor/delete_tenant_status", "GET /admin/profiles/runtime_config"
	up := s.answers[status]
	s.says(status, answer{status: 503, body: "upstream connect error"})
	s.says(profiles, answer{status: 503})
	fails("two stores away", false, "metrics-store: ", "503", "upstream connect error", "profiles-store: ")
	if got := s.called(); len(got) != 4 {
		t.Errorf("asked %q, want each store", got)
	}
	s.says(status, up)
	s.says(profiles, answer{status: 200, body: "{}"})
	s.says("GET /admin/logs/loki/api/v1/delete", answer{status: 404})
	fails("no such route", true, "logs-store: ", "404")
	if got := s.called(); len(got) != 1 {
		t.Errorf("asked %q, want no store behind a gateway that does not pass the call on", got)
	}
	s.says("GET /admin/logs/loki/api/v1/delete", answer{status: 302})
	fails("a redirect", false, "logs-store: ", "302")
	s.says("GET /admin/logs/loki/api/v1/delete", answer{status: 200, body: "[]"})
	if err := s.asks(lifecycle.Create, "acme", false); err != nil {
		t.Errorf("once each store answers: %v", err)
	}
	s.recorded("acme", states("active"))

	s.server.Close()
	if err := s.asks(lifecycle.Create, "globex", false); err == nil || !strings.Contains(err.Error(), "logs-store: the gateway does not pass the call on") || strings.Contains(err.Error(), "metrics-store") {
		t.Errorf("with the gateway away: %v", err)
	}
	s.recorded("globex", nil)
}

// What a fresh site has to wait for is no failure of the step, or the saga would use up its attempts
// before the first key signs: that key, and the gateway. A store that does not answer is one.
func TestCreateWaitsForTheKeyAndTheGateway(t *testing.T) {
	s := newSiteWith(t, false)
	if err := s.asks(lifecycle.Create, "acme", false); !errors.Is(err, lifecycle.ErrNotYet) {
		t.Errorf("the step with no key = %v, want ErrNotYet", err)
	}
	s.tokens.Ready(tokens.Admins)
	const logs = "GET /admin/logs/loki/api/v1/delete"
	s.says(logs, answer{status: 401})
	if err := s.asks(lifecycle.Create, "acme", false); !errors.Is(err, lifecycle.ErrNotYet) {
		t.Errorf("the step with a gateway that does not know the key = %v, want ErrNotYet", err)
	}
	s.says(logs, answer{status: 503})
	if err := s.asks(lifecycle.Create, "acme", false); err == nil || errors.Is(err, lifecycle.ErrNotYet) {
		t.Errorf("the step with a store that is away = %v, want a failure", err)
	}
	s.server.Close()
	if err := s.asks(lifecycle.Create, "acme", false); !errors.Is(err, lifecycle.ErrNotYet) {
		t.Errorf("the step with the gateway away = %v, want ErrNotYet", err)
	}
}

// While no key of the administrators is published, as on a fresh site, the step fails and
// calls nothing.
func TestCreateNeedsAKeyOfTheAdministrators(t *testing.T) {
	s := newSiteWith(t, false)
	if err := s.asks(lifecycle.Create, "acme", false); !errors.Is(err, tokens.ErrNoKey) {
		t.Errorf("the step with no key = %v, want ErrNoKey", err)
	}
	if got := s.called(); len(got) != 0 {
		t.Errorf("asked %q with no token", got)
	}
	s.recorded("acme", nil)
}

// With the row removed nobody can clear the stores, so the purge of the plugin waits and names
// them, until the operator has cleared each by hand (ADR-042 decision 11).
func TestPurgeOfADetachedPluginBlocks(t *testing.T) {
	s := newSite(t)
	if err := s.asks(lifecycle.Create, "default", false); err != nil {
		t.Fatal(err)
	}
	s.remove()
	blocked := func(names string) {
		t.Helper()
		if _, err := s.purge.Purge(t.Context(), stackprovisioning.ID, "default"); !errors.Is(err, durable.ErrNoReconciler) || !strings.Contains(err.Error(), "["+names+"]") {
			t.Errorf("Purge = %v, want ErrNoReconciler naming %s", err, names)
		}
	}
	blocked(all)
	if err := s.purge.Cleared(t.Context(), stackprovisioning.ID, "default", "an operator", "logs-store", "metrics-store"); err != nil {
		t.Fatal(err)
	}
	blocked("profiles-store traces-store")
	if err := s.purge.Cleared(t.Context(), stackprovisioning.ID, "default", "an operator", "profiles-store", "traces-store"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.purge.Purge(t.Context(), stackprovisioning.ID, "default"); err != nil {
		t.Errorf("Purge once each is cleared = %v", err)
	}
	s.recorded("default", states("cleared by an operator"))
}

// The purge step follows gap-tenant-gateway section 5.3. It ends for a store that says that
// nothing is left, and a store with no call that deletes a tenant stays on record for the
// operator (ADR-068 decision 30).
func TestPurgeStepDeletesATenant(t *testing.T) {
	s := newSite(t)
	if err := s.asks(lifecycle.Create, "acme", false); err != nil {
		t.Fatal(err)
	}
	s.called()
	const logs = "/admin/logs/loki/api/v1/delete"
	for _, c := range []string{"/admin/metrics/ruler/delete_tenant_config", "/admin/metrics/multitenant_alertmanager/delete_tenant_config", "/admin/metrics/compactor/delete_tenant"} {
		s.says("POST "+c, answer{status: 200})
	}
	s.says("POST "+logs, answer{status: 204})
	s.says("GET /admin/traces/api/overrides", answer{status: 200, body: "{}", etag: "v7"})
	s.says("DELETE /admin/traces/api/overrides", answer{status: 200})
	waits := func(want map[string]string, say ...string) {
		t.Helper()
		err := s.asks(lifecycle.Purge, "acme", false)
		if err == nil {
			t.Fatal("the step passed with stores that hold something")
		}
		for _, w := range append(say, "profiles-store: the store has no call that deletes a tenant", "traces-store: the store has no call that deletes a tenant", "--external-cleared") {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%v; want %q in it", err, w)
			}
		}
		s.recorded("acme", want)
	}
	waits(states("active"), "metrics-store: the store has not deleted everything yet: blocks are left", "logs-store: the store has not deleted everything yet: it was asked now")
	const metrics = "acme GET /admin/metrics/compactor/delete_tenant_status"
	posts := []string{"acme POST /admin/metrics/ruler/delete_tenant_config", "acme POST /admin/metrics/multitenant_alertmanager/delete_tenant_config", "acme POST /admin/metrics/compactor/delete_tenant", metrics}
	traces := []string{"acme GET /admin/traces/api/overrides", "acme DELETE /admin/traces/api/overrides if v7"}
	if got, want := s.called(), slices.Concat([]string{"acme GET " + logs, "acme GET " + logs, "acme POST " + logs + ` {service_name=~".+"} since 1970-01-01T00:00:00Z`}, posts, traces); !slices.Equal(got, want) {
		t.Errorf("the stores were asked\n%q, want\n%q", got, want)
	}

	const ours = `{"request_id":"a","query":"{service_name=~\".+\"}","status":%q}`
	other := `{"request_id":"b","query":"{app=\"x\"}","status":"received"},`
	s.says("GET "+logs, answer{status: 200, body: "[" + other + fmt.Sprintf(ours, "received") + "]"})
	s.says("GET /admin/metrics/compactor/delete_tenant_status", answer{status: 200, body: `{"tenant_id":"acme","blocks_deleted":true}`})
	s.says("GET /admin/traces/api/overrides", answer{status: 404})
	half := states("active")
	half["metrics-store"] = "purged"
	waits(half, "logs-store: the store has not deleted everything yet: 1 of 1 deletions are not processed")
	if got, want := s.called(), slices.Concat([]string{"acme GET " + logs}, posts, traces[:1]); !slices.Equal(got, want) { // it asks for no second deletion
		t.Errorf("the stores were asked\n%q, want\n%q", got, want)
	}

	s.says("GET "+logs, answer{status: 200, body: "[" + other + fmt.Sprintf(ours, "processed") + "]"})
	half["logs-store"] = "purged"
	waits(half)
	s.recorded("default", states("active")) // another tenant

	s.remove() // the operator clears the two others by hand
	if err := s.purge.Cleared(t.Context(), stackprovisioning.ID, "acme", "an operator", "profiles-store", "traces-store"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.purge.Purge(t.Context(), stackprovisioning.ID, "acme"); err != nil {
		t.Errorf("Purge for acme = %v", err)
	}
}

// A purge that was undone leaves a living tenant, whose stores are on record again, and what it writes
// since is no part of what they deleted. So the next purge asks the logs store anew and counts no
// deletion from before it, whatever became of that.
func TestAPurgeBehindAnUndoneOneBeginsAnew(t *testing.T) {
	s := newSite(t)
	const logs = "/admin/logs/loki/api/v1/delete"
	for _, c := range []string{"/admin/metrics/ruler/delete_tenant_config", "/admin/metrics/multitenant_alertmanager/delete_tenant_config", "/admin/metrics/compactor/delete_tenant"} {
		s.says("POST "+c, answer{status: 200})
	}
	s.says("POST "+logs, answer{status: 204})
	list := func(all ...string) {
		for i, d := range all {
			id, status, _ := strings.Cut(d, " ")
			all[i] = fmt.Sprintf(`{"request_id":%q,"query":"{service_name=~\".+\"}","status":%q}`, id, status)
		}
		s.says("GET "+logs, answer{status: 200, body: "[" + strings.Join(all, ",") + "]"})
	}
	purge := func(what string, asks bool, state string) {
		t.Helper()
		s.called()
		if err := s.asks(lifecycle.Purge, "acme", false); err == nil {
			t.Fatal("the step passed with stores that hold something")
		}
		if got := slices.ContainsFunc(s.called(), func(c string) bool { return strings.HasPrefix(c, "acme POST "+logs) }); got != asks {
			t.Errorf("%s the logs store was asked for a deletion: %t, want %t", what, got, asks)
		}
		if got := s.durable.External(stackprovisioning.ID, "acme")["logs-store"]; got != state {
			t.Errorf("%s the logs store is on record as %q, want %q", what, got, state)
		}
	}
	if err := s.asks(lifecycle.Create, "acme", false); err != nil {
		t.Fatal(err)
	}
	purge("at first", true, "active")
	list("a processed")
	purge("with its deletion processed", false, "purged")
	if err := s.asks(lifecycle.Purge, "acme", true); err != nil {
		t.Fatal(err)
	}
	s.recorded("acme", states("active"))

	purge("in a second purge", true, "active")
	list("a processed", "b received")
	purge("with the new one on its way", false, "active")
	list("a processed", "b processed")
	purge("with the new one processed", false, "purged")
}

func TestConfigIsChecked(t *testing.T) {
	s := newSite(t)
	for _, c := range []struct {
		cfg  map[string]any
		says string // "" for one that is good
	}{
		{map[string]any{"gateway": "https://gateway:8444"}, ""},
		{map[string]any{"gateway": "https://gateway:8444/"}, ""},
		{map[string]any{}, "gateway must be"},
		{map[string]any{"gateway": "http://gateway:8444"}, "gateway must be"},
		{map[string]any{"gateway": "https://gateway:8444/admin"}, "gateway must be"},
		{map[string]any{"gateway": "https://u:p@gateway"}, "gateway must be"},
		{map[string]any{"gateway": "https://gateway?x=1"}, "gateway must be"},
		{map[string]any{"gateway": "https://gateway", "ca": "no certificate"}, "ca holds no certificate"},
		{map[string]any{"gateway": "https://gateway", "timeout": "0s"}, "timeout must be"},
		{map[string]any{"gateway": "https://gateway", "timeout": "-1s"}, "timeout must be"},
	} {
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "other"}).Plugin(stackprovisioning.Plugin, c.cfg)
		err := f.Await(t.Context())
		_ = f.Dispose(t.Context())
		if c.says == "" && err != nil || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%v: %v, want %q", c.cfg, err, c.says)
		}
	}
}
