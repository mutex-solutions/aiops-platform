// SPDX-License-Identifier: Apache-2.0

// Package core is the provider of compliance. This file holds the row and what it answers,
// push.go what a push of a scanner does to the findings, evaluate.go the controls, the score and
// the incidents, risk.go the decisions that somebody signs, and api.go the routes.
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/compliance/internal/catalogue"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Interval is how often a scanner is expected to list what it found. After three of them with
	// no complete listing the score is stale (ADR-018 decision 7).
	Interval time.Duration `json:"interval" default:"15m"`
	// Evaluate is how long after an evaluation of a tenant the next one comes.
	Evaluate time.Duration `json:"evaluate" default:"1m"`
}

// Validate refuses a config that would evaluate all the time or never call a score stale.
func Validate(cfg *Config) error {
	if cfg.Interval < time.Minute || cfg.Interval > 7*24*time.Hour {
		return errors.New("interval must be from 1m to 168h")
	}
	if cfg.Evaluate < time.Second || cfg.Evaluate > time.Hour {
		return errors.New("evaluate must be from 1s to 1h")
	}
	return nil
}

// row is one activation.
type row struct {
	cfg     *Config
	act     *kernel.Context
	log     *slog.Logger
	cat     *catalogue.Catalogue
	db      sql.DB
	jobs    jobs.Jobs
	audit   audit.Audit
	signals signals.Registry
	clk     clock.Clock
	rows    composition.Reader

	// The two that the row does without: nil while the key has no provider.
	floor     atomic.Pointer[approval.Approval]
	incidents atomic.Pointer[incidents.Incidents]
	signs     *kernel.Fiber // it takes approval up

	late metrics.Instrument
}

// Apply provides compliance on c.
func Apply(c *kernel.Context, cfg *Config) error {
	cat, err := catalogue.Shipped()
	if err != nil {
		return err
	}
	r := &row{cfg: cfg, act: c, log: kernel.LoggerKey.Of(c).For(c), cat: cat, db: sql.Key.Of(c), jobs: jobs.Key.Of(c), audit: audit.Key.Of(c),
		signals: signals.Key.Of(c), clk: clock.Key.Of(c), rows: composition.Key.Of(c),
		late: metrics.For(c).Counter("aiops_compliance_late_pushes_total", "The pushes that changed nothing, since a later one of their scope was there.")}
	r.signs = c.When([]kernel.Dep{kernel.Need(approval.Key)}, func(w *kernel.Context) error { return hold(w, "compliance sign-off", &r.floor, approval.Key.Of(w)) })
	c.When([]kernel.Dep{kernel.Need(incidents.Key)}, func(w *kernel.Context) error {
		return hold(w, "compliance incidents", &r.incidents, incidents.Key.Of(w))
	})
	if err := errors.Join(r.jobs.Handle(c, kindEvaluate, r.evaluate), events.Key.Of(c).Subscribe(c, signals.TopicReceived, r.received), r.serve(c, httpdef.Key.Of(c))); err != nil {
		return err
	}
	return compliance.Key.Provide(c, view{r})
}

