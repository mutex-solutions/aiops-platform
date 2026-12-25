// SPDX-License-Identifier: Apache-2.0

package httpserver_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log/slog"
	nethttp "net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/conformance"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, over TCP on ports that the system picks.
func TestConformance(t *testing.T) { conformance.Run(t, MountHttp) }

// MountHttp is the mount that step 5 of plugin check looks up by its name.
func MountHttp(t *testing.T) *conformance.Subject {
	return newSite(t, "").subject()
}

// The suite with rows that are disabled where it wants none: a generation that holds a
// disabled row runs it no more than one without it. It leaves no record of the suite.
func TestSuiteWithDisabledRows(t *testing.T) {
	t.Setenv("AIOPS_SUITE_RECORD", "") // deftest.RecordVar, which only sdk/def may import
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		s := newSite(t, "")
		s.disables = true
		return s.subject()
	})
}

// subject mounts the row on s for the suite.
func (s *site) subject() *conformance.Subject {
	return &conformance.Subject{Site: s.rows, Provider: s.active(httpserver.New()), Do: s.do, Keep: s.keep, Active: s.activate, As: as, Grant: s.grant}
}

// as puts the credential of name of the tenant into r, which the fake verifier knows.
func as(r *nethttp.Request, tenant, name string) *nethttp.Request {
	return identitiesfake.As(r, identities.Claim{Tenant: tenant, Subject: name, Verified: true})
}

// site is a root with what the row needs: the launcher, a composition that a test commits,
// the verifier of the credentials of as, the tenants of the fake, and a log handler that learns
// the address of each listener.
type site struct {
	t        *testing.T
	root     *kernel.Root
	rows     *conformance.Site
	comp     *compositionfake.Reader
	launcher *launchfake.Launcher
	tenants  *tenantsfake.Fake
	dir      tenants.Tenants
	roots    tenants.Roots
	home     string

	mu    sync.Mutex
	addrs map[string]string // by listener, the last one opened
	warns int               // the refusals that the row logged as a warning
	gen   composition.Generation

	disables bool // keep disables a row that it does not hold
}

func newSite(t *testing.T, role string) *site {
	t.Helper()
	s := launched(t, role)
	ts, tp := tenantsfake.NewWithComposition()
	s.tenants = ts
	kerneltest.Mount(s.root, tp, kernel.Define(kernel.Plugin{ID: "aiops-test/directory-user",
		Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.RootsKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.dir, s.roots = tenants.Key.Of(c), tenants.RootsKey.Of(c)
			return nil
		}}))
	return s
}

