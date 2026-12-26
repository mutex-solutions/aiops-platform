// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the signals definition (07-c4-plugin-sdk.md section
// 8.1): it keeps the rules that a dispatcher owes, in memory, and keeps every contribution
// readable. Do answers a request as the routes would. An admitted payload waits until Work reads
// it, or Settle all of them; Deliver does both for a test of a contribution. An alert is keyed by
// its service, by the first entity that a map names, or by its source. The bucket of a tenant is
// full until Busy says otherwise, and a payload that comes again within a minute is a repeat. The
// guard has fixed limits, for each tenant and row: a call may take one second, four may be in
// flight, and three failures in a row open the breaker, which lets a trial call through each
// 100 ms. It imports the standard library, sdk/kernel, sdk/gate and definitions only.
package fake

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const again = time.Minute // after which a payload that comes again is news

// Fake records what its plugin does, over every activation. What it stores outlives one.
type Fake struct {
	calllog.Log
	rows calllog.Rows

	mu     sync.Mutex
	cur    *activation
	skew   time.Duration
	given  map[string]signals.Ingest // by name, those that have left included
	busy   map[string]bool           // by tenant
	keys   map[[2]string][]byte      // by tenant and path
	shed   map[string]int            // by row
	tokens map[[2]string]signals.Token
	maps   map[string]signals.Map // by tenant, kind and row
	groups map[[2]string]*group
	stored map[[2]string]signals.Stored
}

type group struct {
	signals.Group
	raw    signals.RawGroup
	name   string // of the contribution
	route  signals.Route
	status string   // waiting, read or refused
	why    error    // of a refused one
	ids    []string // non-nil once read, until refused
	found  []*signals.FindingDetail
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin, which needs no other definition: every row is enabled for
// each tenant but where Disable says otherwise, or a provider of tenants on its root.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{given: map[string]signals.Ingest{}, busy: map[string]bool{}, keys: map[[2]string][]byte{}, shed: map[string]int{}, tokens: map[[2]string]signals.Token{},
		maps: map[string]signals.Map{}, groups: map[[2]string]*group{}, stored: map[[2]string]signals.Stored{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/signals-fake", Provides: []kernel.AnyKey{signals.Key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			a := &activation{f: f, act: c, mux: http.NewServeMux(), table: tenants.NewTable[entry](c, signals.Key, everyRow{f: f}, oneGeneration{}),
				gate: signals.Admit.Bind(c, everyRow{f: f}, oneGeneration{}), normal: signals.Normalize.Bind(c), guards: map[string]*guarded{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return signals.Key.Provide(c, registry{a})
		}})
}

// everyRow is the tenants that the table and the gate read, and oneGeneration a committed
// generation of no row, so that the gate asks the listeners that it finds and expects none.
type everyRow struct {
	tenants.Tenants
	f *Fake
}

func (e everyRow) Enabled(ctx context.Context, row string) bool { return e.f.rows.Enabled(ctx, row) }
func (e everyRow) Switch(ctx context.Context, row string) (bool, error) {
	return e.f.rows.Switch(ctx, row)
}

type oneGeneration struct{ composition.Reader }

func (oneGeneration) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{Scope: composition.ScopeProcess}, true
}

// Disable makes row not enabled for the tenant. The row is its composed id, and "" is the row
// that a test mounts with no loader.
func (f *Fake) Disable(row, tenant string) { f.rows.Disable(row, tenant) }

// Busy empties the bucket of the tenant, or fills it.
func (f *Fake) Busy(tenant string, busy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.busy[tenant] = busy
}

// Secret is what the tenant and the sender of the route at path share, for a route with HMAC. The
// path is that of the route after signals.Prefix.
func (f *Fake) Secret(tenant, path string, key []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[[2]string{tenant, path}] = key
}

// Shed returns how many requests got the busy answer, by row.
func (f *Fake) Shed() map[string]int { f.mu.Lock(); defer f.mu.Unlock(); return maps.Clone(f.shed) }

