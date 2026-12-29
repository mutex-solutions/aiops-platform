// SPDX-License-Identifier: Apache-2.0

// Package core is the provider of routing (03-c3-kernel.md section 4): this file has the row, what it
// answers and its jobs, notice.go what a notice says, and offers.go what a person can ask for by one.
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// DefaultPillar is the one that gets what names no pillar, or one that the composition does not have.
	DefaultPillar string `json:"defaultPillar" default:"incident"`
	// PublicURL is the address of the public listener as people reach it, as that of the row paging. With it a notice
	// of an incident has a link: to its page where the row of the web interface is on, and else to the API.
	PublicURL string `json:"publicUrl" default:""`
}

// Validate refuses a config with which a notice names no pillar, or a link that leads nowhere.
func Validate(cfg *Config) error {
	u, err := url.Parse(cfg.PublicURL)
	switch {
	case cfg.DefaultPillar == "":
		return errors.New("defaultPillar is empty")
	case cfg.PublicURL != "" && (err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != ""):
		return errors.New("publicUrl is the address of the public listener, with no user, query or fragment")
	}
	return nil
}

// Apply provides routing on c.
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, log: kernel.LoggerKey.Of(c).For(c), comp: composition.Key.Of(c), jobs: jobs.Key.Of(c), kv: kv.Key.Of(c), clk: clock.Key.Of(c), pillar: cfg.DefaultPillar, site: cfg.PublicURL,
		first: metrics.For(c).Histogram("aiops_notify_first_seconds", "The time from the opening of an incident until its notice left for a target, or was held back for a place in its pace or by a listener.", []float64{.1, .25, .5, 1, 2, 5, 10, 30, 60, 300}, "outcome")}
	out := events.Key.Of(c)
	// The subscriptions outlive a dispatcher that is away: the outbox keeps what they missed.
	c.When([]kernel.Dep{kernel.Need(notifiers.Key)}, func(w *kernel.Context) error {
		if err := hold(w, "notifiers", &r.sends, notifiers.Key.Of(w)); err != nil {
			return err
		}
		for _, topic := range append(oncallproviders.Notices(), approval.TopicRequested, approval.TopicDecided, tokens.ExpiringTopic) {
			if err := out.Subscribe(w, topic, r.heard); err != nil {
				return err
			}
		}
		return r.jobs.Handle(w, KindNotify, r.notify)
	})
	c.When([]kernel.Dep{kernel.Need(notifiers.Key), kernel.Need(incidents.Key)}, func(w *kernel.Context) error {
		if err := hold(w, "incidents", &r.cases, incidents.Key.Of(w)); err != nil {
			return err
		}
		for _, topic := range incidents.Topics() {
			if err := out.Subscribe(w, topic, r.heard); err != nil {
				return err
			}
		}
		return nil
	})
	c.When([]kernel.Dep{kernel.Need(executors.Key)}, func(w *kernel.Context) error { return hold(w, "executors", &r.actions, executors.Key.Of(w)) })
	return routing.Key.Provide(c, view{r})
}

// hold keeps v in at while w lives.
func hold[T any](w *kernel.Context, name string, at *atomic.Pointer[T], v T) error {
	return w.Effect(name, func() (kernel.Disposer, error) {
		at.Store(&v)
		return func(context.Context) error { at.Store(nil); return nil }, nil
	})
}

type row struct {
	act     *kernel.Context
	log     *slog.Logger
	comp    composition.Reader
	jobs    jobs.Jobs
	kv      kv.KV
	clk     clock.Clock
	pillar  string
	site    string // Config.PublicURL
	sends   atomic.Pointer[notifiers.Registry]
	cases   atomic.Pointer[incidents.Incidents]
	actions atomic.Pointer[executors.Registry]
	first   metrics.Instrument
	said    sync.Map // the tenants and classes that nobody receives, each once in the log
}

// view is what the row serves: the methods of routing.Routing and no other.
type view struct{ r *row }

func (r *row) enter(ctx context.Context) (func(), error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("router after release: %w", kernel.ErrInactive)
	}
	err := ctx.Err()
	if h, _ := tenants.FromContext(ctx); err == nil && h.Tenant() == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func (v view) Pillar(ctx context.Context, a routing.Ask) (routing.Route, error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return routing.Route{}, err
	}
	defer leave()
	g, _ := v.r.comp.Committed(composition.ScopeProcess)
	return routing.Choose(a, v.r.pillar, func(id string) (string, bool) {
		// One that admission detached is there, and says so where its runs wait. One that an operator
		// disabled is not.
		for _, x := range slices.Concat(g.Rows, slices.DeleteFunc(slices.Clone(g.Unmounted), func(x composition.Row) bool { return !x.Denied })) {
			if x.ID == harnesses.PillarRow(id) {
				channel, _ := x.Config["defaultChannel"].(string)
				return channel, true
			}
		}
		return "", false
	})
}

