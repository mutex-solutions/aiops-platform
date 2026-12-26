// SPDX-License-Identifier: Apache-2.0

package logsqueryhttp_test

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	logsqueryhttp "github.com/mutex-solutions/aiops-platform/plugins/logs-query-http"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// apiPath is the base of the API of the dialect at a store.
const apiPath = "/loki/api/v1/"

const empty = `{"status":"success","data":{"resultType":"streams","result":[]}}`

// site is the row over a store that keeps what it is asked.
type site struct {
	dialer  *dialerfake.Fake
	secrets *secretsfake.Fake
	row     *kernel.Fiber
	stalls  atomic.Bool // the store answers nothing
	q       logsquery.Querier

	mu    sync.Mutex
	asked []string // the path and the Authorization header of each request
}

// host is the store by the name that the endpoint of the row has.
const host = "store.example.com:80"

func open(t *testing.T, cfg map[string]any) *site { return openAt(t, cfg, httptest.NewServer, host) }

// openAt opens the row on a store that listen starts and that has the name at, whose port says
// whether it speaks TLS.
func openAt(t *testing.T, cfg map[string]any, listen func(http.Handler) *httptest.Server, at string) *site {
	s := &site{}
	srv := listen(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.stalls.Load() {
			<-r.Context().Done()
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked = append(s.asked, r.URL.Path+" "+r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(empty))
	}))
	t.Cleanup(srv.Close)
	root := kerneltest.New(t)
	var dp, sp kernel.Plugin
	s.dialer, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: logsqueryhttp.ID}, true
	})
	s.dialer.Route(at, srv.Listener.Addr().String())
	kerneltest.Mount(root, dp, sp)
	cfg["endpoint"] = map[bool]string{false: "http", true: "https"}[strings.HasSuffix(at, ":443")] + "://store.example.com/gw/"
	s.row = root.Plugin(logsqueryhttp.Plugin, cfg)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(logsquery.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.q = logsquery.Key.Of(c); return nil }}))
	return s
}

// ask sends one query for tenant.
func (s *site) ask(ctx context.Context, tenant string) error {
	_, err := s.q.Range(tenantsfake.As(ctx, tenant), `{evidence="change"}`, logsquery.Range{From: time.Unix(1, 0), To: time.Unix(2, 0), Limit: 1})
	return err
}

func (s *site) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// The credential is that of the tenant of the call, read for each call: a rotated one serves
// the next call with no restart, and a tenant with none reaches no store (00-decisions.md
// §5.4).
func TestTheCredentialIsReadForEachCall(t *testing.T) {
	s := open(t, map[string]any{"auth": map[string]any{"secret": "store-token"}})
	put := func(tenant, token string) { s.secrets.Seed(tenant, logsqueryhttp.ID, "", "store-token", []byte(token)) }
	put("acme", "acme-1")
	put("globex", "globex-1")
	ask := func(tenant string) {
		t.Helper()
		if err := s.ask(t.Context(), tenant); err != nil {
			t.Error(err)
		}
	}
	ask("acme")
	ask("globex")
	put("acme", "acme-2")
	ask("acme")
	const path = "/gw/loki/api/v1/query_range Bearer "
	if got, want := s.requests(), []string{path + "acme-1", path + "globex-1", path + "acme-2"}; !slices.Equal(got, want) {
		t.Errorf("the store was asked %q, want %q", got, want)
	}
	if err := s.ask(t.Context(), "initech"); !errors.Is(err, logsquery.ErrDenied) || !errors.Is(err, secrets.ErrNotFound) || strings.Contains(err.Error(), "store-token") {
		t.Errorf("a tenant with no secret: %v, want ErrDenied for ErrNotFound", err)
	}
	if got := len(s.requests()); got != 3 {
		t.Errorf("%d requests, want none for a tenant with no secret", got)
	}
}

// A row that names no secret sends no credential, so nothing tells the store whose data a call
// is for. It then serves the tenant of a site with one tenant and no other, and a tenant of a
// profile with many reads nothing (ADR-028 decision 5).
func TestWithNoSecretOnlyTheTenantOfTheSiteIsServed(t *testing.T) {
	s := open(t, map[string]any{})
	if err := s.ask(t.Context(), "acme"); !errors.Is(err, logsquery.ErrDenied) || !strings.Contains(err.Error(), "auth.secret") {
		t.Errorf("a call for another tenant: %v, want ErrDenied that names auth.secret", err)
	}
	if err := s.ask(t.Context(), "default"); err != nil {
		t.Error(err)
	}
	if got := s.requests(); !slices.Equal(got, []string{"/gw/loki/api/v1/query_range "}) {
		t.Errorf("the store was asked %q, want the one call of the tenant default, with no credential", got)
	}
}

// Every connection is one of dialer, so an address that it refuses is not reached.
func TestTheDialerRefusesTheStore(t *testing.T) {
	s := open(t, map[string]any{})
	s.dialer.Refuse(host)
	if err := s.ask(t.Context(), "default"); !errors.Is(err, logsquery.ErrUnavailable) || !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("a store that the dialer refuses: %v, want ErrUnavailable for ErrRefused", err)
	}
	if got := s.dialer.Calls(); len(got) != 1 || got[0].Host != host || got[0].Tenant != "default" {
		t.Errorf("dials = %+v", got)
	}
}

