// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"maps"
	nethttp "net/http"
	"slices"
	"sync"
	"sync/atomic"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// owner is the row of a route as the committed generation names it: its plugin id in the
// module table and the artifact it came with, "" for none. Two rows of one plugin under one
// origin are one owner.
type owner struct{ plugin, origin string }

// route is one entry of a table. The handler of the definition's Route is dropped when it
// is added: nothing here can call it before S5 (ADR-064 decision 17).
type route struct {
	httpdef.Route
	owner owner
	c     *kernel.Context // of the registrant; nil once it withdrew the route
}

// active says whether the registrant takes calls. The lease ends at once: no handler runs
// under it before S5.
func (r *route) active() bool {
	if r.c == nil {
		return false
	}
	leave, ok := r.c.Enter()
	if ok {
		leave()
	}
	return ok
}

// table is one immutable state of the routes of a listener. The muxes only name the pattern
// that a request matches: live among the live routes, and each of gone among those and the
// withdrawn ones of one owner. A pattern that says less of a path is no conflict.
type table struct {
	routes map[string]*route // by pattern
	live   *nethttp.ServeMux
	gone   map[owner]*nethttp.ServeMux
}

// match returns the route that the request matches in mux, or nil. It serves nothing: the
// handler that a mux answers for an unclean path is a redirect, and that is an answer too.
func (t *table) match(mux *nethttp.ServeMux, r *nethttp.Request) *route {
	_, pattern := mux.Handler(r)
	return t.routes[pattern]
}

// routes is the copy-on-write route table of one listener: ServeMux has no removal, so each
// change builds the next one (03-c3-kernel.md:109).
type routes struct {
	mu  sync.Mutex // of the writers
	now atomic.Pointer[table]
}

func newRoutes() *routes {
	r := &routes{}
	r.now.Store(&table{live: nethttp.NewServeMux()})
	return r
}

// add puts rt in the table. A withdrawn route under its pattern leaves for it.
func (rs *routes) add(rt *route) error {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if old := rs.now.Load().routes[rt.Pattern]; old != nil && old.c != nil {
		return fmt.Errorf("%w: %s belongs to %s", httpdef.ErrRoute, httpdef.Label(rt.Route), old.owner.plugin)
	}
	return rs.swap(rt.Pattern, rt)
}

// withdraw keeps the mark of rt, whose registrant unloads, unless another route took over.
func (rs *routes) withdraw(rt *route) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.now.Load().routes[rt.Pattern] == rt {
		_ = rs.swap(rt.Pattern, &route{Route: rt.Route, owner: rt.owner}) // fewer live routes never conflict
	}
}

// forget drops the withdrawn routes of o in t, since o is in no generation.
func (rs *routes) forget(t *table, o owner) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for p, rt := range t.routes {
		if rt.c == nil && rt.owner == o && rs.now.Load().routes[p] == rt {
			_ = rs.swap(p, nil)
		}
	}
}

// swap builds the next table with to under pattern, or without it when to is nil. A withdrawn
// route that conflicts with a live one is dropped: its row came back with another pattern, or
// another row has the path now. rs.mu is held.
func (rs *routes) swap(pattern string, to *route) error {
	old := maps.Clone(rs.now.Load().routes)
	if old == nil {
		old = map[string]*route{}
	}
	delete(old, pattern)
	if to != nil {
		old[pattern] = to
	}
	next := &table{routes: map[string]*route{}, live: nethttp.NewServeMux(), gone: map[owner]*nethttp.ServeMux{}}
	for p, rt := range old {
		if rt.c != nil {
			if err := rt.AddTo(next.live); err != nil {
				return err
			}
			next.routes[p] = rt
		}
	}
	live := slices.Collect(maps.Values(next.routes))
	for p, rt := range old {
		if rt.c != nil {
			continue
		}
		mux := next.gone[rt.owner]
		if mux == nil {
			mux = nethttp.NewServeMux()
			for _, l := range live {
				_ = l.AddTo(mux) // which next.live has taken
			}
			next.gone[rt.owner] = mux
		}
		if rt.AddTo(mux) == nil {
			next.routes[p] = rt
		}
	}
	rs.now.Store(next)
	return nil
}