func (v view) Targets(ctx context.Context, class notifiers.Class) ([]string, error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	d := v.r.sends.Load()
	if d == nil {
		return nil, routing.ErrAway
	}
	to, err := (*d).Targets(ctx, class)
	if errors.Is(err, kernel.ErrInactive) { // it is leaving
		return nil, routing.ErrAway
	}
	return to, err
}

// KindNotify is the job of a notice (03-c3-kernel.md section 8.2).
const KindNotify = "notify"

const (
	again   = 30 * time.Second // until the targets that may be missing are asked for again
	longest = 24 * time.Hour   // that a notice waits for them
	page    = 1000             // the most lines that incidents.Timeline returns
	// patience is how long a notice tries to have the earlier ones of its incident out first. A target that
	// is down takes neither, and one that refuses a single message has the later ones.
	patience = time.Minute
	remember = 30 * 24 * time.Hour // how far a target is in an incident, from its last notice on
)

// work is what a job gets: an event, and the one target that it sends its notice to, "" for the job
// that finds the targets.
type work struct {
	Topic   string          `json:"topic"`
	ID      string          `json:"id"` // of the event
	Payload json.RawMessage `json:"payload"`
	Target  string          `json:"target,omitempty"`
	// Told are the targets that have a job already, and Since is when the event came.
	Told  []string  `json:"told,omitempty"`
	Since time.Time `json:"since"`
}

// heard leaves the notice of an event to a job, so that a target that is slow holds up no event. For a class that
// nobody receives there is none, and the log says so once. An error of Targets, and a process that still boots,
// say that somebody may come, which the job waits for.
func (r *row) heard(ctx context.Context, e events.Event) error {
	class, err := classOf(e.Topic, e.Payload)
	if err != nil {
		return fmt.Errorf("router: the event %s does not read: %w", e.ID, err)
	}
	if class == "" {
		return nil
	}
	if d := r.sends.Load(); d != nil {
		_, up := r.comp.Committed(composition.ScopeProcess)
		if to, err := (*d).Targets(ctx, class); up && err == nil && len(to) == 0 {
			h, _ := tenants.FromContext(ctx)
			if _, was := r.said.LoadOrStore([2]string{h.Tenant(), string(class)}, true); !was {
				r.log.WarnContext(ctx, "nobody receives the notices of a class, so none is sent: give a notifier its address, such as the url of notifier-webhook, which counts from the next notice on", "tenant", h.Tenant(), "class", class)
			}
			return nil
		}
	}
	return r.leaves(ctx, work{Topic: e.Topic, ID: e.ID, Payload: e.Payload, Since: r.clk.Now()}, e.ID, time.Time{})
}

func (r *row) leaves(ctx context.Context, w work, unique string, at time.Time) error {
	payload, err := json.Marshal(w)
	if err == nil {
		_, err = r.jobs.Enqueue(ctx, jobs.Job{Kind: KindNotify, Payload: payload, Unique: unique, RunAt: at})
	}
	return err
}

// notify is one attempt of a job. The job of an event makes one for each target, so that one that is
// down delays no other, and looks again for a target whose row is away.
func (r *row) notify(ctx context.Context, job jobs.Job) error {
	var w work
	if err := json.Unmarshal(job.Payload, &w); err != nil {
		return err
	}
	d := r.sends.Load()
	if d == nil {
		return jobs.SnoozeFor(again)
	}
	if w.Target != "" {
		err := r.send(ctx, *d, w)
		if errors.Is(err, tenanttrees.ErrNoTree) { // the tree of the tenant is away: the job snoozes, and the attempt does not count
			return jobs.SnoozeFor(again)
		}
		return err
	}
	class, err := classOf(w.Topic, w.Payload)
	if err != nil {
		return err
	}
	to, away := (*d).Targets(ctx, class)
	for _, target := range to {
		if !slices.Contains(w.Told, target) {
			one := w
			one.Target, one.Told = target, nil
			if err := r.leaves(ctx, one, w.ID+"/"+target, time.Time{}); err != nil {
				return err
			}
			w.Told = append(w.Told, target)
		}
	}
	h, _ := tenants.FromContext(ctx)
	switch {
	case away == nil:
		return nil
	case r.clk.Now().Sub(w.Since) > longest:
		r.log.WarnContext(ctx, "a notice was not sent to every target that may be there", "tenant", h.Tenant(), "topic", w.Topic, "sent to", strings.Join(w.Told, " "), "error", away)
		return nil
	}
	return r.leaves(ctx, w, fmt.Sprint(w.ID, "/again/", r.clk.Now().UnixNano()), r.clk.Now().Add(again))
}

