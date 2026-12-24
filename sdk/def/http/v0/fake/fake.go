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
	kept     map[owner]bool    // and whether the row is ACTIVE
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
		Apply:    func(c *kernel.Context, _ any) error { return httpdef.Key.ProvideFor(c, f.view(c)) },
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
	delete(f.kept, owner{plugin, origin})
	if held {
		f.kept[owner{plugin, origin}] = false
	}
}

// Active says whether a row that Keep holds is ACTIVE in the generation: it is not at first.
func (f *Fake) Active(plugin, origin string, active bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, held := f.kept[owner{plugin, origin}]; held {
		f.kept[owner{plugin, origin}] = active
	}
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
	serve, identify := f.mux(l), f.identify
	match := func(mux *nethttp.ServeMux) *route {
		_, pattern := mux.Handler(r)
		return f.routes[httpdef.Label(httpdef.Route{Listener: l, Pattern: pattern})]
	}
	rt := match(serve)
	served := rt != nil
	declared := served && f.holds(rt.owner)
	for o, up := range f.kept { // the row of a withdrawn route that says more may be about to come back
		if gone := match(f.mux(l, o)); gone != nil && gone.c == nil && (!served || !up && o != rt.owner) {
			rt, declared = gone, true
			break
		}
	}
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
				serve.ServeHTTP(w, r.WithContext(ctx))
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

func (f *Fake) holds(o owner) bool { _, held := f.kept[o]; return held }

// mux holds the live routes of l, and the withdrawn ones of gone that still fit beside them.
// f.mu is held.
func (f *Fake) mux(l httpdef.Listener, gone ...owner) *nethttp.ServeMux {
	mux := nethttp.NewServeMux()
	for _, live := range []bool{true, false} {
		for _, rt := range f.routes {
			if rt.Listener == l && (rt.c != nil) == live && (live || slices.Contains(gone, rt.owner)) {
				_ = rt.AddTo(mux)
			}
		}
	}
	return mux
}

// view is what one row resolves: it owns the routes that it hands to Handle, whatever
// context that gets (ADR-064 decision 3).
type view struct {
	f      *Fake
	act    *kernel.Context
	entry  kernel.Entry
	origin string
}

func (f *Fake) view(act *kernel.Context) func(*kernel.Context) httpdef.Routes {
	return func(caller *kernel.Context) httpdef.Routes {
		entry, _ := kernel.EntryOf(caller)
		origin, _ := loader.OriginScope.From(caller)
		return view{f, act, entry, origin}
	}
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
			info, _ := f.lookup(v.entry, v.origin)
			rt.owner = owner{info.ID, v.origin}
		}
		if err := r.AddTo(f.mux(r.Listener)); err != nil {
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
