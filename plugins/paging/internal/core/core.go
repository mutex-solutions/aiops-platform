// SPDX-License-Identifier: Apache-2.0

// Package core is the provider of oncallProviders (06-c3-chatops-oncall.md section 8; ADR-021; ADR-055
// part 2). This file has the row and what its calls and writes share, page.go the one page of an
// incident, watch.go the turns of each minute and the dead-man watch, view.go what is served to other
// plugins, api.go the routes, and store.go the schema.
package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// PublicURL is the address of the public listener as people reach it. With it a page has a link to its
	// incident: the page of the web interface where the row of that is on, and else the address of the API.
	PublicURL string `json:"publicUrl" default:""`
	// Attempts is how often a provider is asked for one page before the page has failed. They come a
	// minute apart at most, so the default is about an hour. Twice as often, and half a minute apart, it is
	// told that a page is over whose answer never came.
	Attempts int `json:"attempts" default:"60"`
	// Watchdog is "expected" where the alert router of the site sends the beat of the dead-man watch. A
	// tenant is then watched from the start, and else from its first beat on (ADR-021 decision 3).
	Watchdog string `json:"watchdog" default:""`
	// WatchdogRoute has the intervals of the route of the beat, as the alert router has them, and
	// WatchdogTimeout how long none may come (ADR-021 decision 2).
	WatchdogRoute   Route         `json:"watchdogRoute"`
	WatchdogTimeout time.Duration `json:"watchdogTimeout" default:"10m"`
	Guard           Guard         `json:"guard"`
}

// Route is the intervals of a route of an alert router.
type Route struct {
	GroupInterval  time.Duration `json:"groupInterval" default:"1m"`
	RepeatInterval time.Duration `json:"repeatInterval" default:"30s"`
}

