// SPDX-License-Identifier: Apache-2.0

// Package core is the listeners and the route table of http-server (ADR-064 decision 17), and
// what a request passes before a handler runs (ADR-066 decision 3 and its addition on P04). A
// request for the route of a mint point, or for one that is for everybody, passes none of it (ADR-068
// decision 34, and as built, "auth-endpoints"; ADR-071 decision 13).
package core

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	nethttp "net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The fixed bounds of a connection and of a request. The server has no write timeout: a live
// view over SSE is a route (03-c3-kernel.md:109), whose handler clears callWait.
const (
	headerWait = 10 * time.Second
	admitWait  = 10 * time.Second         // identity, the gate and the permission
	callWait   = time.Minute              // the body of a request that a handler reads, and its answer
	bodyWait   = 5 * time.Second          // what is left of the body of a request that is refused
	answerWait = bodyWait + 5*time.Second // the refusal, after that
	idleWait   = 2 * time.Minute
	maxHeader  = 64 << 10
	drainWait  = 3 * time.Second // the answers under way when the row unloads, inside the 5 s of a restart (ADR-064 decision 40)
)

// retryAfter is the Retry-After of a 503, in seconds: a row that restarts is back in less.
const retryAfter = "5"

// Health is the one route that asks for no identity: the probe of an orchestrator, on the
// internal listener of a process with the worker role, that says ready or not and nothing else
// (ADR-066, the addition on P04).
const Health = "/healthz"

// probed says whether the process has the worker role.
func probed(role string) bool { return role == "" || role == launch.RoleAll || role == "worker" }

// opens says which listeners a role opens for the routes of rows (03-c3-kernel.md §9). The
// worker role opens the internal one for Health alone.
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
	act    *kernel.Context
	rows   composition.Reader
	ids    identities.Registry
	mint   tenants.Mint
	ready  launch.Ready
	log    *slog.Logger
	gate   gate.Checker[httpdef.Admission, httpdef.Verdict]
	desk   atomic.Pointer[desk] // nil while tenant-directory is away
	open   map[httpdef.Listener]*routes
	probed bool
	took   metrics.Instrument
}

// desk is what tenant-directory serves, on the sub-fiber c that needs it. The row runs without
// it: a restart of the directory, which one of the database brings, closes no listener, and a
// caller is answered 503 meanwhile.
type desk struct {
	c       *kernel.Context
	tenants tenants.Tenants
	authz   tenants.Authz
}

// unmade is in the context of a check for a tenant that the directory does not hold. It says that no
// row runs for such a one, and nobody can have turned one off.
type unmade struct{}

// Enabled is gate.Tenants. It is false only for a row that the directory says is off, and takes
// no word of one that was released: this activation has lost it then.
func (a *active) Enabled(ctx context.Context, row string) bool {
	d := a.desk.Load()
	if d == nil || ctx.Value(unmade{}) != nil || d.tenants.Enabled(ctx, row) {
		return true
	}
	leave, ok := d.c.Enter()
	if ok {
		leave()
	}
	return !ok
}

// view is what one row resolves. The row that owns its routes is read when the view is made,
// and never from the context that Handle gets (ADR-064 decision 3).
type view struct {
	a     *active
	owner owner
	known bool // the module table holds the row
}

