// SPDX-License-Identifier: Apache-2.0

// Package core is the dispatcher of chat (06-c3-chatops-oncall.md sections 1.2, 2, 3 and 11; ADR-066, the
// addition on chat). This file has the row and the way of an envelope to its job, post.go the calls of a
// surface, work.go the job of an envelope, and ask.go the way of a question to an agent.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Pillar is the one that routing is asked for where neither the person nor the surface names one.
	Pillar string `json:"pillar" default:"incident"`
	Guard  Guard  `json:"guard"`
}

// Guard bounds the calls of a surface and of a command, for each row and tenant.
type Guard struct {
	// Deadline bounds one call.
	Deadline time.Duration `json:"deadline" default:"30s"`
	// InFlight is how many calls run at once.
	InFlight int `json:"inFlight" default:"8"`
	// BreakAfter is how many failures in a row open the breaker, which lets a trial through once each
	// Rest.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

// Validate refuses a config with which nothing would run.
func Validate(cfg *Config) error {
	switch {
	case cfg.Pillar == "":
		return errors.New("pillar is empty")
	case cfg.Guard.Deadline <= 0 || cfg.Guard.Rest <= 0 || cfg.Guard.InFlight < 1 || cfg.Guard.BreakAfter < 1:
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

const (
	kindTurn  = "turn"  // a question, on the queue of the runs and behind those of incidents
	kindEvent = "event" // a command, a click or a stop

	remember = 7 * 24 * time.Hour // how long an envelope that has run and a message that was posted are known
	keep     = 48 * time.Hour     // how long an envelope is worked on, above the day of a budget
	late     = 10 * time.Second   // for what is written after the end of a caller
	receives = 64                 // envelopes of one surface that are being taken at once
	killed   = 25                 // attempts of a job, which those of a killed process alone count against
)

// Durable is what the row owns: no schema, so it injects no sql. What it has to know of an envelope and of
// a message is in kv.
func Durable() durable.Spec {
	return durable.Spec{KV: true, JobKinds: []durable.JobKind{{Name: kindTurn, Class: durable.QueueInvestigate}, {Name: kindEvent, Class: durable.QueueNotify}}}
}

// surface is one registration.
type surface struct {
	chatsurfaces.Surface
	chatsurfaces.Options
}

// dispatcher is one activation of the row.
type dispatcher struct {
	pillar string
	act    *kernel.Context
	log    *slog.Logger
	mint   tenants.Mint
	dir    tenants.Tenants
	authz  tenants.Authz
	ids    identities.Registry
	pii    pii.PII
	kv     kv.KV
	jobs   jobs.Jobs
	clk    clock.Clock
	comp   composition.Reader
	trees  func(context.Context) error         // tenanttrees.Trees.Ensure
	cases  atomic.Pointer[incidents.Incidents] // nil while nothing provides them

	surfaces *tenants.Table[surface]
	commands *tenants.Table[chatsurfaces.Command]

	// The guards of what comes in, of what goes out and of the commands: a service that takes no message
	// withholds no envelope.
	in, out, runs *guard.Guard
	// In this process the posts of one message take turns.
	posts notifiers.Turns

	acked, dropped, ended metrics.Instrument
}

// Apply provides both registries on c.
func Apply(c *kernel.Context, cfg *Config) error {
	dir, comp, clk, m, log := tenants.Key.Of(c), composition.Key.Of(c), clock.Key.Of(c), metrics.For(c), kernel.LoggerKey.Of(c).For(c)
	guarded := func(what string, deadline time.Duration, inFlight int) *guard.Guard {
		return guard.New(guard.Limits{Deadline: deadline, InFlight: inFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest}, clk.Now, log.With("calls", what))
	}
	d := &dispatcher{pillar: cfg.Pillar, act: c, log: log, mint: tenants.MintKey.Of(c), dir: dir, authz: tenants.AuthzKey.Of(c), ids: identities.Key.Of(c), pii: pii.Key.Of(c),
		kv: kv.Key.Of(c), jobs: jobs.Key.Of(c), clk: clk, comp: comp, trees: tenanttrees.Follow(c),
		surfaces: tenants.NewTable[surface](c, chatsurfaces.Key, dir, comp), commands: tenants.NewTable[chatsurfaces.Command](c, chatsurfaces.CommandsKey, dir, comp),
		in: guarded("intake", chatsurfaces.AckWithin, receives), out: guarded("surface", cfg.Guard.Deadline, cfg.Guard.InFlight), runs: guarded("command", cfg.Guard.Deadline, cfg.Guard.InFlight),
		acked:   m.Histogram("aiops_chat_ack_seconds", "The time in which an envelope was made durable, by surface.", nil, "surface"),
		dropped: m.Counter("aiops_chat_dropped_total", "The envelopes that no tenant of the site has, by surface.", "surface"),
		ended:   m.Counter("aiops_chat_envelopes_total", "The envelopes that were worked on, by surface, kind and how it ended.", "surface", "kind", "outcome")}
	if err := d.jobs.Handle(c, kindEvent, func(ctx context.Context, j jobs.Job) error { return d.work(ctx, j, d.event) }); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(incidents.Key)}, func(w *kernel.Context) error {
		return w.Effect("incidents", func() (kernel.Disposer, error) {
			v := incidents.Key.Of(w)
			d.cases.Store(&v)
			return func(context.Context) error { d.cases.Store(nil); return nil }, nil
		})
	})
	c.When([]kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(routing.Key)}, func(w *kernel.Context) error {
		q := questions{d, w, harnesses.Key.Of(w), routing.Key.Of(w)}
		return d.jobs.Handle(w, kindTurn, func(ctx context.Context, j jobs.Job) error { return d.work(ctx, j, q.turn) })
	})
	return errors.Join(chatsurfaces.Key.Provide(c, chatsurfaces.Registry(registry{d})), chatsurfaces.CommandsKey.Provide(c, chatsurfaces.Commands(commands{d})))
}

