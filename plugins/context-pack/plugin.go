// SPDX-License-Identifier: Apache-2.0

// Package contextpack is the row context-pack of aiops-base, which the worker role runs: it builds the
// first message of an investigation, context pack v1 (ADR-030 decisions 4 to 7; 05-c3-pillars.md
// section 5.4; 09-c3-estate-and-troubleshooting.md section 3.2). It listens on run/first-message for
// the pillars whose group names it. Each block is fenced and bounded, the same incident gives the same
// bytes, and what the kernel did not find or did not look at has its line in the footer. It calls no
// model and no tool.
//
// This file holds the row; internal/pack writes the text.
package contextpack

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/mutex-solutions/aiops-platform/plugins/context-pack/internal/pack"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/context-pack"

// Config is the row config. The bounds are those of ADR-030 and no choice of a site.
type Config struct{}

// Plugin is the row. It takes changes, a bound key, and content in a When and does without either: the
// footer then says that nobody looked for a change, or for a runbook.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(incidents.Key), kernel.Need(signals.Key), kernel.Want(content.Key)},
	Hooks:  uses(),
	Apply: func(c *kernel.Context, _ *Config) error {
		r := &row{incidents: incidents.Key.Of(c), signals: signals.Key.Of(c), packs: map[*harnesses.First][]harnesses.Block{}}
		ledger := c.When([]kernel.Dep{kernel.Need(changes.Key)}, func(w *kernel.Context) error {
			r.binds(changes.Key.Of(w))
			w.Defer("the ledger", func(context.Context) error { r.binds(nil); return nil })
			return nil
		})
		shelf := c.When([]kernel.Dep{kernel.Need(content.Key)}, func(w *kernel.Context) error {
			r.shelves(content.Key.Of(w))
			w.Defer("the runbooks", func(context.Context) error { r.shelves(nil); return nil })
			return nil
		})
		r.takes = []*kernel.Fiber{ledger, shelf}
		for i, stage := range stages() {
			harnesses.FirstMessage.On(c, stage, func(ctx context.Context, f *harnesses.First, next kernel.Next[[]harnesses.Block]) ([]harnesses.Block, error) {
				if f.Kind != harnesses.Investigate || !harnesses.Names(c, f.By) {
					return next()
				}
				if i == 0 { // the outermost, inside whose call the others run
					blocks, err := r.build(ctx, f)
					if err != nil {
						return nil, err
					}
					defer r.keeps(f, blocks)()
				}
				own := r.of(f, stage)
				rest, err := next()
				return append(own, rest...), err
			})
		}
		return nil
	},
})

// stages are those that the row fills: every one but that of the blocks of other plugins.
func stages() []string {
	return slices.DeleteFunc(harnesses.Stages(), func(s string) bool { return s == harnesses.StageExtra })
}

func uses() (out []kernel.HookUse) {
	for _, s := range stages() {
		out = append(out, harnesses.FirstMessage.Use(s))
	}
	return out
}

type row struct {
	incidents incidents.Incidents
	signals   signals.Registry
	takes     []*kernel.Fiber // they take the ledger and the shelf up

	mu     sync.Mutex
	ledger changes.Changes // nil while nothing provides changes
	shelf  content.Content // nil while nothing provides content
	packs  map[*harnesses.First][]harnesses.Block
}

func (r *row) binds(l changes.Changes) { r.mu.Lock(); defer r.mu.Unlock(); r.ledger = l }

func (r *row) shelves(s content.Content) { r.mu.Lock(); defer r.mu.Unlock(); r.shelf = s }

// keeps holds the pack of a message for its later stages, until the function that it returns.
func (r *row) keeps(f *harnesses.First, blocks []harnesses.Block) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.packs[f] = blocks
	return func() { r.mu.Lock(); defer r.mu.Unlock(); delete(r.packs, f) }
}

func (r *row) of(f *harnesses.First, stage string) (out []harnesses.Block) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.packs[f] {
		if b.Stage == stage {
			out = append(out, b)
		}
	}
	return out
}

// build reads the incident of the run, with what was changed on what it is about.
func (r *row) build(ctx context.Context, f *harnesses.First) ([]harnesses.Block, error) {
	in, alerts, err := incidents.Tell(ctx, r.incidents, r.signals, f.Subject)
	if err != nil {
		return nil, err
	}
	p := &pack.Pack{Incident: in, Alerts: alerts, Offered: f.Tools}
	for _, x := range r.takes { // a run may begin as the row takes one up
		if err := x.Await(ctx); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	ledger, shelf := r.ledger, r.shelf
	r.mu.Unlock()
	if ledger != nil {
		found, err := ledger.Candidates(ctx, incidents.ScopeOf(in, alerts))
		if err != nil && !errors.Is(err, kernel.ErrInactive) { // which leaves, and is not looked at
			return nil, err
		}
		if err == nil {
			p.Changes = &found
		}
	}
	if shelf != nil {
		found, err := books(ctx, shelf, alerts, f.Tools)
		if err != nil && !errors.Is(err, kernel.ErrInactive) {
			return nil, err
		}
		if err == nil {
			p.Books = found
		}
	}
	return p.Blocks(), nil
}

// maxNamed is how many addresses of alerts are looked for.
const maxNamed = 10

// books asks for the runbooks of the offered logs tools, for those whose address an alert has in the
// annotation runbook_url, and for those that suit the alerts. An address that is in no source of the
// tenant is left out: nobody follows it.
func books(ctx context.Context, shelf content.Content, alerts []incidents.Told, offered []tools.ToolSpec) (*pack.Books, error) {
	out := &pack.Books{Host: map[string]string{}}
	read := func(name string) (*content.File, error) {
		f, err := shelf.Read(ctx, name)
		if errors.Is(err, content.ErrNotFound) || errors.Is(err, content.ErrOutside) || errors.Is(err, content.ErrUnavailable) {
			return nil, nil
		}
		return f, err
	}
	for _, t := range offered {
		if t.Signal == tools.Logs && t.Runbook != "" {
			if f, err := read(t.Runbook); err != nil {
				return nil, err
			} else if f != nil {
				out.Host[t.Runbook] = f.Name
			}
		}
	}
	var traits []map[string]string
	var at []string
	for _, a := range alerts {
		traits = append(traits, a.Traits())
		if u := a.Said.Annotations["runbook_url"]; u != "" && !slices.Contains(at, u) {
			at = append(at, u)
		}
	}
	slices.Sort(at)
	for _, u := range at[:min(len(at), maxNamed)] {
		if f, err := read(u); err != nil {
			return nil, err
		} else if f != nil && content.IsRunbook(f.Name) {
			out.Named = append(out.Named, content.Runbook{Name: f.Name, Title: "the runbook that an alert names"})
		}
	}
	if len(traits) == 0 { // of which every runbook would be
		return out, nil
	}
	suited, err := shelf.Runbooks(ctx, traits)
	if err != nil {
		return nil, err
	}
	out.Suited = *suited
	return out, nil
}