// Apply opens the listeners of the role at the addresses of listen and provides http. A listener
// speaks TLS with its certificate of certs, or plain HTTP where it has none. It then says in
// run/admin.json of the home where the internal one is.
func (s *Server) Apply(c *kernel.Context, listen map[httpdef.Listener]string, certs map[httpdef.Listener]*tls.Certificate) error {
	role, _ := launch.CmdlineKey.Of(c).Flag("role")
	log := kernel.LoggerKey.Of(c).For(c)
	a := &active{act: c, rows: composition.Key.Of(c), ids: identities.Key.Of(c), mint: tenants.MintKey.Of(c), ready: launch.ReadyKey.Of(c), log: log,
		open: map[httpdef.Listener]*routes{}, probed: probed(role),
		took: metrics.For(c).Histogram("aiops_http_request_seconds", "The time of a request, by the class of its status code.", nil, "listener", "code")}
	modules := launch.ModuleTableKey.Of(c)
	sockets := map[httpdef.Listener]net.Listener{}
	for _, l := range []httpdef.Listener{httpdef.Public, httpdef.Internal, httpdef.Edge} {
		if slices.Contains(opens(role), l) {
			a.open[l] = s.tables[l]
		} else if l != httpdef.Internal || !a.probed {
			continue
		}
		if err := c.Effect("http listener "+string(l), func() (kernel.Disposer, error) {
			ln, err := open(listen[l])
			if err != nil {
				return nil, fmt.Errorf("http-server: the %s listener: %w", l, err)
			}
			sockets[l] = ln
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
		tree, _ := tenants.Scope.From(caller)
		info, ok := modules.Lookup(entry, origin)
		return view{a, owner{info.ID, origin, tree.Tenant()}, ok}
	}); err != nil {
		return err
	}
	a.gate = httpdef.Request.Bind(c, a, a.rows)
	c.When([]kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey)}, func(w *kernel.Context) error {
		return w.Effect("http tenants", func() (kernel.Disposer, error) {
			a.desk.Store(&desk{w, tenants.Key.Of(w), tenants.AuthzKey.Of(w)})
			return func(context.Context) error { a.desk.Store(nil); return nil }, nil
		})
	})
	for l, ln := range sockets {
		log.Info("http listener open", "listener", string(l), "addr", ln.Addr().String())
		var der []byte
		if cert := certs[l]; cert != nil {
			der = cert.Certificate[0]
			if at, ok := ln.Addr().(*net.TCPAddr); ok && l == httpdef.Internal {
				if err := announce(c, httpdef.Admin{Port: at.Port, Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}); err != nil {
					return err
				}
			}
			// The server ends a handshake that takes longer than headerWait.
			ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}})
		}
		a.serve(l, ln, der)
	}
	return nil
}

// Self is the host of a listener on every IPv4 address of the process that lets in only what comes from
// the address that it dialled: a process of its own network namespace, since no packet from elsewhere
// has an address of this host as its source. The port forwarder of rootless Podman is such a process, and
// dials an address of any network of the container (ADR-047 decision 32, the note of 2026-12-25).
const Self = "%self"

// open listens at address, host:port.
func open(address string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != Self {
		return net.Listen("tcp", address)
	}
	ln, err := net.Listen("tcp4", ":"+port)
	if err != nil {
		return nil, err
	}
	return self{ln}, nil
}

// self is the listener of the host Self.
type self struct{ net.Listener }

// Accept closes each connection of another source with nothing read of it, and nothing written.
func (l self) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from, ok := c.RemoteAddr().(*net.TCPAddr)
		if to, is := c.LocalAddr().(*net.TCPAddr); ok && is && from.IP.Equal(to.IP) {
			return c, nil
		}
		_ = c.Close()
	}
}

// announce writes where the internal listener is into run/ of the home, which the site user alone
// can write, in one step, until the row unloads. A process with no home has nobody to tell.
func announce(c *kernel.Context, at httpdef.Admin) error {
	home, _ := launch.CmdlineKey.Of(c).Flag("home")
	file := filepath.Join(home, reload.RunDir, httpdef.AdminFile)
	if _, err := os.Stat(filepath.Dir(file)); home == "" || errors.Is(err, fs.ErrNotExist) { // the launcher makes run/ of a server
		return nil
	}
	b, err := json.Marshal(at)
	if err != nil {
		return err
	}
	return c.Effect("http "+httpdef.AdminFile, func() (kernel.Disposer, error) {
		f, err := os.CreateTemp(filepath.Dir(file), "."+httpdef.AdminFile+".*") // of mode 0600
		if err != nil {
			return nil, fmt.Errorf("http-server: %w", err)
		}
		_, err = f.Write(append(b, '\n'))
		if err = errors.Join(err, f.Close()); err == nil {
			err = os.Rename(f.Name(), file)
		}
		if err != nil {
			_ = os.Remove(f.Name())
			return nil, fmt.Errorf("http-server: %w", err)
		}
		return func(context.Context) error {
			if err := os.Remove(file); !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}, nil
	})
}

