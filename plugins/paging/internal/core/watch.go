// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// rounds has each minute give a turn to every tenant, where this process leads, and says of the row that
// a beat is missed. The turn is a job of the tenant, so none waits for another's provider. A schedule of
// jobs would do the same with no tenant, which is for the consumers of platformSql alone.
func (r *row) rounds(c *kernel.Context, dir tenants.Tenants, mint tenants.Mint) {
	each := func(ctx context.Context, do func(context.Context) error) error {
		ids, err := dir.List(ctx)
		if err != nil {
			return err
		}
		var errs []error
		for _, id := range ids {
			h, err := mint.Mint(id)
			if err == nil {
				err = do(tenants.With(ctx, h))
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("paging: the tenant %s: %w", id, err))
			}
		}
		return errors.Join(errs...)
	}
	health.For(c).Probe("watchdog", func(ctx context.Context) (health.Status, string) {
		// ponytail: one read for each tenant within the second of a probe; a cell with thousands of them
		// needs the count from a table of the platform.
		var silent []string
		err := each(ctx, func(ctx context.Context) error {
			v, err := view{r}.Watch(ctx)
			if v.Missed {
				silent = append(silent, tenantOf(ctx))
			}
			return err
		})
		switch {
		case len(silent) > 0:
			return health.Failed, fmt.Sprintf("no beat of the alerting path came in %s for the tenants %q: the ruler, the alert router or its way to the ingest is down", r.cfg.WatchdogTimeout, silent)
		case err != nil:
			return health.Failed, "the watch does not read: " + err.Error()
		}
		return health.OK, ""
	})
	c.Go("paging rounds", func(ctx context.Context) error {
		for {
			t, err := r.clk.After(c, oncallproviders.Refresh)
			if err != nil {
				return nil // the row unloads
			}
			select {
			case <-t.C():
			case <-ctx.Done():
				return nil
			}
			leads, err := r.jobs.Leader(ctx)
			if err == nil && leads {
				err = each(ctx, func(ctx context.Context) error {
					// One attempt: the next turn is a minute away.
					_, err := r.jobs.Enqueue(ctx, jobs.Job{Kind: kindTurn, Unique: kindTurn, MaxAttempts: 1})
					return err
				})
			}
			if err != nil && ctx.Err() == nil {
				r.log.WarnContext(ctx, "a round was not made for every tenant, and the next one is", "in", oncallproviders.Refresh, "error", err)
			}
		}
	})
}

// turn is what is done for a tenant once a minute. Who is on call comes last, since a provider that does not
// answer takes a deadline for each question until its breaker opens.
func (r *row) turn(ctx context.Context, _ jobs.Job) error {
	list, err := r.bindings(ctx)
	if err != nil {
		return err
	}
	return errors.Join(r.misses(ctx, list), r.looks(ctx, true), r.asksWho(ctx, list))
}

// look is the second one of a minute at the live pages (06-c3-chatops-oncall.md section 8, every 30 s).
func (r *row) look(ctx context.Context, _ jobs.Job) error { return r.looks(ctx, false) }

