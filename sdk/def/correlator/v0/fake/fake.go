// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the correlator definition (07-c4-plugin-sdk.md section
// 8.1). It keys an alert by the ladder service, entity, unmapped and asks the listeners of the hook
// that no scope holds. It writes no incident and knows those alone that its own answers opened,
// which stay open. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"context"
	"errors"
	"sync"
	"time"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Asked is one recorded question.
type Asked struct {
	Tenant string
	Alert  correlator.Alert
}

// Fake records what it is asked, over every activation.
type Fake struct {
	calllog.Log

	mu    sync.Mutex
	cur   *view
	asked []Asked
	fail  error
	open  map[string]entity.Ref // by tenant and key, and by tenant and fingerprint
}

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{open: map[string]entity.Ref{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/correlator-fake", Provides: []kernel.AnyKey{correlator.Key},
		Apply: func(c *kernel.Context, _ any) error {
			v := view{f, c, correlator.Correlate.Bind(c)}
			f.mu.Lock()
			f.cur = &v
			f.mu.Unlock()
			return correlator.Key.Provide(c, v)
		}})
}

// Fail makes each call fail with err, until Fail(nil).
func (f *Fake) Fail(err error) { f.mu.Lock(); defer f.mu.Unlock(); f.fail = err }

// Asked returns every question so far, in order.
func (f *Fake) Asked() []Asked {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Asked(nil), f.asked...)
}

// Inventory is empty: the definition registers nothing.
func (*Fake) Inventory() []string { return nil }

// Drive asks the listeners of the hook about an alert that nobody knows.
func (f *Fake) Drive(ctx context.Context) error {
	f.mu.Lock()
	v := f.cur
	f.mu.Unlock()
	if v == nil {
		return kernel.ErrInactive
	}
	within, cancel := calllog.Entry(ctx)
	defer cancel()
	text := calllog.Text(ctx)
	_, err := v.Correlate(within, correlator.Alert{Signal: signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: text}, ID: text, Row: "driven", Group: text, Seen: time.Now()}})
	return err
}

type view struct {
	f    *Fake
	c    *kernel.Context
	hook kernel.WaterfallDispatcher[correlator.Placing, correlator.Place]
}

func (v view) Correlate(ctx context.Context, a correlator.Alert) (signals.Placement, error) {
	v.f.AddTenant(ctx, "Correlate", []byte(a.Signal.SourceID))
	leave, ok := v.c.Enter()
	if !ok {
		return signals.Placement{}, kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return signals.Placement{}, tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return signals.Placement{}, err
	}
	of := h.Tenant() + " "
	v.f.mu.Lock()
	err := v.f.fail
	if err == nil {
		v.f.asked = append(v.f.asked, Asked{h.Tenant(), a})
	}
	p := signals.Placement{Fingerprint: correlator.Fingerprint(a.Signal.Row, a.Signal.SourceID), Priority: "P3", Basis: "severity " + a.Signal.Severity}
	at := correlator.Placing{Alert: a, Key: key(a.Signal, p.Fingerprint), Holder: v.f.open[of+p.Fingerprint]}
	v.f.mu.Unlock()
	if err != nil || correlator.Beat(a.Signal.Signal) {
		return signals.Placement{}, err
	}
	if a.Signal.SignalType == "down" || a.Criticality != nil && a.Criticality(at.Key) == "critical" {
		p.Priority, p.Basis = "P1", "down, or critical"
	}
	place, err := v.hook.RunWith(ctx, kernel.Unscoped, at, v.decide(of))
	if err == nil && place.Key == (entity.Ref{}) {
		err = errors.New("correlator fake: a listener gave no key")
	}
	if err != nil {
		return signals.Placement{}, err
	}
	p.Key, p.Rule, p.Policy = place.Key, place.Rule, correlator.Policy(place.Key)
	if p.Rule != correlator.Ended {
		v.f.mu.Lock()
		defer v.f.mu.Unlock()
		v.f.open[of+p.Fingerprint], v.f.open[of+p.Key.String()] = p.Key, p.Key
	}
	return p, nil
}

func (v view) decide(of string) func(context.Context, correlator.Placing) (correlator.Place, error) {
	return func(_ context.Context, at correlator.Placing) (correlator.Place, error) {
		v.f.mu.Lock()
		defer v.f.mu.Unlock()
		switch _, there := v.f.open[of+at.Key.String()]; {
		case at.Holder != entity.Ref{}:
			return correlator.Place{Key: at.Holder, Rule: correlator.Refresh}, nil
		case at.Signal.State == signals.Resolved:
			return correlator.Place{Key: at.Key, Rule: correlator.Ended}, nil
		case there:
			return correlator.Place{Key: at.Key, Rule: correlator.Join}, nil
		}
		return correlator.Place{Key: at.Key, Rule: correlator.Open}, nil
	}
}

// key is the first rung that holds: a service, the entity that the labels name, or none. Where
// something is, its cluster and its namespace, names it in a rule of the platform alone.
func key(s signals.Stored, fingerprint string) entity.Ref {
	at := s.Canonical
	if name := at["service"]; name != "" {
		if r, err := signals.ServiceOf(name, at); err == nil {
			return r
		}
	}
	ids := [][]string{{at["cluster"], at["namespace"], at["workload_kind"], at["workload"]}, {"agent", at["fleet_collector_id"]}, {entity.HostForms()[2], at["cluster"], at["node"]}, {"ext", at["host_id"]}}
	kinds := []entity.Kind{entity.Workload, entity.Host, entity.Host, entity.Host}
	for i, kind := range kinds {
		if r, err := entity.New(kind, ids[i]...); err == nil { // each part is there
			return r
		}
	}
	if len(s.Entities) > 0 {
		return s.Entities[0]
	}
	if s.RuleID != "" {
		if r, err := entity.New(entity.Namespace, at["cluster"], at["namespace"]); err == nil {
			return r
		}
		if r, err := entity.New(entity.Cluster, at["cluster"]); err == nil {
			return r
		}
	}
	r, _ := entity.New(entity.Unmapped, fingerprint)
	return r
}