// server is the server of one listener, with the bounds of its connections.
func server(h nethttp.HandlerFunc, log *slog.Logger) *nethttp.Server {
	speaks := new(nethttp.Protocols)
	speaks.SetHTTP1(true)
	speaks.SetHTTP2(true)
	speaks.SetUnencryptedHTTP2(true) // for a client that knows, as one of gRPC does
	return &nethttp.Server{
		Protocols:         speaks,
		Handler:           h,
		ReadHeaderTimeout: headerWait,
		IdleTimeout:       idleWait,
		MaxHeaderBytes:    maxHeader,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		// "OPTIONS *" goes to the table as any request does.
		DisableGeneralOptionsHandler: true,
	}
}

// serve answers on ln until the row unloads. The rows that own the routes unload before it, and
// their calls with them (route.watch); what is left has drainWait to end. A verifier reads der, the
// certificate of the listener, from the context of the request.
func (a *active) serve(l httpdef.Listener, ln net.Listener, der []byte) {
	srv := server(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		began, code := time.Now(), nethttp.StatusInternalServerError // that of a handler that panics
		defer func() {
			a.took.Record(r.Context(), time.Since(began).Seconds(), string(l), strconv.Itoa(code/100)+"xx")
		}()
		code = a.answer(l, w, r)
	}, a.log)
	srv.BaseContext = func(net.Listener) context.Context { return httpdef.WithCertificate(context.Background(), der) }
	a.act.Go("http serve "+string(l), func(context.Context) error {
		if err := srv.Serve(ln); !errors.Is(err, nethttp.ErrServerClosed) {
			return fmt.Errorf("http-server: the %s listener: %w", l, err)
		}
		return nil
	})
	a.act.Go("http close "+string(l), func(ctx context.Context) error {
		<-ctx.Done()
		drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), drainWait)
		defer cancel()
		if srv.Shutdown(drain) != nil {
			return srv.Close()
		}
		return nil
	})
}

// refusal is why no handler runs for a request. The client learns the code and what says, and
// the log err.
type refusal struct {
	code int
	says string
	err  error
	anon bool          // nobody knows whose request it is
	land httpdef.Route // whose Landing a 401 or 403 goes to
}

func unknown() *refusal { return &refusal{code: nethttp.StatusNotFound, says: "404 page not found"} }

func inactive() *refusal { return away("the owner of the route is not active", nil) }

func away(says string, err error) *refusal {
	return &refusal{code: nethttp.StatusServiceUnavailable, says: says, err: err}
}

// answer answers a request and returns the code. An unknown route is 404 and one whose owner is
// away 503, whoever asks (00-decisions.md:264); what else it takes to run a handler is admit's.
func (a *active) answer(l httpdef.Listener, w nethttp.ResponseWriter, r *nethttp.Request) int {
	if a.probed && l == httpdef.Internal && r.URL.Path == Health && (r.Method == nethttp.MethodGet || r.Method == nethttp.MethodHead) {
		return a.health(w)
	}
	rs := a.open[l]
	if rs == nil {
		return a.refuse(w, r, l, unknown())
	}
	t := rs.now.Load()
	if no := a.known(rs, t, r); no != nil {
		return a.refuse(w, r, l, no)
	}
	leave, ok := a.act.Enter()
	if !ok {
		return a.refuse(w, r, l, inactive())
	}
	defer leave()
	// A mint point is a row of the process, and its route comes before one of a tree that says
	// more of the path: whose caller asks is for its handler to find. So is a row that serves
	// a route for everybody, which nobody asks for by name.
	process := t.of("")
	if rt := a.route(rs, t, process, r); rt != nil && (rt.Mint != nil || rt.Open()) {
		return a.call(r.Context(), process, rt, l, w, r)
	}
	ctx, s, rt, no := a.admit(rs, t, l, r)
	if no != nil {
		// Before an identity nobody knows whose tree to ask, so a Landing is of a route of the process.
		if p := a.route(rs, t, process, r); p != nil {
			no.land = p.Route
		}
		return a.refuse(w, r, l, no)
	}
	return a.call(ctx, s, rt, l, w, r)
}