// Held returns how many payloads are kept for the tenant, whatever became of them.
func (f *Fake) Held(tenant string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for at := range f.groups {
		if at[0] == tenant {
			n++
		}
	}
	return n
}

// Now is the clock of the fake.
func (f *Fake) Now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return time.Now().Add(f.skew) }

// Advance moves the clock of the fake.
func (f *Fake) Advance(d time.Duration) { f.mu.Lock(); defer f.mu.Unlock(); f.skew += d }

func (f *Fake) current() (*activation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cur == nil {
		return nil, kernel.ErrInactive
	}
	return f.cur, nil
}

// Inventory lists the registered names, sorted.
func (f *Fake) Inventory() (out []string) {
	if a, err := f.current(); err == nil {
		for _, r := range a.table.Inventory() {
			out = append(out, r.Name)
		}
	}
	return out
}

// Contribution returns the contribution last registered under name, so a test can call it after
// its fiber is released.
func (f *Fake) Contribution(name string) (signals.Ingest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.given[name]
	return i, ok
}

// Do answers a request, as the public listener would.
func (f *Fake) Do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	if a, err := f.current(); err != nil {
		http.Error(w, "inactive", http.StatusServiceUnavailable)
	} else {
		a.mu.Lock()
		mux := a.mux
		a.mu.Unlock()
		mux.ServeHTTP(w, r)
	}
	return w
}

// Deliver has the contribution at path, its name and the suffix of the route if it has one, read
// body for the tenant of ctx, and returns what was stored.
func (f *Fake) Deliver(ctx context.Context, path string, body []byte) (signals.Group, error) {
	a, err := f.current()
	if err != nil {
		return signals.Group{}, err
	}
	name, suffix, _ := strings.Cut(path, "/")
	e, err := a.table.Lookup(ctx, name)
	if err != nil {
		return signals.Group{}, err
	}
	i := slices.IndexFunc(e.Value.routes, func(r signals.Route) bool { return r.Suffix == suffix })
	if i < 0 {
		return signals.Group{}, fmt.Errorf("signals fake: %q has no route %q", name, suffix)
	}
	id, _ := a.keep(ctx, e, e.Value.routes[i], body)
	if err := f.Work(ctx, id); err != nil {
		return signals.Group{}, err
	}
	h, _ := tenants.FromContext(ctx)
	f.mu.Lock()
	why := f.groups[[2]string{h.Tenant(), id}].why
	f.mu.Unlock()
	if why != nil {
		return signals.Group{}, why
	}
	return registry{a}.Group(ctx, id)
}

// Settle reads every payload that waits, of any tenant.
func (f *Fake) Settle(ctx context.Context) error {
	f.mu.Lock()
	var due [][2]string
	for at, g := range f.groups {
		if g.status == "waiting" {
			due = append(due, at)
		}
	}
	f.mu.Unlock()
	slices.SortFunc(due, func(a, b [2]string) int { return cmp.Compare(a[0]+a[1], b[0]+b[1]) })
	var errs []error
	for _, at := range due {
		errs = append(errs, f.Work(tenantsfake.As(ctx, at[0]), at[1]))
	}
	return errors.Join(errs...)
}

