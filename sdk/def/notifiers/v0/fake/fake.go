// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the notifiers definition (07-c4-plugin-sdk.md
// section 8.1): it keeps the rules that a dispatcher owes, records every Send and keeps every
// notifier readable. It scrubs what the fake of pii knows. Its digest window has no clock: it is
// open until a test calls Elapse. The guard has fixed limits, for each tenant and row: a call may
// take one second, four may be in flight, and three failures in a row open the breaker, which
// lets a trial call through each 100 ms. It imports the standard library, sdk/kernel and
// definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Sent is one recorded Send: what the notifier Name was given for Tenant, and what it answered.
type Sent struct {
	Tenant, Name string
	Notification notifiers.Notification
	ID           string
	Err          error
}

// Fake records what its plugin does, over every activation. Its own methods act on the current
// one.
type Fake struct {
	calllog.Log
	pii *piifake.Fake

	mu        sync.Mutex
	cur       *activation
	notifiers map[string]notifiers.Notifier // by name, those that have left included
	disabled  map[[2]string]bool            // by row and tenant
	sent      []Sent
	away      error // that Targets returns
}

// AskedPreSend is what a check of PreSend may ask, for a test of a listener of another process.
func AskedPreSend() notifiers.PreSendRequest {
	return notifiers.PreSendRequest{Target: "ops", Severity: "P2", IncidentKey: "service:prod/billing/api"}
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin, which needs no other definition: every row is enabled for
// each tenant but where Disable says otherwise.
func New() (*Fake, kernel.Plugin) { return dispatcher() }

// NewWithTenants is New for a root that has a provider of tenants, which says what is enabled and
// whom a check of the gate reaches, as for a real dispatcher.
func NewWithTenants() (*Fake, kernel.Plugin) { return dispatcher(kernel.Need(tenants.Key)) }

func dispatcher(needs ...kernel.Dep) (*Fake, kernel.Plugin) {
	scrub, _ := piifake.New()
	f := &Fake{pii: scrub, notifiers: map[string]notifiers.Notifier{}, disabled: map[[2]string]bool{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/notifiers-fake", Provides: []kernel.AnyKey{notifiers.Key},
		Inject: append(needs, kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)),
		Apply: func(c *kernel.Context, _ any) error {
			a := &activation{f: f, act: c, rows: map[string]*row{}, places: map[place]*state{}, ids: map[place]string{}, flights: map[place]chan struct{}{}}
			a.tenants = everyRow{f: f}
			if len(needs) > 0 {
				a.tenants = tenants.Key.Of(c)
			}
			a.table = tenants.NewTable[entry](c, notifiers.Key, a.tenants, oneGeneration{})
			a.gate = notifiers.PreSend.Bind(c, a.tenants, oneGeneration{})
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return notifiers.Key.Provide(c, registry{a})
		}})
}

// everyRow is the tenants of New: what of it the table and the gate read.
type everyRow struct {
	tenants.Tenants
	f *Fake
}

func (e everyRow) Enabled(ctx context.Context, id string) bool {
	h, _ := tenants.FromContext(ctx)
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	return h.Tenant() != "" && !e.f.disabled[[2]string{tenants.RowID(id), h.Tenant()}]
}

func (e everyRow) Switch(ctx context.Context, id string) (bool, error) {
	return e.Enabled(ctx, id), nil
}

func (everyRow) Audience(context.Context) ([]kernel.Audience, error) {
	return []kernel.Audience{kernel.Unscoped}, nil
}

// oneGeneration is a composition with a committed generation of no row, so that the gate asks
// the listeners that it finds and expects none.
type oneGeneration struct{ composition.Reader }

func (oneGeneration) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{Scope: composition.ScopeProcess}, true
}

// Disable makes row not enabled for the tenant, for the fake of New. The row is its composed id,
// and "" is the row that a test mounts with no loader.
func (f *Fake) Disable(row, tenant string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disabled[[2]string{row, tenant}] = true
}

// Away makes Targets return err beside the names that are there, until Away(nil).
func (f *Fake) Away(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.away = err
}

func (f *Fake) current() *activation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// Notify is Registry.Notify of the current activation.
func (f *Fake) Notify(ctx context.Context, n notifiers.Notification) (string, error) {
	if a := f.current(); a != nil {
		return registry{a}.Notify(ctx, n)
	}
	return "", kernel.ErrInactive
}

// Registrations is Registry.Inventory of the current activation.
func (f *Fake) Registrations() []notifiers.Registration {
	if a := f.current(); a != nil {
		return a.table.Inventory()
	}
	return nil
}

