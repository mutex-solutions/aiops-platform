// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the http definition: a route is an effect of the row
// that registers it, it answers 503 while the committed generation holds a row that is not
// active, and no handler runs for a request that nothing identified (ADR-064 decision 17;
// 07-c4-plugin-sdk.md §8.2). Each case mounts a provider of its own.
package conformance

import (
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/scopetest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own, in a process that opens the
// three listeners and has nothing that identifies a request.
type Mount func(t *testing.T) *Subject

// Subject is one mounted provider with what the cases need around it.
type Subject struct {
	Site     *Site
	Provider *kernel.Fiber
	// Do sends r, a request of httptest.NewRequest whose path goes out as it stands, to the
	// listener and returns its answer. It follows no redirect.
	Do func(l httpdef.Listener, r *nethttp.Request) *nethttp.Response
	// Keep says whether the committed generation holds a row of plugin under the artifact
	// origin, or of the plugin alone with none. It holds none at first.
	Keep func(plugin, origin string, held bool)
	// Active says whether the row that Keep put there is ACTIVE in that generation, which
	// no row is at first.
	Active func(plugin, origin string, active bool)
}

// Site is a root with the rows that register routes on it.
type Site struct {
	root   *kernel.Root
	scopes *scopetest.Scopes
}

// NewSite prepares root, on which nothing else provides loader.Key.
func NewSite(t *testing.T, root *kernel.Root) *Site {
	return &Site{root: root, scopes: scopetest.New(t, root)}
}

// Table answers for the rows of the site, and for any other entry as the provider own.
func (s *Site) Table(own string) func(kernel.Entry, string) (launch.ModuleInfo, bool) {
	return s.scopes.Table(own, httpdef.Key.Name())
}

const (
	app    = "conformance/app"
	other  = "conformance/other"
	third  = "conformance/third"
	origin = "conformance/artifact"
)

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "http", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Subject)
		}{
			{"http.O1 a route is an effect of the row that registers it", effect},
			{"http.O2 a declared route whose owner is not active answers 503", inactive},
			{"http.O3 no handler runs without identity", unidentified},
			{"http.O4 a route that is malformed, conflicts or is taken is refused", refused},
			{"http.O5 an unknown path, method or listener answers 404", unknown},
			{"http.O6 a withdrawn route hides no live route that serves its path", hidden},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, mount(t)) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "http.G1 Handle fails on a released provider and on an unloading row", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "http.G2 no side door", func(t *testing.T) {
			s := mount(t)
			if doors := deftest.SideDoors[httpdef.Routes](s.row(t, app, "").view); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// row is a mounted row that uses the provider.
type row struct {
	s    *Subject
	c    *kernel.Context
	view httpdef.Routes
}

// row mounts a row of plugin under the artifact origin, or alone with none.
func (s *Subject) row(t *testing.T, plugin, origin string) row {
	t.Helper()
	c, v := scopetest.Mount(s.Site.scopes, httpdef.Key, kernel.Define(kernel.Plugin{ID: plugin}), origin)
	return row{s, c, v}
}

// leave unloads the row and waits for it.
func (r row) leave(t *testing.T) {
	t.Helper()
	if err := r.c.Dispose(); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Site.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// ledger lists the effects of every fiber.
func (s *Subject) ledger(t *testing.T) []string {
	t.Helper()
	ins, err := s.Site.root.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range ins.Fibers {
		out = append(out, f.Effects...)
	}
	return out
}

func on(l httpdef.Listener, pattern string) httpdef.Route {
	return httpdef.Route{Listener: l, Pattern: pattern, Handler: nethttp.NotFoundHandler()}
}

func (r row) handle(t *testing.T, routes ...httpdef.Route) {
	t.Helper()
	for _, rt := range routes {
		if err := r.view.Handle(r.c, rt); err != nil {
			t.Fatalf("Handle of %s = %v", httpdef.Label(rt), err)
		}
	}
}

// answers fails unless the answer has the status, with the header that belongs to it.
func (s *Subject) answers(t *testing.T, l httpdef.Listener, method, path string, status int) {
	t.Helper()
	req := httptest.NewRequest(method, "/", nil)
	req.URL.Path = path
	res := s.Do(l, req)
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode != status {
		t.Errorf("%s %s on %s = %d; want %d", method, path, l, res.StatusCode, status)
	}
	if status == nethttp.StatusUnauthorized && res.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("%s %s on %s: 401 with no WWW-Authenticate", method, path, l)
	}
	if status == nethttp.StatusServiceUnavailable && res.Header.Get("Retry-After") == "" {
		t.Errorf("%s %s on %s: 503 with no Retry-After", method, path, l)
	}
}

func effect(t *testing.T, s *Subject) {
	r := on(httpdef.Public, "GET /things/{id}")
	s.Keep(app, "", true)
	a := s.row(t, app, "")
	a.handle(t, r)
	if got := s.ledger(t); !slices.Contains(got, httpdef.Label(r)) {
		t.Errorf("the ledger holds %q; want %q", got, httpdef.Label(r))
	}
	s.answers(t, httpdef.Public, "GET", "/things/1", 401)
	s.Keep(app, "", false)
	a.leave(t)
	if got := s.ledger(t); slices.Contains(got, httpdef.Label(r)) {
		t.Errorf("the ledger holds %q after the row left", got)
	}
	s.answers(t, httpdef.Public, "GET", "/things/1", 404)
	s.Keep(other, "", true)
	s.row(t, other, "").handle(t, r) // and the pattern is free
	s.answers(t, httpdef.Public, "GET", "/things/1", 401)
}

func inactive(t *testing.T, s *Subject) {
	s.Keep(app, "", true)
	s.Keep(app, origin, true)
	plain, packed := s.row(t, app, ""), s.row(t, app, origin)
	plain.handle(t, on(httpdef.Public, "GET /plain"))
	packed.handle(t, on(httpdef.Public, "GET /packed"))
	packed.leave(t)
	s.answers(t, httpdef.Public, "GET", "/packed", 503)
	s.answers(t, httpdef.Public, "GET", "/plain", 401)
	s.answers(t, httpdef.Public, "GET", "/neither", 404)
	s.row(t, app, origin).handle(t, on(httpdef.Public, "GET /packed"))
	s.answers(t, httpdef.Public, "GET", "/packed", 401)

	// The row under the artifact is not the row of the plugin alone.
	plain.leave(t)
	s.answers(t, httpdef.Public, "GET", "/plain", 503)
	s.Keep(app, "", false)
	s.answers(t, httpdef.Public, "GET", "/plain", 404)

	// A row that registers its route while a key is there stays when the key leaves.
	key := kernel.NewKey[int]("conformance.key", 0)
	provider := s.Site.root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/key", Provides: []kernel.AnyKey{key},
		Apply: func(c *kernel.Context, _ any) error { return key.Provide(c, 1) }}), nil)
	deftest.Active(t, provider)
	s.Keep(other, "", true)
	b := s.row(t, other, "")
	deftest.Active(t, b.c.When([]kernel.Dep{kernel.Need(key)}, func(w *kernel.Context) error {
		return httpdef.Key.Of(w).Handle(w, on(httpdef.Internal, "GET /later"))
	}))
	s.answers(t, httpdef.Internal, "GET", "/later", 401)
	deftest.Dispose(t, s.Site.root, provider)
	s.answers(t, httpdef.Internal, "GET", "/later", 503)

	// A row that comes back with another pattern for the same paths is not in its own way.
	b.handle(t, on(httpdef.Internal, "GET /{page}"))
	b.handle(t, on(httpdef.Public, "GET /a/{x}"))
	b.leave(t)
	b = s.row(t, other, "")
	b.handle(t, on(httpdef.Public, "GET /a/{y}"))
	s.answers(t, httpdef.Public, "GET", "/a/1", 401)
}