// looks asks after each live page, tells a provider what it was not told, and starts the job of a page
// that waits for one, should that be gone. A provider that fails holds up none of the others.
func (r *row) looks(ctx context.Context, again bool) error {
	var errs []error
	seen := 0
	for after := ""; ; {
		var pages []pageRow
		if err := r.in(ctx, func(u *unit) (err error) {
			pages, err = sql.ExecList(ctx, u.tx, livePages, liveAfter{after, true})
			return err
		}); err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, p := range pages {
			after = p.Incident
			var err error
			switch {
			case p.Status == string(oncallproviders.Pending):
				err = r.in(ctx, func(u *unit) error { return u.leaves(kindPage, p.Incident, patient, ask{p.Incident}) })
			case p.Owes != "":
				err = r.settle(ctx, p)
			default:
				err = r.reads(ctx, p)
			}
			if err != nil {
				r.log.WarnContext(ctx, "a page was not looked after", "tenant", tenantOf(ctx), "incident", p.Incident, "provider", p.Provider, "error", err)
			}
		}
		seen += len(pages)
		if len(pages) < listed {
			break
		}
	}
	if again && seen > 0 {
		_, err := r.jobs.Enqueue(ctx, jobs.Job{Kind: kindLook, Unique: kindLook, MaxAttempts: 1, RunAt: r.clk.Now().Add(oncallproviders.Reconcile)})
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// duty is an entry of the cache of who is on call.
type duty struct {
	Provider string                 `json:"provider"`
	Policy   string                 `json:"policy"`
	OnCall   oncallproviders.OnCall `json:"onCall"`
	At       time.Time              `json:"at"`
}

const (
	whoKey = "who/"
	// keep is how long an old answer stays, with its age, for a reader who is told that it is old.
	keep = 24 * time.Hour
)

// asksWho writes the cache: one call for each binding. A provider that fails leaves the old entry.
func (r *row) asksWho(ctx context.Context, list []oncallproviders.Binding) error {
	var errs []error
	for _, b := range list {
		d := duty{Provider: b.Provider, Policy: b.Policy}
		if err := r.call(ctx, b.Provider, func(ctx context.Context, x oncallproviders.Provider) error {
			got, err := x.WhoIsOnCall(ctx, &oncallproviders.WhoRequest{Policy: b.Policy})
			if err == nil {
				err = got.Check()
			}
			if err == nil {
				d.OnCall, d.At = *got, r.now()
			}
			return err
		}); err != nil {
			r.log.WarnContext(ctx, "who is on call is not known", "tenant", tenantOf(ctx), "match", b.Match, "provider", b.Provider, "error", err)
			continue
		}
		v, err := json.Marshal(d)
		if err == nil {
			err = r.kv.Set(ctx, whoKey+b.Match, v, keep)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// received looks for the beat of the dead-man watch in what a sender sent. It comes as every alert does,
// so it proves the ingest and its queue too.
func (r *row) received(ctx context.Context, reg signals.Registry, e events.Event) error {
	var said signals.Received
	if err := json.Unmarshal(e.Payload, &said); err != nil {
		return fmt.Errorf("paging: the event %s does not read: %w", e.ID, err)
	}
	if said.Alerts == 0 {
		return nil
	}
	g, err := reg.Group(ctx, said.Group)
	if errors.Is(err, signals.ErrUnknown) { // it is gone
		return nil
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(g.Signals, func(s signals.Stored) bool {
		return s.Kind == signals.Alert && s.State == signals.Firing && correlator.Beat(s.Signal)
	}) {
		return nil
	}
	return r.beat(ctx, g.Received)
}

// watchID is the id of the one row of a tenant.
const watchID = "watchdog"

// holdsWatch returns the row of the tenant, made where there is none, and holds it.
func (u *unit) holdsWatch() (watchRow, error) {
	w, known, err := absent(exec(u, holdWatch, watchHeld{watchID, u.now}))
	if err == nil && !known {
		w = watchRow{ID: watchID, Held: u.now}
		_, err = exec(u, addWatch, w)
	}
	return w, err
}

// beat is one beat, which came at at. A bound provider with a monitor of its own gets it too (ADR-021), but
// none that came before or that waited in the queue for longer than the timeout: the path is not well then.
func (r *row) beat(ctx context.Context, at time.Time) error {
	var list []oncallproviders.Binding
	fresh := false
	at = at.UTC().Truncate(time.Microsecond)
	if err := r.in(ctx, func(u *unit) error {
		w, err := u.holdsWatch()
		if err != nil {
			return err
		}
		if list, err = u.bindings(); err != nil || w.Beat != nil && !w.Beat.Before(at) { // the outbox brought it twice, or late
			return err
		}
		fresh = u.now.Sub(at) < r.cfg.WatchdogTimeout
		if !fresh && w.Missed {
			return nil
		}
		if w.Missed && w.Told {
			e := oncallproviders.WatchEvent{Since: u.since(w)}
			if w.Beat != nil {
				e.Beat = w.Beat.UTC()
			}
			if err := u.tells(oncallproviders.TopicRecovered, e); err != nil {
				return err
			}
		}
		w.Beat, w.Missed, w.Told = &at, false, false
		_, err = exec(u, setWatch, w)
		return err
	}); err != nil || !fresh {
		return err
	}
	target, asked := "", true
	for _, name := range providers(list) {
		if err := r.call(ctx, name, func(ctx context.Context, x oncallproviders.Provider) error {
			hb, ok := x.(oncallproviders.Heartbeater)
			if !ok {
				return nil
			}
			got, err := hb.Heartbeat(ctx)
			if err == nil {
				err = got.Check()
			}
			if err == nil && got != nil && target == "" {
				target = got.URL
			}
			return err
		}); err != nil {
			// Its monitor misses the beat and says so by its own policy; the next beat is a minute away.
			r.log.WarnContext(ctx, "a provider did not take the beat", "tenant", tenantOf(ctx), "provider", name, "error", err)
			asked = false
		}
	}
	if !asked {
		return nil
	}
	return r.in(ctx, func(u *unit) error {
		w, err := u.holdsWatch()
		if err != nil || w.Target == target {
			return err
		}
		w.Target = target
		_, err = exec(u, setWatch, w)
		return err
	})
}

func (w watchRow) watch() oncallproviders.Watch {
	out := oncallproviders.Watch{Missed: w.Missed, Target: w.Target}
	if w.Beat != nil {
		out.Beat = w.Beat.UTC()
	}
	return out
}

// providers are the names of the bindings, each once.
func providers(list []oncallproviders.Binding) (out []string) {
	for _, b := range list {
		if !slices.Contains(out, b.Provider) {
			out = append(out, b.Provider)
		}
	}
	return out
}

// since is when the silence began: at the last beat, or at the start of the row where that is later, so
// that a restart gives one timeout of grace and no more (ADR-021 decision 3).
func (u *unit) since(w watchRow) time.Time {
	if w.Beat != nil && w.Beat.After(u.r.started) {
		return w.Beat.UTC()
	}
	return u.r.started
}

// misses says that no beat came in the timeout. Where no bound provider keeps a monitor the notifiers are
// told, and nobody is paged (ADR-021 decision 4).
func (r *row) misses(ctx context.Context, list []oncallproviders.Binding) error {
	kept := false
	for _, name := range providers(list) {
		e, err := r.table.Lookup(ctx, name)
		_, beats := e.Value.(oncallproviders.Heartbeater)
		kept = kept || err == nil && beats
	}
	return r.in(ctx, func(u *unit) error {
		w, known, err := absent(exec(u, getWatch, ofID{watchID}))
		if err != nil || !known && r.cfg.Watchdog != expected {
			return err
		}
		if w.Missed || w.Beat == nil && r.cfg.Watchdog != expected || u.now.Sub(u.since(w)) < r.cfg.WatchdogTimeout {
			return nil
		}
		if w, err = u.holdsWatch(); err != nil || w.Missed || u.now.Sub(u.since(w)) < r.cfg.WatchdogTimeout {
			return err // a beat came at this moment
		}
		w.Missed, w.Told = true, !kept
		if w.Told {
			e := oncallproviders.WatchEvent{Since: u.since(w)}
			if w.Beat != nil {
				e.Beat = w.Beat.UTC()
			}
			if err := u.tells(oncallproviders.TopicMissed, e); err != nil {
				return err
			}
		}
		_, err = exec(u, setWatch, w)
		return err
	})
}
