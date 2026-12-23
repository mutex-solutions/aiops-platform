// SPDX-License-Identifier: Apache-2.0

// Package core is the listeners and the route table of http-server (ADR-064 decision 17).
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"slices"
	"strconv"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The fixed bounds of a connection. The server has no write timeout: a live view over SSE is
// a route (03-c3-kernel.md:109), whose handler will clear the bound of an answer (S5).
const (
	headerWait = 10 * time.Second
	bodyWait   = 5 * time.Second          // what is left of the body of a request that is refused
	answerWait = bodyWait + 5*time.Second // the refusal, after that
	idleWait   = 2 * time.Minute
	maxHeader  = 64 << 10
	drainWait  = 3 * time.Second // the answers under way when the row unloads, inside the 5 s of a restart (ADR-064 decision 40)
)

// retryAfter is the Retry-After of a 503, in seconds: a row that restarts is back in less.
const retryAfter = "5"

// opens says which listeners a role opens (03-c3-kernel.md §9). The worker role opens none:
// its health route comes with identities, at S5 (ADR-064 decision 17).
func opens(role string) []httpdef.Listener {
	switch role {
	case "", launch.RoleAll:
		return []httpdef.Listener{httpdef.Public, httpdef.Internal, httpdef.Edge}
	case "api":
		return []httpdef.Listener{httpdef.Public, httpdef.Internal}
	case "edge":
		return []httpdef.Listener{httpdef.Edge}
	}
	return nil
}

// Server holds the route tables over the activations of the row, so that a route whose
// owner has not come back yet answers 503 after a restart of http-server, and not 404. An
// activation leaves only withdrawn routes, which name a row and a pattern.
type Server struct{ tables map[httpdef.Listener]*routes }

// New returns the server of one plugin value.
func New() *Server {
	s := &Server{tables: map[httpdef.Listener]*routes{}}
	for _, l := range opens(launch.RoleAll) {
		s.tables[l] = newRoutes()
	}
	return s
}

// active is one activation.
type active struct {
	act  *kernel.Context
	rows composition.Reader
	open map[httpdef.Listener]*routes
	took metrics.Instrument
}

// view is what one row resolves. The row that owns its routes is read when the view is made,
// and never from the context that Handle gets (ADR-064 decision 3).
type view struct {
	a     *active
	owner owner
	known bool // the module table holds the row
}

// Apply opens the listeners of the role at the addresses of listen and provides http.
func (s *Server) Apply(c *kernel.Context, listen map[httpdef.Listener]string) error {
	role, _ := launch.CmdlineKey.Of(c).Flag("role")
	log := kernel.LoggerKey.Of(c).For(c)
	a := &active{act: c, rows: composition.Key.Of(c), open: map[httpdef.Listener]*routes{},
		took: metrics.For(c).Histogram("aiops_http_request_seconds", "The time of a request, by the class of its status code.", nil, "listener", "code")}
	modules := launch.ModuleTableKey.Of(c)
	sockets := map[httpdef.Listener]net.Listener{}
	for _, l := range opens(role) {
		if err := c.Effect("http listener "+string(l), func() (kernel.Disposer, error) {
			ln, err := net.Listen("tcp", listen[l])
			if err != nil {
				return nil, fmt.Errorf("http-server: the %s listener: %w", l, err)
			}
			a.open[l], sockets[l] = s.tables[l], ln
			return func(context.Context) error {
				if err := ln.Close(); !errors.Is(err, net.ErrClosed) { // the server closed it first
					return err
				}
				return nil
			}, nil
		}); err != nil {
			return err
		}
	}
	if err := httpdef.Key.ProvideFor(c, func(caller *kernel.Context) httpdef.Routes {
		entry, _ := kernel.EntryOf(caller)
		origin, _ := loader.OriginScope.From(caller)
		info, ok := modules.Lookup(entry, origin)
		return view{a, owner{info.ID, origin}, ok}
	}); err != nil {
		return err
	}
	for l, ln := range sockets {
		log.Info("http listener open", "listener", string(l), "addr", ln.Addr().String())
		a.serve(l, ln, log)
	}
	return nil
}

// server is the server of one listener, with the bounds of its connections.
func server(h nethttp.HandlerFunc, log *slog.Logger) *nethttp.Server {
	return &nethttp.Server{
		Handler:           h,
		ReadHeaderTimeout: headerWait,
		IdleTimeout:       idleWait,
		MaxHeaderBytes:    maxHeader,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		// "OPTIONS *" goes to the table as any request does.
		DisableGeneralOptionsHandler: true,
	}
}