func TestTheCapIsThatOfTheRow(t *testing.T) {
	for limit, want := range map[int]error{len(empty): nil, len(empty) - 1: logsquery.ErrTooLarge} {
		if err := open(t, map[string]any{"maxBytes": int64(limit)}).ask(t.Context(), "default"); !errors.Is(err, want) {
			t.Errorf("an answer of %d bytes under a cap of %d: %v, want %v", len(empty), limit, err, want)
		}
	}
}

// The timeout of the row ends a call that the store leaves unanswered, whatever its caller allows.
func TestTheTimeoutIsThatOfTheRow(t *testing.T) {
	s := open(t, map[string]any{"timeout": "50ms"})
	s.stalls.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := s.ask(ctx, "default"); !errors.Is(err, logsquery.ErrUnavailable) || ctx.Err() != nil {
		t.Errorf("a store that stalls: %v, want ErrUnavailable long before the end of the call", err)
	}
}

// The connection that a call leaves open for the next one closes with the row.
func TestTheConnectionsCloseWithTheRow(t *testing.T) {
	s := open(t, map[string]any{})
	if err := s.ask(t.Context(), "default"); err != nil {
		t.Fatal(err)
	}
	if n := s.dialer.Inventory(); len(n) != 1 {
		t.Fatalf("%v is open after a call, want one connection", n)
	}
	if err := s.row.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); len(s.dialer.Inventory()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%v outlived the row", s.dialer.Inventory())
		}
	}
}

// With the scheme basic the secret is a user and a password, and the store gets them as HTTP Basic
// (ADR-028 decision 3). A secret that is no such pair reaches no store.
func TestTheSchemeIsThatOfTheRow(t *testing.T) {
	s := open(t, map[string]any{"auth": map[string]any{"secret": "store-token", "scheme": "basic"}})
	s.secrets.Seed("acme", logsqueryhttp.ID, "", "store-token", []byte("reader:a pass:word\n"))
	if err := s.ask(t.Context(), "acme"); err != nil {
		t.Error(err)
	}
	if got, want := s.requests(), []string{"/gw/loki/api/v1/query_range Basic " + base64.StdEncoding.EncodeToString([]byte("reader:a pass:word"))}; !slices.Equal(got, want) {
		t.Errorf("the store was asked %q, want %q", got, want)
	}
	s.secrets.Seed("globex", logsqueryhttp.ID, "", "store-token", []byte("a-token"))
	if err := s.ask(t.Context(), "globex"); !errors.Is(err, logsquery.ErrDenied) || strings.Contains(err.Error(), "a-token") || len(s.requests()) != 1 {
		t.Errorf("a secret with no user: %v and %d requests, want ErrDenied and none", err, len(s.requests()))
	}
}

// The row trusts the authorities of ca in place of those of the system (ADR-028 decision 4).
func TestTheAuthoritiesAreThoseOfTheRow(t *testing.T) {
	const tls = "store.example.com:443"
	if err := openAt(t, map[string]any{}, httptest.NewTLSServer, tls).ask(t.Context(), "default"); !errors.Is(err, logsquery.ErrUnavailable) {
		t.Errorf("a store whose certificate no authority of the system signed: %v, want ErrUnavailable", err)
	}
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	srv.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})) // that of every such server
	s := openAt(t, map[string]any{"ca": ca}, httptest.NewTLSServer, tls)
	if err := s.ask(t.Context(), "default"); err != nil || len(s.requests()) != 1 {
		t.Errorf("a store whose certificate ca signed: %v and %d requests", err, len(s.requests()))
	}
}

func TestRefusedConfigs(t *testing.T) {
	for _, c := range []struct {
		field string
		cfg   map[string]any
	}{
		{"endpoint", map[string]any{}},
		{"endpoint", map[string]any{"endpoint": "file:///etc"}},
		{"endpoint", map[string]any{"endpoint": "http://me:hidden@store"}},
		{"auth.secret", map[string]any{"endpoint": "http://store", "auth": map[string]any{"secret": "hidden\nhidden"}}},
		{"auth.scheme", map[string]any{"endpoint": "http://store", "auth": map[string]any{"scheme": "basic"}}},
		{"ca must be", map[string]any{"endpoint": "http://store", "ca": "hidden"}},
		{"timeout", map[string]any{"endpoint": "http://store", "timeout": "0s"}},
		{"maxBytes must be", map[string]any{"endpoint": "http://store", "maxBytes": int64(0)}},
		{"maxBytes must be", map[string]any{"endpoint": "http://store", "maxBytes": int64(256<<20 + 1)}},
	} {
		root := kerneltest.New(t)
		_, dp := dialerfake.New()
		_, sp := secretsfake.New()
		kerneltest.Mount(root, dp, sp)
		if err := root.Plugin(logsqueryhttp.Plugin, c.cfg).Await(t.Context()); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%v: the row loads with %v, want an error that names %s", c.cfg, err, c.field)
		}
	}
}