// registry and commands are what the row serves: the methods of the two interfaces and no other.
type (
	registry struct{ d *dispatcher }
	commands struct{ d *dispatcher }
)

func (r registry) Register(c *kernel.Context, name string, o chatsurfaces.Options, s chatsurfaces.Surface) error {
	if _, tree := tenants.Scope.From(c); tree {
		return fmt.Errorf("chat: %q is in the tree of a tenant, and a surface receives for every tenant: %w", name, kernel.ErrScope)
	}
	if s == nil {
		return fmt.Errorf("%w: %q has no surface", chatsurfaces.ErrRegistration, name)
	}
	if err := o.Check(); err != nil {
		return err
	}
	if err := c.Effect(chatsurfaces.Label(name), func() (kernel.Disposer, error) { return r.d.surfaces.Add(c, name, surface{s, o}) }); err != nil {
		return err
	}
	c.Go("receive for "+name, func(ctx context.Context) error {
		if err := s.Serve(ctx, sink{r.d, c, name, s}); err != nil || ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("chat: the surface %q receives no more", name) // which nobody would see
	})
	return nil
}

func (r registry) Inventory() []chatsurfaces.Registration { return r.d.surfaces.Inventory() }

func (x commands) Register(c *kernel.Context, cmd chatsurfaces.Command) error {
	if err := cmd.Check(); err != nil {
		return err
	}
	return c.Effect(chatsurfaces.CommandLabel(cmd.Verb), func() (kernel.Disposer, error) { return x.d.commands.Add(c, cmd.Verb, cmd) })
}

func (x commands) List(ctx context.Context) (out []chatsurfaces.Command) {
	if err := x.d.trees(ctx); err != nil {
		x.d.log.WarnContext(ctx, "the commands of a tenant are not known: its tree cannot be made", "error", err)
		return nil
	}
	for _, e := range x.d.commands.All(ctx) {
		e.Value.Run = nil
		out = append(out, e.Value)
	}
	return out
}

func (x commands) Inventory() []chatsurfaces.Registration { return x.d.commands.Inventory() }

// held is the payload of a job: an envelope that a surface gave out.
type held struct {
	Surface  string                       `json:"surface"`
	Envelope chatsurfaces.InboundEnvelope `json:"envelope"`
	Received time.Time                    `json:"received"`
}

// sink takes the envelopes of one registration.
type sink struct {
	d    *dispatcher
	c    *kernel.Context // of the surface
	name string
	s    chatsurfaces.Surface
}