// hold keeps v in at while w lives.
func hold[T any](w *kernel.Context, name string, at *atomic.Pointer[T], v T) error {
	return w.Effect(name, func() (kernel.Disposer, error) {
		at.Store(&v)
		return func(context.Context) error { at.Store(nil); return nil }, nil
	})
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// in runs fn in a transaction of the tenant of ctx, while the row lives.
func (r *row) in(ctx context.Context, fn func(sql.Tx) error) error {
	leave, ok := r.act.Enter()
	if !ok {
		return fmt.Errorf("compliance after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if tenantOf(ctx) == "" {
		return tenants.ErrNoTenant
	}
	return r.db.InTx(ctx, fn)
}

// view is what the row serves: the methods of compliance.Compliance and no other.
type view struct{ r *row }

func (v view) Score(ctx context.Context) (s compliance.Score, err error) {
	r := v.r
	err = r.in(ctx, func(tx sql.Tx) error {
		days, err := sql.ExecList(ctx, tx, lastSnapshots, none{})
		if err != nil {
			return err
		}
		s = compliance.Score{Name: compliance.NameOf(r.cat.Version), Version: r.cat.Version}
		if len(days) > 0 {
			s = days[0].score()
		}
		s.Sources, err = r.sources(ctx, tx)
		s.Stale = slices.ContainsFunc(s.Sources, func(x compliance.Source) bool { return x.Stale })
		return err
	})
	return s, err
}

func (d snapshotRow) score() compliance.Score {
	return compliance.Score{Name: compliance.NameOf(int(d.Version)), Version: int(d.Version), Day: d.Day, At: d.Taken.UTC(), Passed: int(d.Passed), Evaluated: int(d.Evaluated), Accepted: int(d.Accepted)}
}

// sources says of each scanner of each cluster when it listed all there is.
func (r *row) sources(ctx context.Context, tx sql.Tx) (out []compliance.Source, err error) {
	rows, err := sql.ExecList(ctx, tx, allListings, none{})
	now := r.clk.Now()
	for _, l := range rows {
		if n := len(out); n == 0 || out[n-1].Cluster != l.Cluster || out[n-1].Scanner != l.Scanner {
			out = append(out, compliance.Source{Cluster: l.Cluster, Scanner: l.Scanner, Stale: true})
		}
		if s := &out[len(out)-1]; l.Listed != nil {
			s.Listed, s.Age = l.Listed.UTC(), max(now.Sub(*l.Listed), 0)
			s.Stale = s.Age > 3*r.cfg.Interval
		}
	}
	return out, err
}

func (v view) Trend(ctx context.Context, days int) (out []compliance.Score, err error) {
	from := v.r.clk.Now().UTC().AddDate(0, 0, 1-min(max(days, 1), maxDays)).Format(time.DateOnly)
	err = v.r.in(ctx, func(tx sql.Tx) error {
		rows, err := sql.ExecList(ctx, tx, lastSnapshots, none{})
		for _, d := range rows {
			if d.Day >= from {
				out = append(out, d.score())
			}
		}
		return err
	})
	return out, err
}

func (v view) Controls(ctx context.Context) (out []compliance.Result, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		rows, err := sql.ExecList(ctx, tx, listResults, none{})
		if err != nil {
			return err
		}
		for _, c := range v.r.cat.Controls {
			res := compliance.Result{Control: c.Shown(), State: compliance.NotEvaluated}
			for _, x := range rows {
				if x.Control == c.ID {
					res.State, res.Open, res.Accepted, res.Since = compliance.State(x.State), int(x.Open), int(x.Accepted), x.Since.UTC()
				}
			}
			out = append(out, res)
		}
		return nil
	})
	return out, err
}

func (v view) Control(ctx context.Context, id string) (compliance.Result, error) {
	all, err := v.Controls(ctx)
	if err != nil {
		return compliance.Result{}, err
	}
	i := slices.IndexFunc(all, func(x compliance.Result) bool { return x.ID == id })
	if i < 0 {
		return compliance.Result{}, compliance.ErrUnknown
	}
	return all[i], nil
}

func (v view) Findings(ctx context.Context, f compliance.Filter) (out []compliance.Finding, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		taken, err := v.r.accepted(ctx, tx)
		if err != nil {
			return err
		}
		full := errors.New("the page is full")
		take := func(x findingRow) error {
			if len(out) == f.Page() {
				return full
			}
			if (f.Cluster == "" || x.Cluster == f.Cluster) && (!f.Open || x.State == isOpen) && (f.Control == "" || x.Control == f.Control) {
				out = append(out, v.r.shown(x, taken[x.ID]))
			}
			return nil
		}
		switch {
		case f.Control != "":
			err = every(ctx, tx, ofOneControl, ofControl{f.Control, f.After}, func(l findingRow) ofControl { return ofControl{f.Control, l.ID} }, take)
		case f.Open:
			err = every(ctx, tx, openFindings, inState{isOpen, f.After}, func(l findingRow) inState { return inState{isOpen, l.ID} }, take)
		default:
			err = every(ctx, tx, allFindings, after{f.After}, func(l findingRow) after { return after{l.ID} }, take)
		}
		if errors.Is(err, full) {
			err = nil
		}
		return err
	})
	return out, err
}

func (v view) Finding(ctx context.Context, id string) (f compliance.Finding, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		x, err := sql.Exec(ctx, tx, getFinding, ofID{id})
		if errors.Is(err, sql.ErrNotFound) {
			return compliance.ErrUnknown
		}
		if err != nil {
			return err
		}
		taken, err := v.r.accepted(ctx, tx)
		f = v.r.shown(x, taken[id])
		return err
	})
	return f, err
}

// severities returns the words of a severity, the worst first.
func severities() []string { return []string{"critical", "high", "medium", "low", "info"} }

// severity is the word of the list that s is, "" for any other one.
func severity(s string) string {
	s = strings.ToLower(s)
	if i := slices.Index(severities(), cmp.Or(map[string]string{"moderate": "medium", "warning": "medium"}[s], s)); i >= 0 {
		return severities()[i]
	}
	return ""
}