func hidden(t *testing.T, s *Subject) {
	special, all := on(httpdef.Public, "GET /hooks/special"), on(httpdef.Public, "GET /hooks/{source}")
	both := func(status int) {
		t.Helper()
		s.answers(t, httpdef.Public, "GET", "/hooks/other", 401)
		for range 2 {
			s.answers(t, httpdef.Public, "GET", "/hooks/special", status)
		}
	}
	s.Keep(app, "", true)
	s.Keep(other, "", true)
	a, b := s.row(t, app, ""), s.row(t, other, "")
	a.handle(t, special)
	b.handle(t, all)
	both(401)
	b.leave(t)
	s.answers(t, httpdef.Public, "GET", "/hooks/other", 503)
	s.answers(t, httpdef.Public, "GET", "/hooks/special", 401) // served, though a withdrawn pattern matches it too
	b = s.row(t, other, "")
	b.handle(t, all)
	a.leave(t)
	both(503) // the row of the route is about to come back
	s.Keep(app, "", false)
	both(401) // it is not

	// A row that comes back with a pattern that says less in place of one that says more.
	b.leave(t)
	b = s.row(t, other, "")
	b.handle(t, special)
	b.leave(t)
	b = s.row(t, other, "")
	b.handle(t, all)
	both(401)

	// A row that is ACTIVE again without the route holds it back for no other row, and answers
	// for a path of its own that nothing else serves.
	s.Keep(app, "", true)
	s.row(t, app, "").leave(t)
	a = s.row(t, app, "")
	gone := on(httpdef.Public, "GET /gone")
	a.handle(t, special, gone)
	a.leave(t)
	both(503)
	s.row(t, app, "")
	s.Active(app, "", true)
	both(401)
	s.answers(t, httpdef.Public, "GET", "/gone", 503)

	// Nor does the route of a row that runs no more stand before one that is about to come
	// back, whatever live route is behind both.
	s.Keep(app, "", false)
	s.Keep(third, "", true)
	b.leave(t)
	s.answers(t, httpdef.Public, "GET", "/hooks/other", 503)
	s.answers(t, httpdef.Public, "GET", "/hooks/special", 503)
	s.row(t, third, "").handle(t, on(httpdef.Public, "GET /{path...}"))
	s.answers(t, httpdef.Public, "GET", "/hooks", 401)
	s.answers(t, httpdef.Public, "GET", "/hooks/other", 503)
	s.answers(t, httpdef.Public, "GET", "/hooks/special", 503)
}