// Send has the surface resolve the tenant, makes its handle, and writes one job under it. The job is unique
// on the surface and the key of the envelope while it has not run, and its handler knows one that has.
func (k sink) Send(ctx context.Context, in *chatsurfaces.InboundEnvelope) error {
	d, began := k.d, time.Now()
	leave, ok := d.act.Enter()
	if !ok {
		return fmt.Errorf("chat after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := in.Check(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, chatsurfaces.AckWithin)
	defer cancel()
	of, err := k.tenant(ctx, in)
	if err == nil {
		_, err = d.surfaces.Lookup(of, k.name)
		if errors.Is(err, tenants.ErrDisabled) {
			err = fmt.Errorf("%w: %w", chatsurfaces.ErrDropped, err)
		}
	}
	if errors.Is(err, chatsurfaces.ErrDropped) {
		d.dropped.Record(ctx, 1, k.name)
		d.log.InfoContext(ctx, "an envelope is dropped", "surface", k.name, "installation", in.At.Installation, "kind", in.Kind, "error", err)
		return err
	}
	if err == nil {
		err = d.enqueue(of, held{k.name, *in, d.clk.Now()})
	}
	if err != nil {
		return err
	}
	d.acked.Record(of, time.Since(began).Seconds(), k.name)
	return nil
}

// tenant returns ctx with the handle of the tenant that the surface resolves in to.
func (k sink) tenant(ctx context.Context, in *chatsurfaces.InboundEnvelope) (context.Context, error) {
	d := k.d
	var mu sync.Mutex
	over := false // of the one call that As is good for
	as := func(ctx context.Context, tenant string) (context.Context, error) {
		mu.Lock()
		defer mu.Unlock()
		if over {
			return nil, fmt.Errorf("%w: the call is over", chatsurfaces.ErrDropped)
		}
		return d.as(ctx, tenant)
	}
	var tenant string
	var dropped error
	within, stop := guard.While(ctx, k.c.Std(), d.act.Std())
	defer stop()
	err := d.in.Do(within, "", k.name, k.c.Enter, func(ctx context.Context) (err error) {
		defer func() { mu.Lock(); over = true; mu.Unlock() }()
		if tenant, err = k.s.ResolveTenant(ctx, in, as); errors.Is(err, chatsurfaces.ErrDropped) {
			dropped, err = err, nil
		}
		return err
	})
	if err = errors.Join(err, dropped); err != nil {
		return nil, err
	}
	return d.as(ctx, tenant)
}

// as makes the handle of a tenant that the site has and that is active.
func (d *dispatcher) as(ctx context.Context, tenant string) (context.Context, error) {
	if tenant == "" || tenant == tenants.Platform {
		return nil, fmt.Errorf("%w: it is of no tenant", chatsurfaces.ErrDropped)
	}
	h, err := d.mint.Mint(tenant)
	if err != nil {
		return nil, err
	}
	ctx = tenants.With(ctx, h)
	rec, err := d.dir.Record(ctx)
	if errors.Is(err, tenants.ErrNotFound) || err == nil && rec.Status != tenants.StatusActive {
		return nil, fmt.Errorf("%w: the tenant is not there or not active", chatsurfaces.ErrDropped)
	}
	if err != nil {
		return nil, err
	}
	return ctx, nil
}

// enqueue writes the job of h under the handle of ctx, in the one transaction of the insert.
func (d *dispatcher) enqueue(ctx context.Context, h held) error {
	body, err := json.Marshal(h)
	if err != nil {
		return err
	}
	j := jobs.Job{Kind: kindEvent, Payload: body, Unique: mark(h.Surface, h.Envelope.Key), Priority: 1, MaxAttempts: killed}
	switch h.Envelope.Kind {
	case chatsurfaces.Question:
		j.Kind, j.Priority = kindTurn, 0
	case chatsurfaces.Stop:
		j.Priority = jobs.MaxPriority
	}
	_, err = d.jobs.Enqueue(ctx, j)
	return err
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// mark is one word for each list of parts, which a chat service may make as long as it likes.
func mark(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// read returns the value of an entry, and false where there is none.
func read[T any](ctx context.Context, store kv.KV, key string) (v T, found bool, err error) {
	raw, found, err := store.Get(ctx, key)
	if err == nil && found {
		err = json.Unmarshal(raw, &v)
	}
	return v, found && err == nil, err
}

// write keeps v, also where the caller has left by now: what it says has happened.
func write(ctx context.Context, store kv.KV, key string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer cancel()
	return store.Set(ctx, key, raw, ttl)
}