// Work reads the payload of the group id of the tenant of ctx, if it waits. A payload that is
// refused is no error: Deliver says why it was.
func (f *Fake) Work(ctx context.Context, id string) error {
	a, err := f.current()
	if err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	at := [2]string{h.Tenant(), id}
	f.mu.Lock()
	g := f.groups[at]
	if g == nil || g.status != "waiting" {
		f.mu.Unlock()
		return nil
	}
	raw, name, route := g.raw, g.name, g.route
	f.mu.Unlock()
	e, err := a.table.Lookup(ctx, name)
	if err != nil {
		return err
	}
	var p *signals.Parsed
	var refused error
	if err = a.calls(ctx, h.Tenant(), e, func(ctx context.Context) (err error) {
		if p, err = e.Value.i.Parse(ctx, &raw); err == nil {
			err = p.Check()
		}
		if errors.Is(err, signals.ErrPayload) {
			refused, err = err, nil
		}
		return err
	}); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if refused != nil {
		g.status, g.why, g.ids, g.found = "refused", refused, nil, nil
		return nil
	}
	g.status, g.why, g.Truncated, g.CompleteSnapshot, g.Snapshot, g.ids, g.found = "read", nil, p.Truncated, p.CompleteSnapshot, p.Snapshot, []string{}, nil
	for _, s := range p.Signals {
		v := signals.Stored{Signal: s, ID: digest(g.Row, s.IdempotencyKey, string(s.State)), Row: g.Row, Family: g.Family, Group: id, Seen: g.Received, NoResolve: route.NoResolve}
		if old, ok := f.stored[[2]string{at[0], v.ID}]; ok {
			v = old
			v.Signal, v.Group, v.Seen, v.FirstResolved = s, id, g.Received, time.Time{}
			v = signals.Joined(old, v, f.stored[[2]string{at[0], digest(g.Row, s.IdempotencyKey, string(signals.Firing))}].Seen)
		} else if v, err = a.normal.RunWith(ctx, kernel.Unscoped, v, func(_ context.Context, v signals.Stored) (signals.Stored, error) {
			return signals.Normalized(v, route.DefaultLabelMap, f.maps[at[0]+"/severity/"], f.maps[at[0]+"/label/"], f.maps[at[0]+"/label/"+g.Row]), nil
		}); err != nil {
			return err
		}
		if v.Kind == signals.Alert {
			v.Placement = place(v)
			if end, ok := f.stored[[2]string{at[0], digest(g.Row, s.IdempotencyKey, string(signals.Resolved))}]; ok && s.State == signals.Firing && end.Seen.After(v.Seen) {
				v.Placement.Rule = "ended"
			}
			v.Criticality = f.maps[at[0]+"/criticality/"].Words[v.Placement.Key.String()]
		}
		f.stored[[2]string{at[0], v.ID}] = v
		g.ids, g.found = append(g.ids, v.ID), append(g.found, s.Finding)
	}
	return nil
}

// place stands in for correlate.
func place(s signals.Stored) signals.Placement {
	key, _ := entity.New(entity.Unmapped, digest(s.Row, s.SourceID))
	if len(s.Entities) > 0 {
		key = s.Entities[0]
	}
	if name := s.Canonical["service"]; name != "" {
		if ref, err := signals.ServiceOf(name, s.Canonical); err == nil {
			key = ref
		}
	}
	return signals.Placement{Key: key, Fingerprint: digest(s.Row, s.SourceID), Rule: "open", Priority: "P3", Policy: "automatic"}
}

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// Drive has each contribution read a payload of the tenant of ctx, for the generated two-tenant
// test. An answer that holds what another tenant sent fails, as does a contribution that is not
// called.
func (f *Fake) Drive(ctx context.Context) error {
	a, err := f.current()
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		within, cancel := calllog.Entry(ctx)
		if leave, ok := e.Enter(); !ok {
			errs = append(errs, fmt.Errorf("the contribution %q was not called: %w", e.Name, kernel.ErrInactive))
		} else {
			for _, r := range e.Value.routes {
				p, err := e.Value.i.Parse(within, &signals.RawGroup{Family: r.Family, Suffix: r.Suffix, Body: []byte(calllog.Text(ctx)), Received: f.Now()})
				errs = append(errs, calllog.Check(ctx, e.Name, fmt.Sprintf("%+v %v", p, err)))
			}
			leave()
		}
		cancel()
	}
	return errors.Join(errs...)
}

type entry struct {
	i      signals.Ingest
	routes []signals.Route
	path   string // the id of the row, or the name
}