// Guard bounds the calls of one provider for one tenant (sdk/guard).
type Guard struct {
	Deadline   time.Duration `json:"deadline" default:"10s"`
	InFlight   int           `json:"inFlight" default:"8"`
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

const expected = "expected"

// Validate refuses a config with which a page is not asked for, or a beat that is only slow counts as
// missed.
func Validate(cfg *Config) error {
	u, err := url.Parse(cfg.PublicURL)
	least, floor := oncallproviders.Timeout(cfg.WatchdogRoute.GroupInterval, cfg.WatchdogRoute.RepeatInterval)
	switch {
	case cfg.PublicURL != "" && (err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != ""):
		return errors.New("publicUrl is the address of the public listener, with no user, query or fragment")
	case cfg.Attempts < 1 || cfg.Attempts > 1000:
		return errors.New("attempts must be from 1 to 1000")
	case cfg.Watchdog != "" && cfg.Watchdog != expected:
		return errors.New(`watchdog is "expected" or nothing`)
	case cfg.WatchdogRoute.GroupInterval <= 0 || cfg.WatchdogRoute.RepeatInterval <= 0:
		return errors.New("groupInterval and repeatInterval of watchdogRoute must be positive")
	case cfg.WatchdogTimeout < least:
		return fmt.Errorf("watchdogTimeout must be at least %s: three times the longest gap between two beats, which is repeatInterval and twice groupInterval, and never under %s", least, floor)
	case cfg.Guard.Deadline <= 0 || cfg.Guard.Rest <= 0 || cfg.Guard.InFlight < 1 || cfg.Guard.BreakAfter < 1:
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

// row is one activation.
type row struct {
	cfg     Config
	act     *kernel.Context
	log     *slog.Logger
	db      sql.DB
	kv      kv.KV
	comp    composition.Reader
	jobs    jobs.Jobs
	events  events.Events
	clk     clock.Clock
	table   *tenants.Table[oncallproviders.Provider]
	trees   func(context.Context) error // tenanttrees.Trees.Ensure
	guard   *guard.Guard
	started time.Time
	cases   atomic.Pointer[incidents.Incidents] // nil while the key has no provider
}

// Apply provides oncallProviders on c. With no provider registered the row is ACTIVE all the same, and
// says on each incident that nobody is paged (ADR-055 part 2, decision 3).
func Apply(c *kernel.Context, cfg *Config) error {
	dir, log, clk := tenants.Key.Of(c), kernel.LoggerKey.Of(c).For(c), clock.Key.Of(c)
	r := &row{cfg: *cfg, act: c, log: log, db: sql.Key.Of(c), kv: kv.Key.Of(c), comp: composition.Key.Of(c), jobs: jobs.Key.Of(c), events: events.Key.Of(c), clk: clk,
		table: tenants.NewTable[oncallproviders.Provider](c, oncallproviders.Key, dir, composition.Key.Of(c)), trees: tenanttrees.Follow(c),
		guard:   guard.New(guard.Limits{Deadline: cfg.Guard.Deadline, InFlight: cfg.Guard.InFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest}, clk.Now, log.With("registry", oncallproviders.Key.Name())),
		started: clk.Now().UTC().Truncate(time.Microsecond)}
	c.When([]kernel.Dep{kernel.Need(incidents.Key)}, func(w *kernel.Context) error {
		if err := w.Effect("incidents", func() (kernel.Disposer, error) {
			cases := incidents.Key.Of(w)
			r.cases.Store(&cases)
			return func(context.Context) error { r.cases.Store(nil); return nil }, nil
		}); err != nil {
			return err
		}
		for _, topic := range []string{incidents.TopicOpened, incidents.TopicJoined, incidents.TopicResolved, incidents.TopicMerged} {
			if err := r.events.Subscribe(w, topic, r.heard); err != nil {
				return err
			}
		}
		return errors.Join(r.jobs.Handle(w, kindPage, r.work), r.jobs.Handle(w, kindNote, r.note))
	})
	c.When([]kernel.Dep{kernel.Need(signals.Key)}, func(w *kernel.Context) error {
		reg := signals.Key.Of(w)
		return r.events.Subscribe(w, signals.TopicReceived, func(ctx context.Context, e events.Event) error { return r.received(ctx, reg, e) })
	})
	if err := errors.Join(r.jobs.Handle(c, kindSettle, r.settles), r.jobs.Handle(c, kindTurn, r.turn), r.jobs.Handle(c, kindLook, r.look)); err != nil {
		return err
	}
	r.rounds(c, dir, tenants.MintKey.Of(c))
	c.When([]kernel.Dep{kernel.Need(httpdef.Key)}, func(w *kernel.Context) error { return r.serve(w, httpdef.Key.Of(w)) })
	return oncallproviders.Key.Provide(c, view{r})
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// now is the time as the tables keep it.
func (r *row) now() time.Time { return r.clk.Now().UTC().Truncate(time.Microsecond) }

// enter is the lease of a call on the row, for a tenant.
func (r *row) enter(ctx context.Context) (func(), error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("paging after release: %w", kernel.ErrInactive)
	}
	err := ctx.Err()
	if err == nil && tenantOf(ctx) == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

// unit is one transaction of a tenant. Its events and jobs are written with it.
type unit struct {
	r   *row
	ctx context.Context
	tx  sql.Tx
	now time.Time
}

func (r *row) in(ctx context.Context, fn func(*unit) error) error {
	leave, err := r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return r.db.InTx(ctx, func(tx sql.Tx) error { return fn(&unit{r, ctx, tx, r.now()}) })
}

func exec[In, Out any](u *unit, op sql.Operation[In, Out], in In) (Out, error) {
	return sql.Exec(u.ctx, u.tx, op, in)
}

func (u *unit) tells(topic string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.r.events.EmitTx(u.tx, events.Event{Topic: topic, Payload: b})
}

func (u *unit) leaves(kind, unique string, attempts int, payload any) error {
	b, err := json.Marshal(payload)
	if err == nil {
		_, err = u.r.jobs.EnqueueTx(u.tx, jobs.Job{Kind: kind, Payload: b, Unique: unique, MaxAttempts: attempts})
	}
	return err
}

// says leaves one line of the timeline to a job, so that it comes with the transaction or not at all.
func (u *unit) says(incident, text string) error {
	return u.leaves(kindNote, incident+"/"+text, patient, line{incident, text})
}

// patient is how many attempts a job has that fails only while its stores are away.
const patient = 1000

type line struct {
	Incident string `json:"incident"`
	Text     string `json:"text"`
}

// note writes one line, once: each text here is said of an incident one time at most, so one that is
// there already was written by an attempt whose end nobody saw, or by an event that came twice.
func (r *row) note(ctx context.Context, job jobs.Job) error {
	var l line
	if err := json.Unmarshal(job.Payload, &l); err != nil {
		return err
	}
	cases := r.cases.Load()
	if cases == nil {
		return jobs.SnoozeFor(oncallproviders.Reconcile)
	}
	for after := 0; ; {
		lines, err := (*cases).Timeline(ctx, l.Incident, after)
		if errors.Is(err, incidents.ErrNotFound) { // purged
			return nil
		}
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			break
		}
		for _, x := range lines {
			if x.Kind == incidents.KindNote && x.Text == l.Text {
				return nil
			}
			after = x.Seq
		}
	}
	err := (*cases).Note(ctx, l.Incident, l.Text)
	if errors.Is(err, incidents.ErrNotFound) {
		return nil
	}
	return err
}

// errAway says that a provider that is there, or may be, cannot be called now. No call was made.
var errAway = errors.New("paging: the provider is not ready")

// call makes one call of the provider name for the tenant of ctx: with a deadline, and with a cap and a
// breaker for the tenant and the row. The error matches errAway where it made none that counts. That a page
// is gone, or that there is no such policy, is an answer, and no failure of the provider.
func (r *row) call(ctx context.Context, name string, do func(context.Context, oncallproviders.Provider) error) error {
	e, err := r.table.Lookup(ctx, name)
	if errors.Is(err, tenants.ErrNotMounted) {
		if err = r.trees(ctx); err == nil {
			e, err = r.table.Lookup(ctx, name)
		}
	}
	if errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled) {
		return err
	}
	if err != nil { // it is not mounted, or the directory says nothing of its row now
		return fmt.Errorf("%w: %w", errAway, err)
	}
	held, stop := guard.While(ctx, e.Std, r.act.Std())
	defer stop()
	made, says := false, error(nil)
	err = r.guard.Do(held, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) error {
		made = true
		err := do(ctx, e.Value)
		if errors.Is(err, oncallproviders.ErrGone) || errors.Is(err, oncallproviders.ErrUnknownPolicy) {
			says, err = err, nil
		}
		return err
	}, "name", e.Name)
	if err != nil && (!made || errors.Is(err, guard.ErrLeaving)) {
		return fmt.Errorf("%w: %w", errAway, err)
	}
	return cmp.Or(err, says)
}

// bindings are those of the tenant.
func (u *unit) bindings() (out []oncallproviders.Binding, err error) {
	rows, err := sql.ExecList(u.ctx, u.tx, listBindings, none{})
	for _, b := range rows {
		out = append(out, b.binding())
	}
	return out, err
}

func (r *row) bindings(ctx context.Context) (out []oncallproviders.Binding, err error) {
	err = r.in(ctx, func(u *unit) error { out, err = u.bindings(); return err })
	return out, err
}

// usable says whether an incident with the binding b, where bound, can be paged: nil, ErrNoProvider or
// ErrNoPolicy, or an error for who cannot tell now. A provider that is there and not ready is one.
func (r *row) usable(ctx context.Context, b oncallproviders.Binding, bound bool) error {
	if err := r.trees(ctx); err != nil {
		return fmt.Errorf("paging: the tree of the tenant: %w", err)
	}
	_, err := r.table.Lookup(ctx, cmp.Or(b.Provider, "-")) // with none bound: may a row have one that nobody heard of yet?
	switch {
	case !bound && (len(r.table.All(ctx)) > 0 || errors.Is(err, tenants.ErrNotMounted)):
		return oncallproviders.ErrNoPolicy
	case bound && (err == nil || errors.Is(err, tenants.ErrNotMounted)):
		return nil
	case errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled):
		return oncallproviders.ErrNoProvider
	}
	return err
}

// link is the address of an incident, "" where the site says no public one. The row of the pages has the role api
// alone, so a process of another role reads of the composition that they are on (ADR-072, step 3).
func (r *row) link(incident string) string {
	if r.cfg.PublicURL == "" {
		return ""
	}
	at := "/v1/incidents/"
	g, _ := r.comp.Committed(composition.ScopeProcess)
	pages := func(x composition.Row) bool { return x.Plugin == "aiops/web" }
	if slices.ContainsFunc(g.Rows, pages) || slices.ContainsFunc(g.Unmounted, func(x composition.Row) bool { return pages(x) && x.Elsewhere }) {
		at = "/ui/incidents/"
	}
	return strings.TrimRight(r.cfg.PublicURL, "/") + at + url.PathEscape(incident)
}
