// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the http definition: a router over net/http/
// httptest with no socket (07-c4-plugin-sdk.md:1476; ADR-064 decision 17). It fails closed
// as the real provider does until a test names who a request is with Identify. It imports
// the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"maps"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"sync"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake serves the three listeners in memory.
type Fake struct {
	mu       sync.Mutex
	routes   map[string]*route // by label; a withdrawn one stays
	kept     map[owner]bool
	lookup   func(kernel.Entry, string) (launch.ModuleInfo, bool)
	identify func(*nethttp.Request) (context.Context, bool)
}

// owner is a row as the committed generation names it.
type owner struct{ plugin, origin string }

type route struct {
	httpdef.Route
	c     *kernel.Context // nil once it is withdrawn
	owner owner
}

// New returns the fake and the plugin that provides http.Key. It takes no argument, so the
// generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{routes: map[string]*route{}, kept: map[owner]bool{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/http-fake",
		Provides: []kernel.AnyKey{httpdef.Key},
		Apply:    func(c *kernel.Context, _ any) error { return httpdef.Key.Provide(c, view{f, c}) },
	})
}

// Modules sets the lookup of the module table that names the owner of a route.
func (f *Fake) Modules(lookup func(kernel.Entry, string) (launch.ModuleInfo, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookup = lookup
}

// Keep says whether the committed generation holds a row of the plugin under the artifact
// origin, or of the plugin alone with none, by the ids that Modules gives. It holds none
// until a test says so, so a route is unknown once its row left.
func (f *Fake) Keep(plugin, origin string, held bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kept[owner{plugin, origin}] = held
}

// Identify sets the identity step: fn returns the context that the handler runs under, with
// the handle that a provider mints, or false for a request to refuse with 401. With none
// every request is refused.
func (f *Fake) Identify(fn func(*nethttp.Request) (context.Context, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.identify = fn
}

// Inventory lists the labels of the live routes, sorted.
func (f *Fake) Inventory() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, l := range slices.Sorted(maps.Keys(f.routes)) {
		if f.routes[l].c != nil {
			out = append(out, l)
		}
	}
	return out
}

// Do answers r, a request of httptest.NewRequest, as the listener l does.
func (f *Fake) Do(l httpdef.Listener, r *nethttp.Request) *nethttp.Response {
	w := httptest.NewRecorder()
	f.mu.Lock()
	mux, identify := f.mux(l, true, false), f.identify
	_, pattern := mux.Handler(r)
	rt := f.routes[httpdef.Label(httpdef.Route{Listener: l, Pattern: pattern})]
	declared := rt != nil && f.kept[rt.owner]
	f.mu.Unlock()
	leave, live := func() {}, false
	if rt != nil && rt.c != nil {
		leave, live = rt.c.Enter()
	}
	switch {
	case live:
		defer leave()
		if identify != nil {
			if ctx, ok := identify(r); ok {
				mux.ServeHTTP(w, r.WithContext(ctx))
				break
			}
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		nethttp.Error(w, "unauthorized", nethttp.StatusUnauthorized)
	case declared:
		w.Header().Set("Retry-After", "1")
		nethttp.Error(w, "the owner of the route is not active", nethttp.StatusServiceUnavailable)
	default:
		nethttp.NotFound(w, r)
	}
	return w.Result()
}

// mux holds the routes of l: for each of live, the live ones or the withdrawn ones that
// still fit beside those before them. f.mu is held.
func (f *Fake) mux(l httpdef.Listener, live ...bool) *nethttp.ServeMux {
	mux := nethttp.NewServeMux()
	for _, live := range live {
		for _, rt := range f.routes {
			if rt.Listener == l && (rt.c != nil) == live {
				_ = rt.AddTo(mux)
			}
		}
	}
	return mux
}

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) Handle(c *kernel.Context, r httpdef.Route) error {
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := r.AddTo(nethttp.NewServeMux()); err != nil {
		return err
	}
	f, label, rt := v.f, httpdef.Label(r), &route{Route: r, c: c}
	return c.Effect(label, func() (kernel.Disposer, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.lookup != nil {
			entry, _ := kernel.EntryOf(c)
			origin, _ := loader.OriginScope.From(c)
			info, _ := f.lookup(entry, origin)
			rt.owner = owner{info.ID, origin}
		}
		if err := r.AddTo(f.mux(r.Listener, true)); err != nil {
			return nil, err
		}
		f.routes[label] = rt
		return func(context.Context) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.routes[label] == rt {
				f.routes[label] = &route{Route: r, owner: rt.owner}
			}
			return nil
		}, nil
	})
}