// bound sets how long the rest of the request and the answer may take. The deadlines are of the
// connection, so each request sets its own.
func bound(w nethttp.ResponseWriter, read, write time.Duration) {
	rc, now := nethttp.NewResponseController(w), time.Now()
	_ = rc.SetReadDeadline(now.Add(read))
	_ = rc.SetWriteDeadline(now.Add(write))
}

// health answers the probe of an orchestrator.
func (a *active) health(w nethttp.ResponseWriter) int {
	bound(w, bodyWait, answerWait)
	code, says := nethttp.StatusOK, "ready"
	if !a.ready.IsReady() {
		code, says = nethttp.StatusServiceUnavailable, "not ready"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, says+"\n")
	return code
}

// refuse answers a request for which no handler runs. The server reads the rest of the body
// before the answer goes out. A client that does not read the answer holds the connection no
// longer than one that does not send.
func (a *active) refuse(w nethttp.ResponseWriter, r *nethttp.Request, l httpdef.Listener, no *refusal) int {
	bound(w, bodyWait, answerWait)
	if no.err != nil {
		level := slog.LevelDebug // anybody can send a request that is refused, or leave before its answer
		if no.code == nethttp.StatusServiceUnavailable && !no.anon && r.Context().Err() == nil {
			level = slog.LevelWarn
		}
		a.log.Log(r.Context(), level, "http request refused", "listener", string(l), "code", no.code, "error", no.err.Error())
	}
	if no.land.Refused(w, r, no.code) {
		return nethttp.StatusSeeOther
	}
	switch no.code {
	case nethttp.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", "Bearer")
	case nethttp.StatusServiceUnavailable:
		w.Header().Set("Retry-After", retryAfter)
	}
	nethttp.Error(w, no.says, no.code)
	return no.code
}

// known refuses a request that no caller could make: nobody sees a route for it, or each one
// that somebody sees is of an owner that is away.
func (a *active) known(rs *routes, t *table, r *nethttp.Request) *refusal {
	no := unknown()
	for _, s := range t.sights {
		switch rt := a.route(rs, t, s, r); {
		case rt == nil:
		case rt.active():
			return nil
		default:
			no = inactive()
		}
	}
	return no
}