// Inventory lists the registered names, sorted.
func (f *Fake) Inventory() []string {
	var out []string
	for _, r := range f.Registrations() {
		out = append(out, r.Name)
	}
	return out
}

// Contribution returns the notifier last registered under name, so a test can call it after its
// fiber is released.
func (f *Fake) Contribution(name string) (notifiers.Notifier, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.notifiers[name]
	return n, ok
}

// Sent returns every Send so far, in order, of every activation.
func (f *Fake) Sent() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

// Elapse ends each digest window and each delay: what a window folded goes out as one message, and
// what a listener delayed is notified again. A digest that is not delivered goes out at the next
// call, and Elapse returns why.
func (f *Fake) Elapse() error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	a.mu.Lock()
	var due []*state
	for _, s := range a.places {
		if s.owed == nil && len(s.folded) > 0 {
			s.owed, s.folded = digest(s.folded), nil
		}
		if s.open = s.owed != nil; s.open { // the digest opens the next window
			due = append(due, s)
		}
	}
	delayed := a.delayed
	a.delayed = nil
	a.mu.Unlock()
	var errs []error
	for _, s := range due {
		errs = append(errs, a.ends(s))
	}
	for _, w := range delayed {
		_, err := registry{a}.Notify(tenants.With(context.Background(), w.tenant), w.n)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ends sends the digest that s owes, to the target as it is registered and enabled now.
func (a *activation) ends(s *state) error {
	ctx := tenants.With(context.Background(), s.tenant)
	id, e, err := "", tenants.Entry[entry]{}, error(nil)
	if e, err = a.table.Lookup(ctx, s.owed.n.Target); err == nil {
		id, err = a.deliver(ctx, e, s.owed.n, s)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		s.open = false
		return err
	}
	for _, key := range s.owed.keys {
		a.ids[place{s.tenant.Tenant(), s.owed.n.Target, key}] = id
	}
	s.owed = nil
	return nil
}

// digest folds the notices into one, the highest priority first.
func digest(folded []notifiers.Notification) *owed {
	slices.SortStableFunc(folded, func(a, b notifiers.Notification) int { return strings.Compare(a.Severity, b.Severity) })
	n := folded[0].Clone()
	n.Kind, n.Title, n.Body, n.Fields, n.Actions, n.Update = "digest", fmt.Sprintf("%d more notices", len(folded)), "", nil, notifiers.Steps(folded...), false
	n.DedupeKey = "digest"
	var keys []string
	for _, x := range folded {
		keys, n.Folded = append(keys, x.DedupeKey), append(n.Folded, x.Kind)
		n.DedupeKey += " " + x.DedupeKey
		n.Body += x.Severity + " " + x.Title + "\n" + x.Body + "\n"
		for _, f := range x.Fields {
			n.Body += f.Name + ": " + f.Value + "\n"
		}
	}
	return &owed{n, keys}
}

// Drive sends one notice, and a page where the notifier takes one, through each notifier of the
// tenant of ctx, for the generated two-tenant test. An answer that holds what another tenant sent
// fails, as does a notifier that is not called.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		n := notifiers.Notification{Class: notifiers.Incident, Kind: "driven", Target: e.Name, IncidentKey: "driven", Severity: "P1", DedupeKey: "driven",
			Title: calllog.Text(ctx), Body: calllog.Text(ctx)}
		if e.Value.can.Direct {
			n.Class, n.Recipient = notifiers.Page, &notifiers.Recipient{Subject: "driven", Address: "driven@example.com"}
		}
		within, cancel := calllog.Entry(ctx)
		leave, ok := e.Enter()
		if !ok {
			errs = append(errs, fmt.Errorf("the notifier %q was not called: %w", e.Name, kernel.ErrInactive))
		} else {
			id, err := e.Value.n.Send(within, n)
			errs = append(errs, calllog.Check(ctx, e.Name, fmt.Sprint(id, err)))
			leave()
		}
		cancel()
	}
	return errors.Join(errs...)
}

// entry is a notifier with what its registration said.
type entry struct {
	n        notifiers.Notifier
	can      notifiers.Capabilities
	receives []notifiers.Class
	row      string // whose guard its calls share
}

// place is an incident on a target of a tenant, or a message there by its dedupe key.
type place struct{ tenant, target, key string }

// state is what the dispatcher knows of an incident on a target: the id of its first message,
// the digest window with the notices that it folded, and the digest that is not delivered yet.
type state struct {
	tenant tenants.Handle
	first  string
	open   bool
	folded []notifiers.Notification
	owed   *owed
}

// owed is a digest with the dedupe keys of its notices.
type owed struct {
	n    notifiers.Notification
	keys []string
}