// activation is what one activation of the plugin holds.
type activation struct {
	f      *Fake
	act    *kernel.Context
	table  *tenants.Table[entry]
	gate   gate.Checker[signals.Admission, signals.Verdict]
	normal kernel.WaterfallDispatcher[signals.Stored, signals.Stored]

	mu     sync.Mutex
	open   []opened
	mux    *http.ServeMux
	guards map[string]*guarded // by tenant and row
}

// guarded is the cap and the breaker of one row for one tenant.
type guarded struct {
	flying, failed int       // the calls in flight; the calls that failed in a row
	until          time.Time // with the breaker open: when it lets the next trial through
}

// The limits of the guard.
const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

var errGuard = errors.New("signals fake: the guard makes no call")

// calls makes one call of the contribution of e under the guard. A panic ends here, as its error.
func (a *activation) calls(ctx context.Context, tenant string, e tenants.Entry[entry], call func(context.Context) error) (err error) {
	a.mu.Lock()
	key := tenant + "/" + cmp.Or(e.Row, e.Name)
	if a.guards[key] == nil {
		a.guards[key] = &guarded{}
	}
	g := a.guards[key]
	if g.flying == inFlight || g.failed >= breakAfter && time.Now().Before(g.until) {
		a.mu.Unlock()
		return errGuard
	}
	g.flying, g.until = g.flying+1, time.Now().Add(rest)
	a.mu.Unlock()
	leave, ok := e.Enter()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("signals fake: the contribution %q panicked with a %T", e.Name, p)
		}
		if ok {
			leave()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		g.flying--
		switch {
		case !ok || err != nil && ctx.Err() != nil: // says nothing of the row
		case err != nil:
			g.failed, g.until = g.failed+1, time.Now().Add(rest)
		default:
			g.failed = 0
		}
	}()
	if !ok {
		return errGuard
	}
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	defer context.AfterFunc(e.Std, cancel)() // the unloading of its fiber ends the call
	return call(within)
}

type opened struct {
	name    string
	pattern string
	h       http.Handler
}

// serve builds the routes again with those of name in place of what it had.
func (a *activation) serve(name string, add []opened) (err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	next, mux := append(slices.DeleteFunc(slices.Clone(a.open), func(o opened) bool { return o.name == name }), add...), http.NewServeMux()
	defer func() { // ServeMux.Handle has no other way to refuse a pattern
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", signals.ErrRoute, p)
		}
	}()
	for _, o := range next {
		mux.Handle(o.pattern, o.h)
	}
	a.open, a.mux = next, mux
	return nil
}

// registry is what the plugin provides: the methods of signals.Registry and no other.
type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, name string, i signals.Ingest) error {
	if _, tree := tenants.Scope.From(c); tree {
		return fmt.Errorf("signals fake: %q is in the tree of a tenant: %w", name, kernel.ErrScope)
	}
	if i == nil {
		return fmt.Errorf("%w: %q has no contribution", signals.ErrRoute, name)
	}
	l, err := i.Routes(c.Std())
	if err == nil {
		err = l.Check()
	}
	if err != nil {
		return err
	}
	id, _ := composition.RowOf(c)
	e := entry{i, slices.Clone(l.Routes), cmp.Or(tenants.RowID(id), name)}
	return c.Effect(signals.Label(name), func() (kernel.Disposer, error) {
		remove, err := r.a.table.Add(c, name, e)
		if err != nil {
			return nil, err
		}
		var open []opened
		for _, route := range e.routes {
			h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { r.a.answer(w, req, name, route) })
			open = append(open, opened{name, "POST " + route.Path(e.path), h}, opened{name, "POST " + route.Path(e.path) + "/{token}", h})
		}
		if err := r.a.serve(name, open); err != nil {
			return nil, errors.Join(err, remove(c.Std()))
		}
		r.a.f.mu.Lock()
		defer r.a.f.mu.Unlock()
		r.a.f.given[name] = i
		return func(ctx context.Context) error { return errors.Join(r.a.serve(name, nil), remove(ctx)) }, nil
	})
}

