// SPDX-License-Identifier: Apache-2.0

// Package core is the dispatcher of signal-core. This file holds the row and its registry,
// request.go the way of a request to its acknowledgement, job.go what is made of a payload after
// that, and admin.go the tokens and the maps of a tenant.
package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Limits are what one tenant may send, over every replica, where its own limits
	// (tenants.Limits.Ingest) do not say.
	Limits Limits `json:"limits"`
	// Repeat is how long a payload that comes again is the same delivery, which is answered and not
	// read again. After it the sender says the same once more: that an alert still fires, or that
	// it is still there itself.
	Repeat time.Duration `json:"repeat" default:"30s"`
	// Keep is how long a payload is kept.
	Keep  time.Duration `json:"keep" default:"720h"`
	Guard Guard         `json:"guard"`
}

// Limits bound a tenant. The first four are the bucket of the admission, and the others what
// waits and what is stored.
type Limits struct {
	PerSecond      int64 `json:"perSecond" default:"50"`
	Burst          int64 `json:"burst" default:"1000"`
	BytesPerSecond int64 `json:"bytesPerSecond" default:"4194304"`
	BytesBurst     int64 `json:"bytesBurst" default:"67108864"`
	// Waiting is how many payloads may wait for their job.
	Waiting int64 `json:"waiting" default:"5000"`
	// BytesPerDay is how much of payloads is stored in a day (UTC).
	BytesPerDay int64 `json:"bytesPerDay" default:"4294967296"`
}

// Guard bounds the calls of a contribution for each row and tenant. InFlight holds for a row over all
// tenants too: one below the workers of a class leaves some of them for the other rows.
type Guard struct {
	Deadline   time.Duration `json:"deadline" default:"10s"`
	InFlight   int           `json:"inFlight" default:"8"`
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

func (l Limits) check() error {
	for _, n := range []int64{l.PerSecond, l.Burst, l.BytesPerSecond, l.Waiting, l.BytesPerDay} {
		if n < 1 || n > limiter.MaxLimit {
			return errors.New("each of limits must be positive")
		}
	}
	if l.BytesBurst < signals.MaxBody || l.BytesBurst > limiter.MaxLimit {
		return fmt.Errorf("limits.bytesBurst must be at least one payload, %d", signals.MaxBody)
	}
	return nil
}

// Validate refuses a config that would take nothing, or read nothing.
func Validate(cfg *Config) error {
	switch {
	case cfg.Repeat < time.Second || cfg.Repeat > time.Hour:
		return errors.New("repeat must be from 1s to 1h")
	case cfg.Keep < 24*time.Hour:
		return errors.New("keep must be at least 24h")
	case cfg.Guard.Deadline <= 0 || cfg.Guard.Rest <= 0 || cfg.Guard.InFlight < 1 || cfg.Guard.BreakAfter < 1:
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return cfg.Limits.check()
}

// sender is one registration.
type sender struct {
	signals.Ingest
	routes []signals.Route
	path   string // the id of its row, in the paths of its routes and beside what it says
}

// row is one activation.
type row struct {
	cfg     *Config
	act     *kernel.Context
	log     *slog.Logger
	db      sql.DB
	jobs    jobs.Jobs
	events  events.Events
	audit   audit.Audit
	secrets secrets.Secrets
	limiter limiter.Limiter
	routes  httpdef.Routes
	mint    tenants.Mint
	dir     tenants.Tenants
	clk     clock.Clock
	table   *tenants.Table[sender]
	gate    gate.Checker[signals.Admission, signals.Verdict]
	normal  kernel.WaterfallDispatcher[signals.Stored, signals.Stored]
	guard   *guard.Guard
	hung    *hung
	turns   chan struct{} // of the transactions of the jobs

	shed, refused, acked metrics.Instrument
}

// Apply provides signals on c. The job of a payload has its handler while correlator has a
// provider: until then the routes acknowledge and the jobs wait (03-c3-kernel.md section 4).
func Apply(c *kernel.Context, cfg *Config) error {
	dir, comp, clk, log, m := tenants.Key.Of(c), composition.Key.Of(c), clock.Key.Of(c), kernel.LoggerKey.Of(c).For(c), metrics.For(c)
	r := &row{cfg: cfg, act: c, log: log, db: sql.Key.Of(c), jobs: jobs.Key.Of(c), events: events.Key.Of(c), audit: audit.Key.Of(c), secrets: secrets.Key.Of(c),
		limiter: limiter.Key.Of(c), routes: httpdef.Key.Of(c), mint: tenants.MintKey.Of(c), dir: dir, clk: clk,
		table: tenants.NewTable[sender](c, signals.Key, dir, comp), gate: signals.Admit.Bind(c, dir, comp), normal: signals.Normalize.Bind(c),
		guard:   guard.New(guard.Limits{Deadline: cfg.Guard.Deadline, InFlight: cfg.Guard.InFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest}, clk.Now, log.With("registry", signals.Key.Name())),
		hung:    &hung{lim: cfg.Guard, now: clk.Now, log: log, rows: map[string]*hangs{}},
		turns:   make(chan struct{}, 2),
		shed:    m.Counter("aiops_ingest_shed_total", "The requests that got the busy answer, by the row that they were for.", "row"),
		refused: m.Counter("aiops_ingest_refused_total", "The payloads that were taken and are none of their family, by row.", "row"),
		acked:   m.Histogram("aiops_ingest_ack_seconds", "The time from a request to its acknowledgement, by row.", nil, "row")}
	if err := r.serveAdmin(c); err != nil {
		return err
	}
	if err := r.jobs.Handle(c, kindExpire, r.expire); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(correlator.Key)}, func(w *kernel.Context) error {
		place := correlator.Key.Of(w)
		return r.jobs.Handle(w, kindIngest, func(ctx context.Context, j jobs.Job) error { return r.ingest(ctx, place, string(j.Payload)) })
	})
	return signals.Key.Provide(c, registry{r})
}

