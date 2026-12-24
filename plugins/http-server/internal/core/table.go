// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"maps"
	nethttp "net/http"
	"sync"
	"sync/atomic"
	"time"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// owner is the row of a route as the committed generation names it: its plugin id in the
// module table, the artifact it came with, "" for none, and the tenant of the tree that it is
// in, "" for a row of the process. Two rows of one plugin under one origin are one owner.
type owner struct{ plugin, origin, tenant string }

// route is one entry of a table. The one of a registrant that left holds no handler.
type route struct {
	httpdef.Route
	owner owner
	c     *kernel.Context // of the registrant; nil once it withdrew the route

	mu    sync.Mutex
	calls map[*context.CancelFunc]bool // of the handlers that run
	idle  chan struct{}                // set once the registrant unloads, and closed once none runs
}

// active says whether the registrant takes calls.
func (r *route) active() bool {
	leave, ok := r.enter()
	if ok {
		leave()
	}
	return ok
}

func (r *route) enter() (leave func(), ok bool) {
	if r.c == nil {
		return nil, false
	}
	return r.c.Enter()
}

// call returns the context of one call of the handler, which done ends. ok is false once the
// registrant unloads.
func (r *route) call(ctx context.Context) (_ context.Context, done func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.idle != nil {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	r.calls[&cancel] = true
	return ctx, func() {
		cancel()
		r.mu.Lock()
		defer r.mu.Unlock()
		if delete(r.calls, &cancel); r.idle != nil && len(r.calls) == 0 {
			close(r.idle)
		}
	}, true
}

// watch ends the handlers that still run drainWait after the registrant began to unload. The
// unload waits for the lease of each, and a live view ends by its context alone.
func (r *route) watch() (err error) {
	defer func() { // Go has no other way to refuse a fiber that is leaving
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", kernel.ErrInactiveEffect, p)
		}
	}()
	r.c.Go("calls of "+r.Pattern, func(ctx context.Context) error {
		<-ctx.Done()
		r.mu.Lock()
		r.idle = make(chan struct{})
		if len(r.calls) == 0 {
			close(r.idle)
		}
		r.mu.Unlock()
		late := time.NewTimer(drainWait)
		defer late.Stop()
		select {
		case <-r.idle:
		case <-late.C:
			r.mu.Lock()
			defer r.mu.Unlock()
			for cancel := range r.calls {
				(*cancel)()
			}
		}
		return nil
	})
	return nil
}

// index is some routes of a listener by what their patterns match. A pattern that says less of
// a path than another one is no conflict.
type index struct {
	mux    *nethttp.ServeMux
	routes map[string]*route // by pattern
}

func newIndex() *index { return &index{nethttp.NewServeMux(), map[string]*route{}} }

func (x *index) add(rt *route) error {
	if err := rt.AddTo(x.mux); err != nil {
		return err
	}
	x.routes[rt.Pattern] = rt
	return nil
}

// match returns the route that the request matches, or nil. It serves nothing: the handler
// that a mux answers for an unclean path is a redirect, and that is an answer too.
func (x *index) match(r *nethttp.Request) *route {
	_, pattern := x.mux.Handler(r)
	return x.routes[pattern]
}

// sight is what the callers of one tenant see of a table: the routes of the process and those
// that its tree registered. live holds the live routes, and each of gone those and the
// withdrawn ones of one owner.
type sight struct {
	live *index
	gone map[owner]*index
}

// slot is where a route is filed: two trees may each have the same pattern.
type slot struct{ tenant, pattern string }

// table is one immutable state of the routes of a listener. sights holds one for each tenant
// whose tree has a route, live or withdrawn, and under "" that of everybody else.
type table struct {
	routes map[slot]*route
	sights map[string]*sight
}

// of returns what the callers of tenant see.
func (t *table) of(tenant string) *sight {
	if s := t.sights[tenant]; s != nil {
		return s
	}
	return t.sights[""]
}

// routes is the copy-on-write route table of one listener: ServeMux has no removal, so each
// change builds the next one (03-c3-kernel.md:109).
type routes struct {
	mu  sync.Mutex // of the writers
	now atomic.Pointer[table]
}

func newRoutes() *routes {
	r := &routes{}
	r.now.Store(&table{sights: map[string]*sight{"": {live: newIndex()}}})
	return r
}

// add puts rt in the table. A withdrawn route under its pattern leaves for it.
func (rs *routes) add(rt *route) error {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	at := slot{rt.owner.tenant, rt.Pattern}
	if old := rs.now.Load().routes[at]; old != nil && old.c != nil {
		return fmt.Errorf("%w: %s belongs to %s", httpdef.ErrRoute, httpdef.Label(rt.Route), old.owner.plugin)
	}
	return rs.swap(at, rt)
}

// withdraw keeps the mark of rt, whose registrant unloads, unless another route took over.
func (rs *routes) withdraw(rt *route) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	at := slot{rt.owner.tenant, rt.Pattern}
	if rs.now.Load().routes[at] == rt {
		mark := &route{Route: rt.Route, owner: rt.owner}
		mark.Handler = nethttp.NotFoundHandler()
		_ = rs.swap(at, mark) // fewer live routes never conflict
	}
}

// forget drops the withdrawn routes of o in t, since o is in no generation.
func (rs *routes) forget(t *table, o owner) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for at, rt := range t.routes {
		if rt.c == nil && rt.owner == o && rs.now.Load().routes[at] == rt {
			_ = rs.swap(at, nil)
		}
	}
}

// swap builds the next table with to in the slot at, or without it when to is nil. Two live
// routes that one caller sees must not conflict. A withdrawn route that conflicts with a live
// one is dropped: its row came back with another pattern, or another row has the path now.
// rs.mu is held.
//
// ponytail: each change builds the sight of every tenant again, over all of its routes. Build
// those of the owner alone when many trees register routes.
func (rs *routes) swap(at slot, to *route) error {
	next := &table{routes: maps.Clone(rs.now.Load().routes), sights: map[string]*sight{}}
	if next.routes == nil {
		next.routes = map[slot]*route{}
	}
	delete(next.routes, at)
	if to != nil {
		next.routes[at] = to
	}
	tenants := map[string]bool{"": true}
	for at := range next.routes {
		tenants[at.tenant] = true
	}
	for tenant := range tenants {
		s, err := see(next.routes, tenant)
		if err != nil {
			return err
		}
		next.sights[tenant] = s
	}
	for at, rt := range next.routes {
		if rt.c == nil && next.sights[at.tenant].gone[rt.owner].routes[at.pattern] != rt {
			delete(next.routes, at)
		}
	}
	rs.now.Store(next)
	return nil
}

// see builds the sight of tenant from all routes.
func see(all map[slot]*route, tenant string) (*sight, error) {
	s := &sight{live: newIndex(), gone: map[owner]*index{}}
	seen := func(at slot) bool { return at.tenant == "" || at.tenant == tenant }
	for at, rt := range all {
		if rt.c != nil && seen(at) {
			if err := s.live.add(rt); err != nil {
				return nil, err
			}
		}
	}
	for at, rt := range all {
		if rt.c != nil || !seen(at) {
			continue
		}
		x := s.gone[rt.owner]
		if x == nil {
			x = newIndex()
			for _, live := range s.live.routes {
				_ = x.add(live) // which s.live has taken
			}
			s.gone[rt.owner] = x
		}
		_ = x.add(rt) // or it is left out
	}
	return s, nil
}