func unidentified(t *testing.T, s *Subject) {
	var calls atomic.Int32
	counted := func(l httpdef.Listener, pattern string) httpdef.Route {
		return httpdef.Route{Listener: l, Pattern: pattern, Handler: nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) { calls.Add(1) })}
	}
	s.Keep(app, "", true)
	a := s.row(t, app, "")
	listeners := []httpdef.Listener{httpdef.Public, httpdef.Internal, httpdef.Edge}
	for _, l := range listeners {
		a.handle(t, counted(l, "/any"), counted(l, "GET /one/{id}"), counted(l, "POST /one/{id}"), counted(l, "/tree/"), counted(l, "GET /b"))
	}
	for _, l := range listeners {
		for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "QUERY"} {
			s.answers(t, l, method, "/any", 401)
			s.answers(t, l, method, "/tree/x/y", 401)
			s.answers(t, l, method, "/tree", 401) // a redirect is an answer too
		}
		s.answers(t, l, "GET", "/one/7", 401)
		s.answers(t, l, "POST", "/one/7", 401)
		s.answers(t, l, "GET", "//a/../b", 401)
		s.answers(t, l, "GET", "/tree//x/../y", 401)
	}
	req := httptest.NewRequest("GET", "/any", nil)
	req.Header.Set("Authorization", "Bearer anything")
	res := s.Do(httpdef.Public, req)
	res.Body.Close()
	if res.StatusCode != nethttp.StatusUnauthorized {
		t.Errorf("a token that nothing verifies = %d; want 401", res.StatusCode)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("%d handlers ran; want none", n)
	}
}