// admit says who a request is from and whether that caller may have it: identity, the handle of
// the tenant, the route that its callers see, the gate, and the permission of the route
// (ADR-066, the addition on P04). It returns the context for the handler, which has the handle
// and the caller. Whatever it cannot tell is 503, and no handler runs.
func (a *active) admit(rs *routes, t *table, l httpdef.Listener, r *nethttp.Request) (context.Context, *sight, *route, *refusal) {
	fail := func(no *refusal) (context.Context, *sight, *route, *refusal) { return nil, nil, nil, no }
	ctx, cancel := context.WithTimeout(r.Context(), admitWait)
	defer cancel()
	caller, err := a.ids.Verify(ctx, r)
	if errors.Is(err, identities.ErrRejected) {
		return fail(&refusal{code: nethttp.StatusUnauthorized, says: "the request is not identified", err: err})
	}
	if err != nil { // the guard of the row that cannot tell logs when it opens
		no := away("the credential cannot be checked now", err)
		no.anon = true
		return fail(no)
	}
	h, err := a.mint.Mint(caller.Tenant())
	if err != nil {
		return fail(away("the tenant cannot be named now", err))
	}
	d, leave := a.desk.Load(), func() {}
	ok := d != nil
	if ok {
		leave, ok = d.c.Enter()
	}
	if !ok {
		return fail(away("the permission cannot be checked now", errors.New("tenant-directory is not active")))
	}
	defer leave()
	s := t.of(h.Tenant())
	rt := a.route(rs, t, s, r)
	if rt == nil {
		return fail(unknown())
	}
	if !rt.active() {
		return fail(inactive())
	}
	named := func(ctx context.Context) context.Context { return identities.With(tenants.With(ctx, h), caller) }
	ctx = named(ctx)
	if no := a.check(ctx, d, l, r.Method, rt.Pattern); no != nil {
		return fail(no)
	}
	if p := caller.Permission(); p != "" && p == rt.Permission { // the credential brings it, and no role does
		return named(r.Context()), s, rt, nil
	}
	switch err := d.authz.Check(ctx, caller.Subject(), rt.Permission); {
	case errors.Is(err, tenants.ErrDenied):
		return fail(&refusal{code: nethttp.StatusForbidden, says: "the subject lacks the permission of the route", err: err})
	case err != nil:
		return fail(away("the permission cannot be checked now", err))
	}
	return named(r.Context()), s, rt, nil
}

// check asks the gate http/request. A caller whose tenant is not in the directory has no role
// in it either, but for the site operator: the tenant of a self-host may be made only once a row runs
// that this caller enables, so where there is none the rows of the process alone are asked, each of
// them, and one that is expected and away denies as ever (ADR-067 decision 9).
func (a *active) check(ctx context.Context, d *desk, l httpdef.Listener, method, pattern string) *refusal {
	aud, err := d.tenants.Audience(ctx)
	switch who, _ := identities.FromContext(ctx); {
	case errors.Is(err, tenants.ErrNotFound) && identities.IsSiteOperator(who):
		aud, ctx = []kernel.Audience{kernel.Unscoped, a.rows.Artifacts()}, context.WithValue(ctx, unmade{}, true)
	case errors.Is(err, tenants.ErrNotFound):
		return &refusal{code: nethttp.StatusForbidden, says: "the subject lacks the permission of the route", err: err}
	case err != nil:
		return away("the request cannot be admitted now", err)
	}
	dec := a.gate.Check(ctx, aud, httpdef.Admission{Listener: l, Method: method, Pattern: pattern})
	if dec.Verdict == httpdef.Allow {
		return nil
	}
	for _, v := range dec.Votes {
		if v.Verdict == httpdef.Deny && v.Err == nil {
			return &refusal{code: nethttp.StatusForbidden, says: "the request is not admitted", err: fmt.Errorf("the row %q denied it", v.Row)}
		}
	}
	return away("the request cannot be admitted now", errors.New("a listener of http/request did not answer")) // the gate logged which
}

// reply is the answer of a handler, whose code it keeps. An http.ResponseController reaches the
// writer below it.
type reply struct {
	nethttp.ResponseWriter
	code int
}