type waiting struct {
	tenant tenants.Handle
	n      notifiers.Notification
}

// activation is what one activation of the plugin holds.
type activation struct {
	f       *Fake
	act     *kernel.Context
	tenants tenants.Tenants
	table   *tenants.Table[entry]
	gate    gate.Checker[notifiers.PreSendRequest, notifiers.SendVerdict]

	mu      sync.Mutex
	rows    map[string]*row
	places  map[place]*state
	ids     map[place]string        // what was delivered, by dedupe key
	flights map[place]chan struct{} // what is under way, by dedupe key; each is closed at its end
	delayed []waiting
}

// registry is what the plugin provides: the methods of notifiers.Registry and no other.
type registry struct{ a *activation }

func (r registry) Register(c *kernel.Context, name string, o notifiers.Options, n notifiers.Notifier) error {
	if err := o.Check(); err != nil {
		return err
	}
	if n == nil {
		return fmt.Errorf("%w: %q has no notifier", notifiers.ErrOptions, name)
	}
	id, _ := composition.RowOf(c)
	e := entry{n: n, can: n.Capabilities(), receives: slices.Clone(o.Receives), row: cmp.Or(id, name)}
	return c.Effect(notifiers.Label(name), func() (kernel.Disposer, error) {
		d, err := r.a.table.Add(c, name, e)
		if err == nil {
			r.a.f.mu.Lock()
			defer r.a.f.mu.Unlock()
			r.a.f.notifiers[name] = n
		}
		return d, err
	})
}

func (r registry) Inventory() []notifiers.Registration { return r.a.table.Inventory() }

func (r registry) Targets(ctx context.Context, class notifiers.Class) (out []string, err error) {
	leave, ok := r.a.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return nil, tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, e := range r.a.table.All(ctx) {
		if e.Value.takes(ctx, class) == nil {
			out = append(out, e.Name)
		}
	}
	r.a.f.mu.Lock()
	defer r.a.f.mu.Unlock()
	return out, r.a.f.away
}

func (e entry) takes(ctx context.Context, class notifiers.Class) error {
	switch {
	case !slices.Contains(e.receives, class) || !notifiers.Reaches(ctx, e.n, class):
		return notifiers.ErrNotReceived
	case class == notifiers.Page && !e.can.Direct:
		return notifiers.ErrNotDirect
	}
	return nil
}

func (r registry) Notify(ctx context.Context, n notifiers.Notification) (string, error) {
	a := r.a
	a.f.AddTenant(ctx, "Notify", []byte(n.Title), []byte(n.Body))
	leave, ok := a.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := n.Check(); err != nil {
		return "", err
	}
	e, err := a.table.Lookup(ctx, n.Target)
	if err == nil {
		err = e.Value.takes(ctx, n.Class)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return "", err
	}
	h, _ := tenants.FromContext(ctx)
	return a.once(ctx, place{h.Tenant(), n.Target, n.DedupeKey}, func() (string, error) { return a.notify(ctx, e, n) })
}

// once does what sends the message of key, unless it was delivered. It waits for one that is under
// way.
func (a *activation) once(ctx context.Context, key place, do func() (string, error)) (string, error) {
	for {
		a.mu.Lock()
		id, done := a.ids[key]
		other := a.flights[key]
		if !done && other == nil {
			break
		}
		a.mu.Unlock()
		if done {
			return id, nil
		}
		select {
		case <-other:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	own := make(chan struct{})
	a.flights[key] = own
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.flights, key)
		close(own)
	}()
	return do()
}

// notify scrubs n and sends it, or holds it back.
func (a *activation) notify(ctx context.Context, e tenants.Entry[entry], given notifiers.Notification) (string, error) {
	h, _ := tenants.FromContext(ctx)
	n := given.Clone()
	n.IncidentKey = a.f.pii.Scrub(h.Tenant(), n.IncidentKey)
	n.Title, n.Body = a.f.pii.Scrub(h.Tenant(), n.Title), a.f.pii.Scrub(h.Tenant(), n.Body)
	for i := range n.Fields {
		n.Fields[i].Value = a.f.pii.Scrub(h.Tenant(), n.Fields[i].Value)
	}
	if n.Class == notifiers.Page {
		return a.send(ctx, e, n)
	}
	audience, err := a.tenants.Audience(ctx)
	if err != nil {
		return "", err
	}
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	switch a.gate.Check(within, audience, notifiers.PreSendRequest{Target: n.Target, Severity: n.Severity, IncidentKey: n.IncidentKey}).Verdict {
	case notifiers.Allow:
		return a.first(ctx, e, n, place{h.Tenant(), n.Target, given.IncidentKey})
	case notifiers.Delay:
		a.mu.Lock()
		defer a.mu.Unlock()
		a.delayed = append(a.delayed, waiting{h, given.Clone()})
	}
	return "", ctx.Err()
}