func (r registry) Inventory() []signals.Registration { return r.a.table.Inventory() }

// answer is the way of one request to its acknowledgement.
func (a *activation) answer(w http.ResponseWriter, r *http.Request, name string, route signals.Route) {
	refuse := func(code int, says string) { http.Error(w, says, code) }
	leave, ok := a.act.Enter()
	if !ok {
		refuse(http.StatusServiceUnavailable, "inactive")
		return
	}
	defer leave()
	tenant, hash, ok := signals.Credential(r)
	a.f.mu.Lock()
	_, held := a.f.tokens[[2]string{tenant, hash}]
	a.f.mu.Unlock()
	if !ok || !held {
		refuse(http.StatusUnauthorized, "the request has no token that is taken here")
		return
	}
	ctx, cancel := context.WithTimeout(tenantsfake.As(r.Context(), tenant), 10*time.Second)
	defer cancel()
	e, err := a.table.Lookup(ctx, name)
	if err != nil {
		refuse(http.StatusNotFound, "no such sender")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, signals.MaxBody))
	if err != nil {
		refuse(http.StatusRequestEntityTooLarge, "the payload is too large")
		return
	}
	a.f.mu.Lock()
	key, busy := a.f.keys[[2]string{tenant, strings.TrimPrefix(route.Path(e.Value.path), signals.Prefix)}], a.f.busy[tenant]
	a.f.mu.Unlock()
	if s, signed := route.Auth.Signature(); signed && s.Verify(key, r.Header, body, a.f.Now()) != nil {
		refuse(http.StatusUnauthorized, "the request is not signed")
		return
	}
	if busy || a.gate.Check(ctx, []kernel.Audience{kernel.Unscoped}, signals.Admission{Row: e.Value.path, Family: route.Family, Bytes: len(body)}).Verdict != signals.Allow {
		a.f.mu.Lock()
		a.f.shed[e.Value.path]++
		a.f.mu.Unlock()
		w.Header().Set("Retry-After", "1")
		refuse(route.BusyCode(), "busy")
		return
	}
	id, repeat := a.keep(ctx, e, route, body)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "duplicate": repeat})
}

// keep stores the payload once, and says whether it was there.
func (a *activation) keep(ctx context.Context, e tenants.Entry[entry], route signals.Route, body []byte) (id string, repeat bool) {
	a.f.AddTenant(ctx, "Ingest", body)
	h, _ := tenants.FromContext(ctx)
	id, now := digest(e.Value.path, route.Suffix, string(body)), a.f.Now()
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	at := [2]string{h.Tenant(), id}
	g := a.f.groups[at] // one that was read says what it said until it is read again
	if g == nil {
		g = &group{}
		a.f.groups[at] = g
	} else if now.Sub(g.Received) < again {
		return id, true
	}
	g.ID, g.Row, g.Family, g.Received, g.name, g.route, g.status = id, e.Value.path, route.Family, now, e.Name, route, "waiting"
	g.raw = signals.RawGroup{Family: route.Family, Suffix: route.Suffix, Body: slices.Clone(body), Received: now}
	return id, false
}

// enter takes the lease of a call and the tenant that it is for.
func (r registry) enter(ctx context.Context, method string) (tenant string, leave func(), err error) {
	r.a.f.AddTenant(ctx, method)
	out, ok := r.a.act.Enter()
	if !ok {
		return "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if err = ctx.Err(); err == nil && h.Tenant() == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		out()
		return "", nil, err
	}
	r.a.f.mu.Lock()
	return h.Tenant(), func() { r.a.f.mu.Unlock(); out() }, nil
}

