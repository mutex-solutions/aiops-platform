// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// tape of the stores: what the transcript has them say. A query that it does not hold is lost: a tool
// would tell the model of a failure, and the reading of the tier is none.
type stores struct {
	mu            sync.Mutex
	metrics, logs []said
	lost          error
}

func (s *stores) take(of []said, store, query string) (said, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *said
	for i := range of {
		if of[i].Query == query {
			if found = &of[i]; !found.used {
				break
			}
		}
	}
	if found == nil {
		s.lost = fmt.Errorf("the transcript holds no such query of the %s store: %s", store, query)
		return said{}, s.lost
	}
	found.used = true
	if found.Away {
		return said{}, fmt.Errorf("%w: the %s store does not answer", logsquery.ErrUnavailable, store)
	}
	return *found, nil
}

type (
	metricsOf struct {
		metricsquery.Querier
		s *stores
	}
	logsOf struct {
		logsquery.Querier
		s *stores
	}
)

func (m metricsOf) Instant(_ context.Context, q string, at time.Time) (*metricsquery.Result, error) {
	r, err := m.s.take(m.s.metrics, "metrics", q)
	if err != nil {
		return nil, err
	}
	out := &metricsquery.Result{Kind: metricsquery.Vector}
	for _, x := range r.Series {
		out.Series = append(out.Series, metricsquery.Series{Labels: x.Labels, Points: []metricsquery.Point{{At: at, Value: x.Value}}})
	}
	return out, nil
}

func (l logsOf) Range(_ context.Context, q string, _ logsquery.Range) (*logsquery.Streams, error) {
	r, err := l.s.take(l.s.logs, "logs", q)
	if err != nil {
		return nil, err
	}
	out := &logsquery.Streams{}
	for _, x := range r.Streams {
		one := logsquery.Stream{Labels: x.Labels}
		for _, line := range x.Lines {
			one.Lines = append(one.Lines, logsquery.Line{At: line.At, Text: line.Text})
		}
		out.Streams = append(out.Streams, one)
	}
	return out, nil
}

// bench is the registry of the tools as far as a row registers with it and a run calls it: it hands on
// the answer of the tool as the dispatcher of the product does, with a status, a reference and the cap
// on output. The runs have no secret and no person in them, and nothing is scrubbed.
type bench struct {
	tools.Registry
	stores *stores

	mu   sync.Mutex
	held map[string]served
}

// served is a tool as its row registered it, with its spec as a run is offered it.
type served struct {
	tools.Tool
	spec tools.ToolSpec
}

func (b *bench) Register(c *kernel.Context, name string, o tools.Options, t tools.Tool) error {
	spec, err := t.Describe(c.Std())
	if err == nil {
		err = errors.Join(spec.Check(), o.Check())
	}
	if err != nil {
		return err
	}
	return c.Effect(tools.Label(name), func() (kernel.Disposer, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.held[name] = served{t, spec.Offered()}
		return func(context.Context) error { return nil }, nil
	})
}

// offered are the specs of the tools, sorted by name. The two that reach a store of their own are among
// them, though no transcript calls one yet: what a run is offered is in each of its requests.
func (b *bench) offered() (out []tools.ToolSpec) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.held {
		out = append(out, t.spec)
	}
	slices.SortFunc(out, func(a, b tools.ToolSpec) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (b *bench) Invoke(ctx context.Context, r tools.Run, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	b.mu.Lock()
	t, ok := b.held[req.Name]
	b.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("the run is offered no %s", req.Name)
	}
	said, err := t.Invoke(ctx, &tools.InvokeRequest{ID: req.ID, Name: req.Name, Args: req.Args, Subject: r.Subject})
	b.stores.mu.Lock()
	lost := b.stores.lost
	b.stores.mu.Unlock()
	if err := errors.Join(ctx.Err(), lost); err != nil {
		return nil, err
	}
	res := tools.Answer(said, err)
	if res.Reference != nil {
		var args struct{ Operation string }
		_ = json.Unmarshal(req.Args, &args)
		res.Reference.Tool, res.Reference.Operation = req.Name, args.Operation
	}
	res.Finish(tools.MaxOutput, false)
	return res, nil
}

// carriedOf is the launcher as the row content reads it: the texts of the bundles of the checkout.
type carriedOf struct {
	launch.Catalog
	all []launch.Carried
}

func (c carriedOf) Content() []launch.Carried { return c.all }

// oneTenant has no config of its own for a row.
type oneTenant struct{ tenants.Tenants }

func (oneTenant) Overlay(context.Context, string) (map[string]any, error) { return nil, nil }