// serve answers on ln until the row unloads.
func (a *active) serve(l httpdef.Listener, ln net.Listener, log *slog.Logger) {
	srv := server(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		began := time.Now()
		code := a.answer(a.open[l], w, r)
		a.took.Record(r.Context(), time.Since(began).Seconds(), string(l), strconv.Itoa(code/100)+"xx")
	}, log)
	a.act.Go("http serve "+string(l), func(context.Context) error {
		if err := srv.Serve(ln); !errors.Is(err, nethttp.ErrServerClosed) {
			return fmt.Errorf("http-server: the %s listener: %w", l, err)
		}
		return nil
	})
	a.act.Go("http close "+string(l), func(ctx context.Context) error {
		<-ctx.Done()
		bound, cancel := context.WithTimeout(context.WithoutCancel(ctx), drainWait)
		defer cancel()
		if srv.Shutdown(bound) != nil {
			return srv.Close()
		}
		return nil
	})
}

// answer refuses every request, for nothing identifies one before S5: 401 for a route whose
// owner is active, 503 for one that the committed generation declares, and else 404
// (00-decisions.md:264). It returns the code.
func (a *active) answer(rs *routes, w nethttp.ResponseWriter, r *nethttp.Request) int {
	// The server reads the rest of the body before the answer goes out. A client that does not
	// read the answer holds the connection no longer than one that does not send.
	rc := nethttp.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyWait))
	_ = rc.SetWriteDeadline(time.Now().Add(answerWait))
	switch rt := a.route(rs, r); {
	case rt == nil:
		nethttp.NotFound(w, r)
		return nethttp.StatusNotFound
	case rt.active():
		w.Header().Set("WWW-Authenticate", "Bearer")
		nethttp.Error(w, "the request is not identified", nethttp.StatusUnauthorized)
		return nethttp.StatusUnauthorized
	default:
		w.Header().Set("Retry-After", retryAfter)
		nethttp.Error(w, "the owner of the route is not active", nethttp.StatusServiceUnavailable)
		return nethttp.StatusServiceUnavailable
	}
}

// route returns the route that answers a request, or nil. That is the live one, unless a
// withdrawn one says more of the path and its row is about to come back: another row, that the
// generation runs and that is not ACTIVE. Where no live route serves the path, a withdrawn one
// answers for any row that the generation runs.
func (a *active) route(rs *routes, r *nethttp.Request) *route {
	t := rs.now.Load()
	live := t.match(t.live, r)
	for o, mux := range t.gone {
		rt := t.match(mux, r)
		if rt == nil || rt.c != nil {
			continue
		}
		switch declared, up, known := a.declared(o); {
		case !known:
			rs.forget(t, o)
		case declared && (live == nil || !up && o != live.owner):
			return rt
		}
	}
	if live != nil && !live.active() {
		if declared, _, _ := a.declared(live.owner); !declared {
			return nil
		}
	}
	return live
}

// declared says whether the committed generation runs a row of o, up whether one of them is
// ACTIVE, and known whether it holds one at all, a disabled one included. With no generation to
// read, o is declared.
//
// A row whose config names another path now, or that dropped one, is still declared: its old
// path answers 503 and not 404 until a live route serves it, the row leaves or the process
// restarts, since the kernel tells no plugin whether a child of the row will register it again.
func (a *active) declared(o owner) (declared, up, known bool) {
	g, ok := a.rows.Committed(composition.ScopeProcess)
	is := func(r composition.Row) bool { return r.Plugin == o.plugin && r.Origin == o.origin }
	declared = !ok || slices.ContainsFunc(g.Rows, is)
	up = slices.ContainsFunc(g.Rows, func(r composition.Row) bool { return is(r) && r.State == kernel.Active })
	return declared, up, declared || slices.ContainsFunc(g.Unmounted, is)
}

// Handle is httpdef.Routes.Handle.
func (v view) Handle(c *kernel.Context, r httpdef.Route) error {
	leave, ok := v.a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := r.AddTo(nethttp.NewServeMux()); err != nil {
		return err
	}
	rs := v.a.open[r.Listener]
	if rs == nil {
		return fmt.Errorf("%w: %q is not a listener of this role", httpdef.ErrListener, r.Listener)
	}
	if !v.known {
		return errors.New("http-server: the caller has no module-table entry")
	}
	r.Handler = nethttp.NotFoundHandler()
	rt := &route{Route: r, owner: v.owner, c: c}
	return c.Effect(httpdef.Label(r), func() (kernel.Disposer, error) {
		if err := rs.add(rt); err != nil {
			return nil, err
		}
		return func(context.Context) error { rs.withdraw(rt); return nil }, nil
	})
}