func (r registry) Get(ctx context.Context, id string) (signals.Stored, error) {
	tenant, leave, err := r.enter(ctx, "Get")
	if err != nil {
		return signals.Stored{}, err
	}
	defer leave()
	s, ok := r.a.f.stored[[2]string{tenant, id}]
	if !ok {
		return s, signals.ErrUnknown
	}
	return s, nil
}

func (r registry) Latest(ctx context.Context, row, sourceID string) (last signals.Stored, err error) {
	tenant, leave, err := r.enter(ctx, "Latest")
	if err != nil {
		return last, err
	}
	defer leave()
	for at, s := range r.a.f.stored {
		if at[0] == tenant && s.Row == row && s.SourceID == sourceID && (last.ID == "" || s.Seen.After(last.Seen) || s.Seen.Equal(last.Seen) && s.StartsAt.After(last.StartsAt)) {
			last = s
		}
	}
	if last.ID == "" {
		return last, signals.ErrUnknown
	}
	return last, nil
}

func (r registry) Group(ctx context.Context, id string) (signals.Group, error) {
	tenant, leave, err := r.enter(ctx, "Group")
	if err != nil {
		return signals.Group{}, err
	}
	defer leave()
	g := r.a.f.groups[[2]string{tenant, id}]
	if g == nil || g.ids == nil {
		return signals.Group{}, signals.ErrUnknown
	}
	out := g.Group
	for i, id := range g.ids {
		out.Signals = append(out.Signals, r.a.f.stored[[2]string{tenant, id}])
		out.Signals[i].Finding = g.found[i]
	}
	return out, nil
}

func (r registry) CreateToken(ctx context.Context, name string) (signals.Token, string, error) {
	tenant, leave, err := r.enter(ctx, "CreateToken")
	if err != nil {
		return signals.Token{}, "", err
	}
	defer leave()
	text, hash := signals.NewToken(tenant)
	t := signals.Token{ID: hash[:16], Name: name, CreatedAt: time.Now().Add(r.a.f.skew)}
	r.a.f.tokens[[2]string{tenant, hash}] = t
	return t, text, nil
}

func (r registry) RevokeToken(ctx context.Context, id string) error {
	tenant, leave, err := r.enter(ctx, "RevokeToken")
	if err != nil {
		return err
	}
	defer leave()
	for at, t := range r.a.f.tokens {
		if at[0] == tenant && t.ID == id {
			delete(r.a.f.tokens, at)
			return nil
		}
	}
	return signals.ErrUnknown
}

func (r registry) Tokens(ctx context.Context) (out []signals.Token, err error) {
	tenant, leave, err := r.enter(ctx, "Tokens")
	if err != nil {
		return nil, err
	}
	defer leave()
	for at, t := range r.a.f.tokens {
		if at[0] == tenant {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b signals.Token) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

func (r registry) Map(ctx context.Context, kind signals.MapKind, row string) (signals.Map, error) {
	tenant, leave, err := r.enter(ctx, "Map")
	if err != nil {
		return signals.Map{}, err
	}
	defer leave()
	if m, ok := r.a.f.maps[tenant+"/"+string(kind)+"/"+row]; ok {
		return m, nil
	}
	m := signals.Map{Kind: kind, Row: row}
	return m, m.Check()
}

func (r registry) PutMap(ctx context.Context, m signals.Map) (signals.Map, error) {
	tenant, leave, err := r.enter(ctx, "PutMap")
	if err != nil {
		return signals.Map{}, err
	}
	defer leave()
	if err := m.Check(); err != nil {
		return signals.Map{}, err
	}
	at := tenant + "/" + string(m.Kind) + "/" + m.Row
	if r.a.f.maps[at].Version != m.Version {
		return signals.Map{}, signals.ErrStale
	}
	m.Version, m.By, m.At, m.Labels, m.Words = m.Version+1, "", time.Now().Add(r.a.f.skew), slices.Clone(m.Labels), maps.Clone(m.Words)
	r.a.f.maps[at] = m
	return m, nil
}