func (w *reply) WriteHeader(code int) {
	if w.code < 200 { // an informational one goes before that of the answer
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *reply) Unwrap() nethttp.ResponseWriter { return w.ResponseWriter }

// Flush is http.Flusher, for a handler that knows no ResponseController.
func (w *reply) Flush() { _ = nethttp.NewResponseController(w.ResponseWriter).Flush() }

// call runs the handler of rt under a lease of its owner. What serves is the index in which rt
// was found, which redirects an unclean path and fills in the wildcards.
func (a *active) call(ctx context.Context, s *sight, rt *route, l httpdef.Listener, w nethttp.ResponseWriter, r *nethttp.Request) int {
	leave, ok := rt.enter()
	if !ok {
		return a.refuse(w, r, l, inactive())
	}
	defer leave()
	ctx, done, ok := rt.call(ctx)
	if !ok {
		return a.refuse(w, r, l, inactive())
	}
	defer done()
	bound(w, callWait, callWait)
	to := &reply{ResponseWriter: w}
	s.live.mux.ServeHTTP(to, r.WithContext(ctx))
	if to.code == 0 {
		return nethttp.StatusOK
	}
	return to.code
}

// route returns the route that answers a request of a caller that sees s, or nil. That is the
// live one, unless a withdrawn one says more of the path and its row is about to come back:
// another row, that the generation runs and that is not ACTIVE. Where no live route serves the
// path, a withdrawn one answers for any row that the generation runs.
func (a *active) route(rs *routes, t *table, s *sight, r *nethttp.Request) *route {
	live := s.live.match(r)
	for o, x := range s.gone {
		rt := x.match(r)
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
// ACTIVE, and known whether it holds one at all, a disabled one included, and one that nobody can
// read, since its artifact did not compose. With no generation to read, o is declared.
//
// A row whose config names another path now, or that dropped one, is still declared: its old
// path answers 503 and not 404 until a live route serves it, the row leaves or the process
// restarts, since the kernel tells no plugin whether a child of the row will register it again.
//
// A row of tenant scope has no fiber in the process: the generation names it among the
// unmounted rows, and its copy in the tree of the tenant is up or not (ADR-065 decision 5).
func (a *active) declared(o owner) (declared, up, known bool) {
	g, ok := a.rows.Committed(composition.ScopeProcess)
	is := func(r composition.Row) bool { return r.Plugin == o.plugin && r.Origin == o.origin }
	active := func(r composition.Row) bool { return is(r) && r.State == kernel.Active }
	if o.tenant != "" {
		declared = !ok || slices.ContainsFunc(g.Unmounted, func(r composition.Row) bool { return is(r) && r.Scoped && !r.Denied })
		up = slices.ContainsFunc(a.rows.Mounted(composition.ScopeProcess), func(r composition.Row) bool {
			return strings.HasPrefix(r.ID, "@"+o.tenant+"/") && active(r)
		})
	} else {
		declared = !ok || slices.ContainsFunc(g.Rows, is)
		up = slices.ContainsFunc(g.Rows, active)
	}
	return declared, up, declared || slices.ContainsFunc(g.Unmounted, is) || slices.Contains(g.Uncomposed, o.origin)
}

// Handle is httpdef.Routes.Handle.
func (v view) Handle(c *kernel.Context, r httpdef.Route) error {
	leave, ok := v.a.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	taken := nethttp.NewServeMux()
	if v.a.probed && r.Listener == httpdef.Internal {
		taken.Handle("GET "+Health, nethttp.NotFoundHandler())
	}
	if err := cmp.Or(r.AddTo(taken), r.Proven()); err != nil {
		return err
	}
	if (r.Mint != nil || r.Open()) && v.owner.tenant != "" {
		return fmt.Errorf("%w: %q is of a mint point or for everybody, and no route of the tree of a tenant is", httpdef.ErrRoute, r.Pattern)
	}
	if r.Open() && v.owner.origin != "" { // or an artifact could send everybody to an issuer of its own (ADR-071 decision 13)
		return fmt.Errorf("%w: %q is for everybody, and a row of the release alone serves it", httpdef.ErrRoute, r.Pattern)
	}
	rs := v.a.open[r.Listener]
	if rs == nil {
		return fmt.Errorf("%w: %q is not a listener of this role", httpdef.ErrListener, r.Listener)
	}
	if !v.known {
		return errors.New("http-server: the caller has no module-table entry")
	}
	rt := &route{Route: r, owner: v.owner, c: c, calls: map[*context.CancelFunc]bool{}}
	if err := c.Effect(httpdef.Label(r), func() (kernel.Disposer, error) {
		if err := rs.add(rt); err != nil {
			return nil, err
		}
		return func(context.Context) error { rs.withdraw(rt); return nil }, nil
	}); err != nil {
		return err
	}
	return rt.watch()
}