// registry is what the row serves: the methods of signals.Registry and no other.
type registry struct{ r *row }

func (v registry) Register(c *kernel.Context, name string, i signals.Ingest) error {
	r := v.r
	if _, tree := tenants.Scope.From(c); tree {
		return fmt.Errorf("signal-core: %q is in the tree of a tenant, for which no acknowledgement waits: %w", name, kernel.ErrScope)
	}
	if i == nil {
		return fmt.Errorf("%w: %q has no contribution", signals.ErrRoute, name)
	}
	list, err := i.Routes(c.Std())
	if err = cmp.Or(err, list.Check()); err != nil {
		return err
	}
	entry, _ := composition.RowOf(c)
	s := sender{i, slices.Clone(list.Routes), cmp.Or(tenants.RowID(entry), name)}
	if err := c.Effect(signals.Label(name), func() (kernel.Disposer, error) { return r.table.Add(c, name, s) }); err != nil {
		return err
	}
	for _, route := range s.routes {
		for _, pattern := range []string{route.Path(s.path), route.Path(s.path) + "/{token}"} {
			err := r.routes.Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: "POST " + pattern, Mint: r.mint, Handler: r.receive(name, route)})
			if errors.Is(err, httpdef.ErrListener) {
				return nil // a process of the worker role reads what another one took
			}
			if errors.Is(err, httpdef.ErrRoute) {
				return fmt.Errorf("%w: %w", signals.ErrRoute, err)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (v registry) Inventory() []signals.Registration { return v.r.table.Inventory() }

// in runs fn in a transaction of the tenant of ctx, while the row lives.
func (r *row) in(ctx context.Context, fn func(sql.Tx) error) error {
	leave, ok := r.act.Enter()
	if !ok {
		return fmt.Errorf("signal-core after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if tenantOf(ctx) == "" {
		return tenants.ErrNoTenant
	}
	return r.db.InTx(ctx, fn)
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

func (v registry) Get(ctx context.Context, id string) (s signals.Stored, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		found := false
		if s, found, err = find(ctx, tx, id); err == nil && !found {
			err = signals.ErrUnknown
		}
		return err
	})
	return s, err
}

func (v registry) Latest(ctx context.Context, row, sourceID string) (s signals.Stored, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		last, err := sql.ExecList(ctx, tx, lastSignal, latest{Row: row, SourceID: sourceID})
		if err == nil && len(last) == 0 {
			err = signals.ErrUnknown
		}
		if err != nil {
			return err
		}
		s, err = last[0].signal()
		return err
	})
	return s, err
}

func (v registry) Group(ctx context.Context, id string) (g signals.Group, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		h, err := sql.Exec(ctx, tx, headGroup, ofID{id})
		if err != nil {
			return known(err)
		}
		var doc groupDoc
		if err := json.Unmarshal([]byte(h.Doc), &doc); err != nil {
			return err
		}
		if !doc.Read {
			return signals.ErrUnknown
		}
		g = signals.Group{ID: h.ID, Row: h.Row, Family: h.Family, Received: h.Received, Truncated: doc.Truncated, CompleteSnapshot: doc.Complete, Snapshot: doc.Snapshot}
		for _, id := range doc.Signals {
			if s, found, err := find(ctx, tx, id); err != nil {
				return err
			} else if found {
				s.Finding = cmp.Or(doc.Findings[id], s.Finding)
				g.Signals = append(g.Signals, s)
			}
		}
		return nil
	})
	return g, err
}
