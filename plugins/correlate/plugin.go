// SPDX-License-Identifier: Apache-2.0

// Package correlate is the row correlate of aiops-base, the provider of correlator
// (09-c3-estate-and-troubleshooting.md section 3.1; 05-c3-pillars.md section 5). It gives an alert
// its fingerprint, its typed correlation key and its priority, asks the listeners of
// incident/correlate, and says whether the alert refreshes, joins or opens an incident. It has no
// table and writes nothing: casefile applies what it says.
package correlate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/correlate"

// Config is the row config, for a tenant whose limits (tenants.Limits.Ingest) do not say.
type Config struct {
	// OpenUnmapped is how many incidents that no service and no entity names a tenant has open. The
	// alerts of more of them join one digest incident (00-decisions.md section 5.5).
	OpenUnmapped int64 `json:"openUnmapped" default:"50"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(incidents.Key), kernel.Need(tenants.Key), kernel.Need(clock.Key)},
	Provides: []kernel.AnyKey{correlator.Key},
	Validate: func(cfg *Config) error {
		if cfg.OpenUnmapped < 1 {
			return errors.New("openUnmapped must be positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return correlator.Key.Provide(c, view{&row{act: c, incidents: incidents.Key.Of(c), dir: tenants.Key.Of(c), clk: clock.Key.Of(c), hook: correlator.Correlate.Bind(c),
			unmapped: cfg.OpenUnmapped, said: map[string]map[entity.Ref]time.Time{}}})
	},
})

type row struct {
	act       *kernel.Context
	incidents incidents.Incidents
	dir       tenants.Tenants
	clk       clock.Clock
	hook      kernel.WaterfallDispatcher[correlator.Placing, correlator.Place]
	unmapped  int64

	mu   sync.Mutex
	said map[string]map[entity.Ref]time.Time // by tenant: the unmapped incidents that the row said to open, and when
}

// settle is how long an incident that was to be opened counts before it is seen: the payload has to
// be stored and its event delivered.
const settle = 30 * time.Second

type view struct{ r *row }

func (v view) Correlate(ctx context.Context, a correlator.Alert) (signals.Placement, error) {
	r := v.r
	leave, ok := r.act.Enter()
	if !ok {
		return signals.Placement{}, fmt.Errorf("correlate after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return signals.Placement{}, tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil || correlator.Beat(a.Signal.Signal) {
		return signals.Placement{}, err
	}
	p := signals.Placement{Fingerprint: correlator.Fingerprint(a.Signal.Row, a.Signal.SourceID)}
	at := correlator.Placing{Alert: a, Key: keyOf(a.Signal, p.Fingerprint)}
	declared := ""
	if a.Criticality != nil {
		declared = a.Criticality(at.Key)
	}
	p.Priority, p.Basis = priority(a.Signal.SignalType, a.Signal.Severity, declared)
	in, err := r.incidents.Holding(ctx, p.Fingerprint)
	if err != nil && !errors.Is(err, incidents.ErrNotFound) {
		return signals.Placement{}, fmt.Errorf("correlate: the incident of an alert: %w", err)
	}
	at.Holder = in.Key
	to, err := r.dir.Audience(ctx)
	if err != nil {
		return signals.Placement{}, err
	}
	place, err := r.ask(ctx, to, at)
	if err == nil && (place.Key == entity.Ref{} || place.Rule == "") {
		// Nothing that a plugin registers takes an alert from its incident, and so from the page.
		err = errors.New("correlate: a listener of incident/correlate answered with no key or no rule")
	}
	if err != nil {
		return signals.Placement{}, err
	}
	p.Key, p.Rule, p.Policy = place.Key, place.Rule, correlator.Policy(place.Key)
	return p, nil
}

// ask asks the listeners that the audiences reach, those of the process first, and then the rules of
// the row. A listener that answers by itself ends the chain for all of them.
//
// ponytail: storm-mode is the one listener. The rules that fold incidents, by a shared alert name, by
// a change or over dependencies, are rows that listen here, when duplicate incidents for each storm
// are measured too high on real tenants (00-decisions.md section 7.3).
func (r *row) ask(ctx context.Context, to []kernel.Audience, at correlator.Placing) (correlator.Place, error) {
	if len(to) == 0 {
		return r.decide(ctx, at)
	}
	return r.hook.RunWith(ctx, to[0], at, func(ctx context.Context, at correlator.Placing) (correlator.Place, error) {
		return r.ask(ctx, to[1:], at)
	})
}

// decide is rules 1 to 3 of 05-c3-pillars.md section 5.2. Two workers may both say that an incident
// is to be opened: casefile, which applies it, finds the one that is there.
//
// ponytail: what one process said to open counts at once (room). Two processes that place alerts at the
// same time may still open a few more unmapped incidents than the bound. A counter row when they pass
// it by more than 10 % on any tenant (00-decisions.md section 7.3).
func (r *row) decide(ctx context.Context, at correlator.Placing) (correlator.Place, error) {
	switch {
	case at.Holder != entity.Ref{}:
		return correlator.Place{Key: at.Holder, Rule: correlator.Refresh}, nil
	case at.Signal.State == signals.Resolved:
		return correlator.Place{Key: at.Key, Rule: correlator.Ended}, nil
	case at.Key.Kind() == entity.Unmapped: // is never joined
		of, err := r.dir.Limits(ctx)
		if err != nil {
			return correlator.Place{}, err
		}
		most := r.unmapped
		if n, said := of.Ingest["openUnmapped"]; said {
			most = n
		}
		if room, err := r.room(ctx, at.Key, most); err != nil || room {
			return correlator.Place{Key: at.Key, Rule: correlator.Open}, err
		}
		digest, err := entity.New(entity.Storm, string(entity.Unmapped))
		return correlator.Place{Key: digest, Rule: correlator.Overflow}, err
	}
	_, err := r.incidents.On(ctx, at.Key)
	if errors.Is(err, incidents.ErrNotFound) {
		return correlator.Place{Key: at.Key, Rule: correlator.Open}, nil
	}
	return correlator.Place{Key: at.Key, Rule: correlator.Join}, err
}

// room reports whether the tenant of ctx may have one more unmapped incident, on key. No incident of
// a payload is there before the whole of it is placed, so one that the row said to open counts beside
// those that are open, until it was seen or settle is over. They are looked for once the two
// together leave no room.
func (r *row) room(ctx context.Context, key entity.Ref, most int64) (bool, error) {
	h, _ := tenants.FromContext(ctx)
	for looked := false; ; looked = true {
		n, err := r.incidents.CountOpen(ctx, entity.Unmapped)
		if err != nil {
			return false, err
		}
		waits, ok := r.says(h.Tenant(), key, int(most)-n)
		if ok || looked || len(waits) == 0 {
			return ok, nil
		}
		for _, k := range waits {
			if _, err := r.incidents.On(ctx, k); err == nil {
				r.mu.Lock()
				delete(r.said[h.Tenant()], k)
				r.mu.Unlock()
			} else if !errors.Is(err, incidents.ErrNotFound) {
				return false, err
			}
		}
	}
}

// says notes that the row says to open an incident on key, where fewer than room wait to be opened or
// this one does already. Else it returns those that wait.
func (r *row) says(tenant string, key entity.Ref, room int) (waits []entity.Ref, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.said[tenant] == nil {
		r.said[tenant] = map[entity.Ref]time.Time{}
	}
	said, now := r.said[tenant], r.clk.Now()
	maps.DeleteFunc(said, func(_ entity.Ref, at time.Time) bool { return now.Sub(at) > settle })
	if _, there := said[key]; !there && len(said) >= room {
		return slices.Collect(maps.Keys(said)), false
	}
	said[key] = now
	return nil, true
}

// keyOf is the first rung of the ladder that holds: the service that the alert declares, the entity
// that it names, the most specific first, or the alert itself. For each kind the labels that were
// stamped at the source go before a label that a map gives to the kind.
//
// Where something is, its cluster and its namespace, says what an alert is about in a rule of the
// platform alone, whose labels name one entity and no more (ADR-026 decision 2). Every other sender
// puts them on each alert, so for it they name one only through a map: an alert whose subject nobody
// mapped is not one of its cluster (05-c3-pillars.md section 5.1).
//
// ponytail: a device and a datastore that a map names are no key yet. They join the list with
// networkDevices and dbState, and the key of the agent for an alias, and that of the one service of an
// entity, with a provider of estate (P2).
func keyOf(s signals.Stored, fingerprint string) entity.Ref {
	at := s.Canonical
	named := func(kind entity.Kind) entity.Ref {
		if i := slices.IndexFunc(s.Entities, func(r entity.Ref) bool { return r.Kind() == kind }); i >= 0 {
			return s.Entities[i]
		}
		return entity.Ref{}
	}
	stamped := func(kind entity.Kind, parts ...string) entity.Ref {
		r, _ := entity.New(kind, parts...) // refused where a part is missing
		return r
	}
	service, _ := signals.ServiceOf(at["service"], at) // refused with no name
	var namespace, cluster entity.Ref
	if s.RuleID != "" {
		namespace, cluster = stamped(entity.Namespace, at["cluster"], at["namespace"]), stamped(entity.Cluster, at["cluster"])
	}
	return cmp.Or(
		service, named(entity.Service),
		stamped(entity.Workload, at["cluster"], at["namespace"], at["workload_kind"], at["workload"]), named(entity.Workload),
		stamped(entity.Host, "agent", at["fleet_collector_id"]), stamped(entity.Host, "k8s", at["cluster"], at["node"]), stamped(entity.Host, "ext", at["host_id"]), named(entity.Host),
		namespace, named(entity.Namespace),
		cluster, named(entity.Cluster),
		stamped(entity.Unmapped, fingerprint),
	)
}

// priority is the priority of an alert and what set it, for the timeline (ADR-026 decision 4). It asks
// nothing of the incident: one that has a higher priority keeps it.
//
// ponytail: no map gives a type to the well-known names of foreign alerts, for which the severity of
// the sender counts. One ships when half of the alerts of a tenant have none over 30 days
// (00-decisions.md section 7.3).
func priority(signalType, severity, criticality string) (p, basis string) {
	of, ours := map[string][4]string{ // for the criticalities critical, high, normal and low
		"down":      {"P1", "P1", "P2", "P3"},
		"degraded":  {"P1", "P2", "P3", "P4"},
		"failing":   {"P2", "P2", "P3", "P4"},
		"faulty":    {"P2", "P3", "P3", "P4"},
		"saturated": {"P2", "P3", "P3", "P4"},
	}[signalType]
	if !ours {
		p = map[string]string{"critical": "P2", "high": "P3", "warning": "P3", "info": "P4"}[severity]
		return cmp.Or(p, "P3"), "severity " + cmp.Or(severity, "unknown") + " of the sender"
	}
	if i := slices.Index(signals.CriticalityWords(), criticality); i >= 0 {
		return of[i], signalType + ", criticality " + criticality
	}
	return of[slices.Index(signals.CriticalityWords(), "normal")], signalType + ", no criticality declared"
}