// launched is newSite with no provider of the keys of tenants.
func launched(t *testing.T, role string) *site {
	t.Helper()
	s := &site{t: t, addrs: map[string]string{}, gen: composition.Generation{Scope: composition.ScopeProcess}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = records{s} }))
	s.rows = conformance.NewSite(t, s.root)
	launcher, lp := launchfake.New()
	s.launcher = launcher
	s.home = t.TempDir()
	if err := os.Mkdir(filepath.Join(s.home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	launcher.TableFn, launcher.Flags = s.rows.Table(httpserver.ID), map[string]string{"role": role, "home": s.home}
	comp, cp := compositionfake.New()
	s.comp = comp
	comp.Commit(s.gen)
	_, ip := identitiesfake.New()
	kerneltest.Mount(s.root, lp, cp, ip, identitiesfake.Verifier)
	return s
}

// handle is the handle of the tenant.
func handle(ctx context.Context, tenant string) tenants.Handle {
	h, _ := tenants.FromContext(tenantsfake.As(ctx, tenant))
	return h
}

// grant gives name the role in the tenant, or over the platform.
func (s *site) grant(tenant, name string, role tenants.Role) {
	subject := identitiesfake.Caller(tenant, name, true).Subject()
	if role != tenants.PlatformAdmin {
		s.tenants.Bind(tenant, subject, role)
	} else if err := s.dir.PutPlatformUser(s.t.Context(), tenants.PlatformUser{Subject: subject, Role: role}); err != nil {
		s.t.Fatal(err)
	}
}

const anyPort = "127.0.0.1:0"

func listen(public, internal, edge string) map[string]any {
	return map[string]any{"listen": map[string]any{"public": public, "internal": internal, "edge": edge}}
}

// active mounts p on ports that the system picks, and waits for its sub-fibers too: that of
// tenant-directory brings what the permissions are checked with, and until then each is 503.
func (s *site) active(p kernel.Plugin) *kernel.Fiber {
	s.t.Helper()
	f := s.root.Plugin(p, listen(anyPort, anyPort, anyPort))
	if err := errors.Join(f.Await(s.t.Context()), s.root.Settle(s.t.Context())); err != nil {
		s.t.Fatal(err)
	}
	return f
}

// keep holds a pending row of the plugin in the committed generation, or none, or a disabled one.
func (s *site) keep(plugin, origin string, held bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	is := func(r composition.Row) bool { return r.Plugin == plugin && r.Origin == origin }
	s.gen.Rows, s.gen.Unmounted = slices.DeleteFunc(s.gen.Rows, is), slices.DeleteFunc(s.gen.Unmounted, is)
	if held {
		s.gen.Rows = append(s.gen.Rows, composition.Row{ID: plugin + origin, Plugin: plugin, Origin: origin, State: kernel.Pending})
	} else if s.disables {
		s.gen.Unmounted = append(s.gen.Unmounted, composition.Row{ID: plugin + origin, Plugin: plugin, Origin: origin})
	}
	s.comp.Commit(s.gen)
}

// activate says in the committed generation whether the row that keep holds is ACTIVE.
func (s *site) activate(plugin, origin string, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.gen.Rows {
		if r.Plugin == plugin && r.Origin == origin {
			s.gen.Rows[i].State = map[bool]kernel.State{true: kernel.Active, false: kernel.Pending}[active]
		}
	}
	s.comp.Commit(s.gen)
}

func (s *site) addr(l httpdef.Listener) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addrs[string(l)]
}

// admin is what the row wrote of its internal listener.
func (s *site) admin() (at httpdef.Admin) {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.home, "run", httpdef.AdminFile))
	if err == nil {
		err = json.Unmarshal(b, &at)
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return at
}

// knows is a client configuration that takes the certificate of at and no other.
func knows(at httpdef.Admin) *tls.Config {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(at.Certificate))
	return &tls.Config{RootCAs: roots}
}

// do sends r over TCP, and to the internal listener over TLS, with its path as it stands and follows
// no redirect.
func (s *site) do(l httpdef.Listener, r *nethttp.Request) *nethttp.Response {
	s.t.Helper()
	r.RequestURI, r.URL.Scheme, r.URL.Host = "", "http", s.addr(l)
	if r.URL.Path == "*" {
		r.URL.Opaque = "*"
	}
	tr := &nethttp.Transport{DisableKeepAlives: true}
	if l == httpdef.Internal {
		r.URL.Scheme, tr.TLSClientConfig = "https", knows(s.admin())
	}
	res, err := tr.RoundTrip(r)
	if err != nil {
		s.t.Fatal(err)
	}
	return res
}

// records reads the records "http listener open" of the row, and counts its warnings of a refusal.
type records struct{ s *site }

func (records) Enabled(context.Context, slog.Level) bool { return true }
func (r records) WithAttrs([]slog.Attr) slog.Handler     { return r }
func (r records) WithGroup(string) slog.Handler          { return r }
func (r records) Handle(_ context.Context, rec slog.Record) error {
	if rec.Message == "http request refused" && rec.Level >= slog.LevelWarn {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		r.s.warns++
	}
	if rec.Message != "http listener open" {
		return nil
	}
	at := map[string]string{}
	rec.Attrs(func(a slog.Attr) bool { at[a.Key] = a.Value.String(); return true })
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.addrs[at["listener"]] = at["addr"]
	return nil
}

// verifies mounts a verifier that knows the scheme Seen, refuses it, and sends the certificate of
// the listener that its request came in on.
func (s *site) verifies() <-chan []byte {
	s.t.Helper()
	v := seer(make(chan []byte, 1))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/seer", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, "seer", v) }}))
	return v
}

type seer chan []byte

func (seer) Mine(_ context.Context, r *nethttp.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), "Seen ")
}

func (v seer) Verify(ctx context.Context, _ *nethttp.Request) (identities.Claim, error) {
	v <- httpdef.Certificate(ctx)
	return identities.Claim{}, errors.New("nobody")
}