// first sends n when it opens the digest window of its incident, and folds it into that window
// otherwise. A notice of no incident has no window.
func (a *activation) first(ctx context.Context, e tenants.Entry[entry], n notifiers.Notification, at place) (string, error) {
	h, _ := tenants.FromContext(ctx)
	a.mu.Lock()
	if id, done := a.ids[place{at.tenant, at.target, n.DedupeKey}]; done { // by a digest, since once looked
		a.mu.Unlock()
		return id, nil
	}
	s := a.places[at]
	if s == nil || at.key == "" {
		s = &state{tenant: h}
		a.places[at] = s
	}
	held := s.owed != nil && slices.Contains(s.owed.keys, n.DedupeKey) ||
		slices.ContainsFunc(s.folded, func(f notifiers.Notification) bool { return f.DedupeKey == n.DedupeKey })
	if s.open && !held {
		s.folded = append(s.folded, n)
	}
	if s.open || held {
		a.mu.Unlock()
		return "", nil
	}
	s.open = at.key != ""
	a.mu.Unlock()
	return a.deliver(ctx, e, n, s)
}

// deliver sends n, which opened the window of s, where it belongs among the messages of the
// incident.
func (a *activation) deliver(ctx context.Context, e tenants.Entry[entry], n notifiers.Notification, s *state) (string, error) {
	a.mu.Lock()
	if s.first == "" || !e.Value.can.Updates {
		n.Update = false
	}
	if e.Value.can.Threads || n.Update {
		n.ReplyTo = s.first
	}
	a.mu.Unlock()
	id, err := a.send(ctx, e, n)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		s.open = false // the next one is the first again
	} else {
		s.first = cmp.Or(s.first, id)
	}
	return id, err
}

// The limits of the guard.
const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

var errGuard = errors.New("notifiers fake: the guard makes no call")

// row is the cap and the breaker of one row for one tenant.
type row struct {
	flying, failed int       // the calls in flight; the calls that failed in a row
	until          time.Time // with the breaker open: when it lets the next trial through
}

// send calls the notifier under the guard, with nothing that it does not report.
func (a *activation) send(ctx context.Context, e tenants.Entry[entry], n notifiers.Notification) (id string, err error) {
	if !e.Value.can.Actions {
		n.Actions = nil
	}
	h, _ := tenants.FromContext(ctx)
	a.mu.Lock()
	key := h.Tenant() + "/" + e.Value.row
	if a.rows[key] == nil {
		a.rows[key] = &row{}
	}
	w := a.rows[key]
	if w.flying == inFlight || w.failed >= breakAfter && time.Now().Before(w.until) {
		a.mu.Unlock()
		return "", errGuard
	}
	w.flying, w.until = w.flying+1, time.Now().Add(rest)
	a.mu.Unlock()
	id, made, err := call(ctx, e, n.Clone())
	a.mu.Lock()
	defer a.mu.Unlock()
	w.flying--
	switch {
	case !made || err != nil && ctx.Err() != nil: // says nothing of the row
	case err != nil && !errors.Is(err, notifiers.ErrAddress):
		w.failed, w.until = w.failed+1, time.Now().Add(rest)
	default:
		w.failed = 0
	}
	if made && err == nil {
		a.ids[place{h.Tenant(), n.Target, n.DedupeKey}] = id
	}
	if made {
		a.f.mu.Lock()
		defer a.f.mu.Unlock()
		a.f.sent = append(a.f.sent, Sent{h.Tenant(), e.Name, n, id, err})
	}
	return id, err
}

// call makes the one call, with the deadline of the guard and a lease on the notifier's fiber, whose
// unloading ends it. A
// panic of the notifier ends here, as its error. made is false where the fiber is leaving.
func call(ctx context.Context, e tenants.Entry[entry], n notifiers.Notification) (id string, made bool, err error) {
	leave, ok := e.Enter()
	if !ok {
		return "", false, errGuard
	}
	defer leave()
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	defer context.AfterFunc(e.Std, cancel)()
	defer func() {
		if p := recover(); p != nil {
			id, err = "", fmt.Errorf("notifiers fake: the notifier %q panicked with a %T", e.Name, p) // the value may hold what n does
		}
	}()
	if id, err = e.Value.n.Send(within, n); err != nil {
		id = ""
	}
	return id, true, err
}