func refused(t *testing.T, s *Subject) {
	s.Keep(app, "", true)
	a, b := s.row(t, app, ""), s.row(t, other, "")
	a.handle(t, on(httpdef.Public, "GET /things/{id}"), on(httpdef.Public, "GET /both/{x}"))
	refuse := func(r httpdef.Route, want error) {
		t.Helper()
		if err := b.view.Handle(b.c, r); !errors.Is(err, want) {
			t.Errorf("Handle of %s = %v; want %v", httpdef.Label(r), err, want)
		}
		if n := len(slices.DeleteFunc(s.ledger(t), func(l string) bool { return !strings.HasPrefix(l, "http:") })); n != 2 {
			t.Errorf("the ledger holds %d routes after the refusal of %s; want 2", n, httpdef.Label(r))
		}
	}
	// "/{x}/both" and "/both/{x}" each match /both/both.
	for _, pattern := range []string{"", " ", "GET", "GET ", "things", "GET things", "/things/{id", "/{id}/{id}", "/{a...}/b", "G@T /x",
		"example.com/things", "GET example.com/things", "GET /things/{id}", "GET /things/{name}", "GET /{x}/both", "GET  /things/{id}"} {
		refuse(on(httpdef.Public, pattern), httpdef.ErrRoute)
	}
	refuse(httpdef.Route{Listener: httpdef.Public, Pattern: "GET /nothing"}, httpdef.ErrRoute)
	refuse(on("admin", "GET /x"), httpdef.ErrListener)
	refuse(on("", "GET /x"), httpdef.ErrListener)
	s.answers(t, httpdef.Public, "GET", "/things/1", 401)
	s.answers(t, httpdef.Public, "GET", "/nothing", 404)
	b.handle(t, on(httpdef.Internal, "GET /things/{id}"), on(httpdef.Public, "POST /things/{id}"), on(httpdef.Public, "GET /things/new"))
}

func unknown(t *testing.T, s *Subject) {
	s.Keep(app, "", true)
	listeners := []httpdef.Listener{httpdef.Public, httpdef.Internal, httpdef.Edge}
	for _, l := range listeners {
		s.answers(t, l, "GET", "/", 404)
	}
	a := s.row(t, app, "")
	for _, l := range listeners {
		a.handle(t, on(l, "GET /only/"+string(l)))
	}
	for _, l := range listeners {
		for _, path := range listeners {
			want := nethttp.StatusNotFound
			if path == l {
				want = nethttp.StatusUnauthorized
			}
			s.answers(t, l, "GET", "/only/"+string(path), want)
		}
		s.answers(t, l, "POST", "/only/"+string(l), 404)
		s.answers(t, l, "OPTIONS", "*", 404)
		s.answers(t, l, "GET", "/only", 404)
	}
}

func released(t *testing.T, s *Subject) {
	s.Keep(app, "", true)
	a, b := s.row(t, app, ""), s.row(t, other, "")
	b.leave(t)
	if err := a.view.Handle(b.c, on(httpdef.Public, "GET /late")); !errors.Is(err, kernel.ErrInactiveEffect) {
		t.Errorf("Handle on a row that unloaded = %v; want ErrInactiveEffect", err)
	}
	s.answers(t, httpdef.Public, "GET", "/late", 404)
	deftest.Dispose(t, s.Site.root, s.Provider)
	if err := deftest.ReadError(func() { httpdef.Key.Of(a.c) }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the key = %v; want ErrInactive", err)
	}
	if err := a.view.Handle(a.c, on(httpdef.Public, "GET /x")); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Handle on a released provider = %v; want ErrInactive", err)
	}
}