// send sends the notice of w, behind those of its incident that arose before it. Their events come in the
// order of each topic alone and their jobs in none, so a job sends what is still owed itself: the dispatcher
// delivers a notice once, and a second call for one that is on its way ends after the first. What the timeline
// has from more than a day ago is owed to nobody any more.
//
// ponytail: a notice on what became of a page comes behind what the incident told before it, and an incident
// does not wait for one, since the timeline has no line that tells it. Give paging one when that shows.
func (r *row) send(ctx context.Context, d notifiers.Registry, w work) error {
	in, to, owed, err := r.owed(ctx, w)
	if err != nil {
		return err
	}
	for _, before := range owed {
		if err := r.tell(ctx, d, before, in); ctx.Err() != nil || err != nil && r.clk.Now().Sub(w.Since) < patience {
			return fmt.Errorf("router: the notice of %s waits for that of %s: %w", w.Topic, before.Topic, cmp.Or(err, ctx.Err()))
		} else if err != nil {
			continue
		}
	}
	if to.Entry == 0 {
		in.Opened = time.Time{} // which was measured
	}
	if err := r.tell(ctx, d, w, in); err != nil || to.Entry == 0 {
		return err
	}
	return r.kv.Set(ctx, to.key(w.Target), []byte(strconv.Itoa(to.Entry)), remember)
}

// reached is how far a target is in an incident: the last line of the timeline that it was told of.
type reached struct {
	Incident string `json:"incident"`
	Entry    int    `json:"entry"`
}

func (at reached) key(target string) string { return "told/" + target + "/" + at.Incident }

// owed returns the notices of the incident of w that arose before it and that its target may not have, and
// how far the target is once it has them and w: the zero value where w is of no incident, or tells no more
// than the target knows.
func (r *row) owed(ctx context.Context, w work) (in incidents.Record, to reached, out []work, err error) {
	cases := r.cases.Load()
	if class, err := classOf(w.Topic, w.Payload); cases == nil || err != nil || class == notifiers.Approval {
		return in, to, nil, err
	}
	if err := json.Unmarshal(w.Payload, &to); err != nil || to.Incident == "" { // the watch over the alerting path
		return in, reached{}, nil, err
	}
	has := 0
	raw, _, err := r.kv.Get(ctx, to.key(w.Target))
	if err == nil && raw != nil {
		has, err = strconv.Atoi(string(raw))
	}
	if err != nil {
		return in, to, nil, err
	}
	own := to.Entry // 0 for what paging tells
	in, err = (*cases).Get(ctx, to.Incident)
timeline:
	for after := has; err == nil; {
		var lines []incidents.Entry
		if lines, err = (*cases).Timeline(ctx, to.Incident, after); err != nil || len(lines) == 0 {
			break
		}
		for _, l := range lines {
			after = l.Seq
			if own > 0 && l.Seq >= own || own == 0 && l.At.After(w.Since) {
				break timeline
			}
			if r.clk.Now().Sub(l.At) > longest {
				continue
			}
			e, tells := in.Tells(l)
			if !tells {
				continue
			}
			payload, err := json.Marshal(e)
			if err != nil {
				return in, to, nil, err
			}
			if class, err := classOf(l.Kind, payload); err == nil && class != "" {
				out = append(out, work{Topic: l.Kind, Payload: payload, Target: w.Target, Since: w.Since})
				to.Entry = max(own, l.Seq)
			}
		}
		if len(lines) < page {
			break
		}
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return in, reached{}, nil, nil // purged
	}
	if to.Entry <= has {
		to = reached{}
	}
	return in, to, out, err
}

// tell writes the notice of w and sends it. A target that has left meanwhile gets none. For the opening of in it
// measures the time since then.
func (r *row) tell(ctx context.Context, d notifiers.Registry, w work, in incidents.Record) error {
	n, err := r.notice(ctx, w)
	if err != nil || n == nil {
		return err
	}
	n.Target = w.Target
	id, err := d.Notify(ctx, *n)
	if err == nil && w.Topic == incidents.TopicOpened && !in.Opened.IsZero() {
		r.first.Record(ctx, max(0, r.clk.Now().Sub(in.Opened).Seconds()), map[bool]string{true: "sent", false: "held"}[id != ""])
	}
	if errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled) || errors.Is(err, notifiers.ErrNotReceived) {
		return nil
	}
	return err
}
